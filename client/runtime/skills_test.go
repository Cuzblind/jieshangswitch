package clientruntime

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeSkill(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func skillByDir(list []Skill, dir string) (Skill, bool) {
	for _, s := range list {
		if s.Dir == dir {
			return s, true
		}
	}
	return Skill{}, false
}

func TestSkillImportEnableAcrossAssistantsAndRestore(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	claudeDir, _ := skillAgentDir("claude")
	codexDir, _ := skillAgentDir("codex")
	writeSkill(t, filepath.Join(claudeDir, "paper"), "---\nname: 论文写作\ndescription: \"学术语气\"\n---\n正文")

	list, err := ListSkills("claude")
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := skillByDir(list, "paper"); !ok || s.Managed || !s.Enabled || s.Name != "论文写作" || s.Description != "学术语气" {
		t.Fatalf("unmanaged skill not listed: %+v", list)
	}
	if list, err = ImportSkill("claude", "paper"); err != nil {
		t.Fatal(err)
	}
	if s, _ := skillByDir(list, "paper"); !s.Managed || !s.Enabled {
		t.Fatalf("import did not take the skill under management: %+v", s)
	}
	if list, err = SetSkillEnabled("codex", "paper", true); err != nil {
		t.Fatal(err)
	}
	if s, _ := skillByDir(list, "paper"); !s.Enabled {
		t.Fatal("not enabled for codex")
	}
	if _, err := os.Stat(filepath.Join(codexDir, "paper", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteSkill("codex", "paper"); err == nil {
		t.Fatal("deleted a skill that is still enabled")
	}
	if err := clearSkills(); err != nil {
		t.Fatal(err)
	}
	// The user's own folder survives a restore; our copy for Codex does not.
	if _, err := os.Stat(filepath.Join(claudeDir, "paper", "SKILL.md")); err != nil {
		t.Fatal("restore removed the user's original skill")
	}
	if hasMarker(filepath.Join(claudeDir, "paper")) {
		t.Fatal("restore left the marker behind")
	}
	if _, err := os.Stat(filepath.Join(codexDir, "paper")); !os.IsNotExist(err) {
		t.Fatal("restore left the copy in Codex")
	}
	// Still stored, so it can be enabled again.
	if list, err = SetSkillEnabled("codex", "paper", true); err != nil {
		t.Fatal(err)
	}
	if s, _ := skillByDir(list, "paper"); !s.Enabled {
		t.Fatal("could not enable again after restore")
	}
}

func TestSkillRestorePreservesEditsAcrossAssistants(t *testing.T) {
	for _, order := range []string{"global", "edited-first", "unchanged-first"} {
		t.Run(order, func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			claude, _ := skillAgentDir("claude")
			codex, _ := skillAgentDir("codex")
			writeSkill(t, filepath.Join(claude, "paper"), "v1")
			if err := registerSkill("claude", "paper", "zip"); err != nil {
				t.Fatal(err)
			}
			if _, err := SetSkillEnabled("codex", "paper", true); err != nil {
				t.Fatal(err)
			}
			writeSkill(t, filepath.Join(claude, "paper"), "v2")
			if order == "global" {
				if err := clearSkills(); err != nil {
					t.Fatal(err)
				}
			} else {
				agents := []string{"claude", "codex"}
				if order == "unchanged-first" {
					agents[0], agents[1] = agents[1], agents[0]
				}
				for _, agent := range agents {
					if _, err := SetSkillEnabled(agent, "paper", false); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, root := range []string{claude, codex} {
				if _, err := os.Stat(filepath.Join(root, "paper")); !os.IsNotExist(err) {
					t.Fatal("unexpected folder after restore", err)
				}
			}
			for _, agent := range []string{"claude", "codex"} {
				if _, err := SetSkillEnabled(agent, "paper", true); err != nil {
					t.Fatal(err)
				}
				root, _ := skillAgentDir(agent)
				assertRuntimeFile(t, filepath.Join(root, "paper", "SKILL.md"), "v2")
			}
		})
	}
}

func TestSkillBothCopiesEditedPreservesBoth(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	claude, _ := skillAgentDir("claude")
	codex, _ := skillAgentDir("codex")
	writeSkill(t, filepath.Join(claude, "notes"), "v1")
	if err := registerSkill("claude", "notes", skillSourceZip); err != nil {
		t.Fatal(err)
	}
	if _, err := SetSkillEnabled("codex", "notes", true); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, filepath.Join(claude, "notes"), "claude edit")
	writeSkill(t, filepath.Join(codex, "notes"), "codex edit")
	if err := clearSkills(); err != nil {
		t.Fatal(err)
	}
	assertRuntimeFile(t, filepath.Join(skillFiles("notes"), "SKILL.md"), "codex edit")
	copies, err := filepath.Glob(filepath.Join(skillRoot(), "recovery", "claude-*", "notes", "SKILL.md"))
	if err != nil || len(copies) != 1 {
		t.Fatal("missing conflicting version", err)
	}
	assertRuntimeFile(t, copies[0], "claude edit")
}

func TestSkillMetadataCannotReplaceUserDirectoriesOrFollowLinks(t *testing.T) {
	for _, kind := range []string{"directory", "linked-bases", "linked-recovery"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			outside := t.TempDir()
			claude, _ := skillAgentDir("claude")
			codex, _ := skillAgentDir("codex")
			writeSkill(t, filepath.Join(claude, "notes"), "v1")
			if err := registerSkill("claude", "notes", skillSourceZip); err != nil {
				t.Fatal(err)
			}
			base := skillBase("codex", "notes")
			if kind == "directory" {
				if err := os.MkdirAll(base, 0700); err != nil {
					t.Fatal(err)
				}
				if _, err := SetSkillEnabled("codex", "notes", true); err == nil {
					t.Error("removed an unexpected directory")
				}
				if info, err := os.Stat(base); err != nil || !info.IsDir() {
					t.Fatal("directory lost")
				}
				return
			}
			if _, err := SetSkillEnabled("codex", "notes", true); err != nil {
				t.Fatal(err)
			}
			writeSkill(t, filepath.Join(claude, "notes"), "claude edit")
			writeSkill(t, filepath.Join(codex, "notes"), "codex edit")
			subdir, agent := "bases", "claude"
			if kind == "linked-recovery" {
				subdir, agent = "recovery", "codex"
				if _, err := SetSkillEnabled("claude", "notes", false); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(outside, filepath.Join(skillRoot(), subdir)); err != nil {
				t.Skip("links unavailable")
			}
			if _, err := SetSkillEnabled(agent, "notes", false); err == nil {
				t.Error("followed a link")
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Error("wrote outside the shared folder")
			}
			dir, _ := skillAgentDir(agent)
			assertRuntimeFile(t, filepath.Join(dir, "notes", "SKILL.md"), agent+" edit")
		})
	}
}

func TestSkillNeverOverwritesUserFolder(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	claudeDir, _ := skillAgentDir("claude")
	codexDir, _ := skillAgentDir("codex")
	writeSkill(t, filepath.Join(claudeDir, "tool"), "ours")
	writeSkill(t, filepath.Join(codexDir, "tool"), "theirs")
	if _, err := ImportSkill("claude", "tool"); err != nil {
		t.Fatal(err)
	}
	list, err := ListSkills("codex")
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := skillByDir(list, "tool"); !s.Conflict || s.Enabled {
		t.Fatalf("conflict not reported: %+v", s)
	}
	if _, err := SetSkillEnabled("codex", "tool", true); err == nil {
		t.Fatal("overwrote the user's folder")
	}
	if _, err := SetSkillEnabled("codex", "tool", false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(codexDir, "tool", "SKILL.md"))
	if string(data) != "theirs" {
		t.Fatal("user's folder was changed")
	}
}

func TestSkillDisableKeepsEditsAndRejectsBadNames(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	claudeDir, _ := skillAgentDir("claude")
	writeSkill(t, filepath.Join(claudeDir, "notes"), "v1")
	if _, err := ImportSkill("claude", "notes"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "notes", "SKILL.md"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SetSkillEnabled("claude", "notes", false); err != nil {
		t.Fatal(err)
	}
	if _, err := SetSkillEnabled("claude", "notes", true); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(claudeDir, "notes", "SKILL.md"))
	if string(data) != "v2" {
		t.Fatalf("hand edit lost: %q", data)
	}
	for _, bad := range []string{"../x", "a/b", ".hidden", ""} {
		if _, err := ImportSkill("claude", bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, err := ListSkills("gemini"); err == nil {
		t.Fatal("accepted an unknown assistant")
	}
}

func TestDisableSkillPreservesLiveCopyWhenStagingFails(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	agentDir, _ := skillAgentDir("claude")
	live := filepath.Join(agentDir, "notes")
	writeSkill(t, live, "saved")
	if _, err := ImportSkill("claude", "notes"); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, live, "unsaved edit")
	large := filepath.Join(live, "large.bin")
	f, err := os.Create(large)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxSkillBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := SetSkillEnabled("claude", "notes", false); !errors.Is(err, errSkillTooLarge) {
		t.Fatalf("disable = %v, want size limit error", err)
	}
	if !hasMarker(live) {
		t.Fatal("failed disable lost the live marker")
	}
	assertRuntimeFile(t, filepath.Join(live, "SKILL.md"), "unsaved edit")
	assertRuntimeFile(t, filepath.Join(skillFiles("notes"), "SKILL.md"), "saved")
	if st, err := os.Stat(large); err != nil || st.Size() != maxSkillBytes+1 {
		t.Fatalf("failed disable lost the large edited file: %v", err)
	}
	if tmp := leftovers(t, filepath.Dir(skillFiles("notes"))); len(tmp) != 0 {
		t.Fatalf("abandoned staging: %v", tmp)
	}

	if err := os.Remove(large); err != nil {
		t.Fatal(err)
	}
	if _, err := SetSkillEnabled("claude", "notes", false); err != nil {
		t.Fatal(err)
	}
	assertRuntimeFile(t, filepath.Join(skillFiles("notes"), "SKILL.md"), "unsaved edit")
}

func TestDisableSkillKeepsOtherManagedDotNewSkill(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	agentDir, _ := skillAgentDir("claude")
	for _, dir := range []string{"draft", "draft.new"} {
		writeSkill(t, filepath.Join(agentDir, dir), dir)
		if _, err := ImportSkill("claude", dir); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill(t, filepath.Join(agentDir, "draft"), "updated")
	if _, err := SetSkillEnabled("claude", "draft", false); err != nil {
		t.Fatal(err)
	}
	assertRuntimeFile(t, filepath.Join(skillFiles("draft"), "SKILL.md"), "updated")
	assertRuntimeFile(t, filepath.Join(skillFiles("draft.new"), "SKILL.md"), "draft.new")
	if _, err := SetSkillEnabled("codex", "draft.new", true); err != nil {
		t.Fatalf("could not enable other skill: %v", err)
	}
}

func TestSkillOwnershipRequiresRegularMarkerAndSkillFile(t *testing.T) {
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			writeSpecial := func(path, content string) {
				t.Helper()
				if kind == "directory" {
					if err := os.MkdirAll(path, 0o755); err != nil {
						t.Fatal(err)
					}
					return
				}
				target := filepath.Join(t.TempDir(), "outside")
				if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}

			claudeDir, _ := skillAgentDir("claude")
			codexDir, _ := skillAgentDir("codex")
			writeSkill(t, filepath.Join(claudeDir, "tool"), "original")
			if _, err := ImportSkill("claude", "tool"); err != nil {
				t.Fatal(err)
			}

			external := filepath.Join(codexDir, "tool")
			writeSkill(t, external, "external")
			writeSpecial(filepath.Join(external, skillMarker), "enabled\n")
			if hasMarker(external) {
				t.Fatal("special file accepted as marker")
			}
			list, err := ListSkills("codex")
			if s, _ := skillByDir(list, "tool"); err != nil || s.Enabled || !s.Conflict {
				t.Fatalf("unexpected state: %+v %v", s, err)
			}
			if err := clearSkills(); err != nil {
				t.Fatal(err)
			}
			assertRuntimeFile(t, filepath.Join(external, "SKILL.md"), "external")

			malformed := filepath.Join(codexDir, "broken")
			if err := os.MkdirAll(malformed, 0o755); err != nil {
				t.Fatal(err)
			}
			writeSpecial(filepath.Join(malformed, "SKILL.md"), "external")
			if isSkillFolder(malformed) {
				t.Fatal("special file accepted as SKILL.md")
			}
			if _, err := ImportSkill("codex", "broken"); err == nil {
				t.Fatal("import accepted non-regular SKILL.md")
			}
			writeSkill(t, filepath.Join(codexDir, "external"), "user's skill")
			writeSpecial(filepath.Join(codexDir, "external", skillMarker), "imported\n")
			if _, err := ImportSkill("codex", "external"); err == nil {
				t.Fatal("import accepted non-regular marker")
			}
		})
	}
}
