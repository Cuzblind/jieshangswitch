package clientruntime

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, body := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".jieshangai-") {
			out = append(out, e.Name())
		}
	}
	return out
}

// Skills are usually shared as a zip holding one folder with a SKILL.md.
func TestSkillZipWithFolderIsImported(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	claudeDir, _ := skillAgentDir("claude")
	zipPath := filepath.Join(t.TempDir(), "download.zip")
	writeZip(t, zipPath, map[string]string{
		"论文写作/SKILL.md":      "---\nname: 论文写作\n---\n",
		"论文写作/refs/style.md": "style",
		"__MACOSX/._论文写作":    "junk",
	})
	list, err := ImportSkillZip("claude", zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := skillByDir(list, "论文写作"); !s.Managed || !s.Enabled {
		t.Fatalf("zip skill not managed: %+v", list)
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "论文写作", "refs", "style.md")); err != nil {
		t.Fatal("nested file missing")
	}
	if l := leftovers(t, claudeDir); len(l) > 0 {
		t.Fatalf("staging left behind: %v", l)
	}
}

// A zip of the folder's contents names the skill after the zip file.
func TestSkillZipWithRootSkillUsesZipName(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	zipPath := filepath.Join(t.TempDir(), "notes.zip")
	writeZip(t, zipPath, map[string]string{"SKILL.md": "body"})
	list, err := ImportSkillZip("codex", zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := skillByDir(list, "notes"); !s.Managed {
		t.Fatalf("root skill not imported as notes: %+v", list)
	}
}

func TestSkillZipRefusesUnsafeOrUnusableArchives(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	claudeDir, _ := skillAgentDir("claude")
	base := t.TempDir()
	cases := map[string]map[string]string{
		"escape.zip":  {"skill/SKILL.md": "x", "../evil.txt": "x"},
		"empty.zip":   {"readme.txt": "no skill here"},
		"two.zip":     {"a/SKILL.md": "x", "b/SKILL.md": "x"},
		"badname.zip": {"con/SKILL.md": "x"},
	}
	for name, files := range cases {
		p := filepath.Join(base, name)
		writeZip(t, p, files)
		if _, err := ImportSkillZip("claude", p); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(claudeDir), "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("archive wrote outside the skills folder")
	}
	if l := leftovers(t, claudeDir); len(l) > 0 {
		t.Fatalf("staging left behind: %v", l)
	}
	if stored, _ := loadSkills(); len(stored) != 0 {
		t.Fatalf("failed imports were recorded: %+v", stored)
	}
}

// The user's own folder of the same name is never replaced.
func TestSkillZipNeverOverwritesExistingFolder(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	claudeDir, _ := skillAgentDir("claude")
	writeSkill(t, filepath.Join(claudeDir, "tool"), "mine")
	zipPath := filepath.Join(t.TempDir(), "tool.zip")
	writeZip(t, zipPath, map[string]string{"tool/SKILL.md": "theirs"})
	if _, err := ImportSkillZip("claude", zipPath); err == nil {
		t.Fatal("overwrote the user's folder")
	}
	if data, _ := os.ReadFile(filepath.Join(claudeDir, "tool", "SKILL.md")); string(data) != "mine" {
		t.Fatalf("user's folder changed: %q", data)
	}
}

func TestSkillZipIsCheckedAgainstSkillLimits(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	files := map[string]string{"big/SKILL.md": "x"}
	for i := 0; i <= maxSkillFiles; i++ {
		files[filepath.ToSlash(filepath.Join("big", "f", strings.Repeat("x", 3)+string(rune('a'+i%26))+strings.Repeat("0", 1)+itoa(i)))] = ""
	}
	zipPath := filepath.Join(t.TempDir(), "big.zip")
	writeZip(t, zipPath, files)
	if _, err := ImportSkillZip("claude", zipPath); err == nil {
		t.Fatal("zip over the file limit accepted")
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

// The engine takes the zip path only from the request field the native picker fills.
func TestDesktopSkillZipAction(t *testing.T) {
	g := &fakeGW{models: 200}
	gw := httptest.NewServer(g.handler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	zipPath := filepath.Join(t.TempDir(), "shared.zip")
	writeZip(t, zipPath, map[string]string{"shared/SKILL.md": "x"})
	if err := a.DesktopAction(DesktopRequest{Action: "skill-import-zip", Agent: "claude", SkillZip: zipPath}); err != nil {
		t.Fatal(err)
	}
	list, _ := ListSkills("claude")
	if s, _ := skillByDir(list, "shared"); !s.Managed {
		t.Fatalf("skill-import-zip did not import: %+v", list)
	}
}

func TestSkillZipRejectsConflictingPaths(t *testing.T) {
	for name, paths := range map[string][]string{
		"directory Skill file":      {"SKILL.md/"},
		"nested Skill directory":    {"SKILL.md", "other/SKILL.md/a"},
		"duplicate file":            {"SKILL.md", "refs/a", "refs/a"},
		"duplicate directory":       {"SKILL.md", "refs/", "refs/"},
		"case alias":                {"SKILL.md", "Notes.md", "notes.md"},
		"case alias parent":         {"SKILL.md", "Docs/a", "docs/b"},
		"Unicode equivalent":        {"SKILL.md", "café.txt", "cafe\u0301.txt"},
		"Unicode Hangul equivalent": {"SKILL.md", "각.txt", "\u1100\u1161\u11a8.txt"},
		"Unicode mark order":        {"SKILL.md", "x\u0327\u0301", "x\u0301\u0327"},
		"full case fold":            {"SKILL.md", "Straße.md", "STRASSE.md"},
		"file and directory":        {"SKILL.md", "docs/a", "docs"},
		"noncanonical slash":        {"SKILL.md", "docs//a"},
		"Windows trailing dot":      {"SKILL.md", "safe", "safe."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			var buffer bytes.Buffer
			z := zip.NewWriter(&buffer)
			for _, path := range paths {
				if _, err := z.Create(path); err != nil {
					t.Fatal(err)
				}
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			zipPath := filepath.Join(t.TempDir(), "sample.zip")
			if err := os.WriteFile(zipPath, buffer.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ImportSkillZip("claude", zipPath); err == nil {
				t.Fatalf("accepted %v", paths)
			}
			agentDir, _ := skillAgentDir("claude")
			if _, err := os.Stat(agentDir); !os.IsNotExist(err) {
				t.Fatalf("invalid archive reached disk: %v", err)
			}
		})
	}
}

func TestSkillZipCountsDirectoryEntries(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	files := map[string]string{"SKILL.md": "body"}
	for i := 0; i < maxSkillFiles; i++ {
		files["dir"+strconv.Itoa(i)+"/"] = ""
	}
	zipPath := filepath.Join(t.TempDir(), "many-dirs.zip")
	writeZip(t, zipPath, files)
	if _, err := ImportSkillZip("claude", zipPath); !errors.Is(err, errSkillTooLarge) {
		t.Fatalf("directory entries did not count toward the budget: %v", err)
	}
}

func TestSkillZipEnforcesCRCAtEOF(t *testing.T) {
	for _, crc := range []uint32{1, 0} {
		t.Run(strconv.Itoa(int(crc)), func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			var buffer bytes.Buffer
			z := zip.NewWriter(&buffer)
			const data = "ordinary skill"
			w, err := z.CreateRaw(&zip.FileHeader{
				Name: "SKILL.md", Method: zip.Store, CRC32: crc,
				CompressedSize64: uint64(len(data)), UncompressedSize64: uint64(len(data)),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, data); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			zipPath := filepath.Join(t.TempDir(), "notes.zip")
			if err := os.WriteFile(zipPath, buffer.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ImportSkillZip("codex", zipPath); !errors.Is(err, zip.ErrChecksum) {
				t.Fatalf("corrupt CRC accepted: %v", err)
			}
			agentDir, _ := skillAgentDir("codex")
			entries, err := os.ReadDir(agentDir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed import left files behind: %v %v", entries, err)
			}
		})
	}
}

func TestSkillZipLayoutEnforcesDeclaredSizeBudget(t *testing.T) {
	for _, sizes := range [][]uint64{{maxSkillBytes + 1}, {maxSkillBytes, 1}, {^uint64(0)}} {
		files := []*zip.File{{FileHeader: zip.FileHeader{Name: "SKILL.md"}}}
		for i, size := range sizes {
			files = append(files, &zip.File{FileHeader: zip.FileHeader{
				Name: "file" + strconv.Itoa(i), UncompressedSize64: size,
			}})
		}
		if _, _, err := skillZipLayout(files, "demo.zip"); !errors.Is(err, errSkillTooLarge) {
			t.Fatalf("accepted sizes %v: %v", sizes, err)
		}
	}
}

func TestSkillZipImportIsSerializedAndRestoreRemovesAppCopy(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "shared.zip")
	writeZip(t, path, map[string]string{
		"cafe\u0301/SKILL.md":    "skill",
		"cafe\u0301/docs/":       "",
		"cafe\u0301/docs/readme": "docs",
	})
	const concurrent = 8
	results := make(chan error, concurrent)
	for range concurrent {
		go func() {
			_, err := ImportSkillZip("claude", path)
			results <- err
		}()
	}
	successes := 0
	for range concurrent {
		if <-results == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent imports had %d successful installs", successes)
	}
	const dir = "cafe\u0301"
	list, err := ListSkills("claude")
	if s, _ := skillByDir(list, dir); err != nil || s.Source != skillSourceZip || !s.Enabled {
		t.Fatalf("zip source or state not persisted: %+v %v", s, err)
	}
	agentDir, _ := skillAgentDir("claude")
	assertRuntimeFile(t, filepath.Join(agentDir, dir, skillMarker), skillInstalled+"\n")
	if err := clearSkills(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, dir)); !os.IsNotExist(err) {
		t.Fatalf("restore did not remove app-installed skill: %v", err)
	}
	assertRuntimeFile(t, filepath.Join(skillFiles(dir), "SKILL.md"), "skill")
}
