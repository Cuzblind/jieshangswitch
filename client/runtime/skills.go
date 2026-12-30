package clientruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Skill management is local only. A skill is a folder with a SKILL.md in
// ~/.claude/skills or ~/.codex/skills. Importing one keeps a copy in
// ~/.jieshangai/skills/files; enabling it for an assistant copies that folder
// into the assistant's directory with a marker file. Only marked folders are
// ever removed, so a skill the user added by hand is never deleted.
// Copies are used instead of symlinks, which need extra rights on Windows.

const (
	skillMarker    = ".jieshangai-skill"
	maxSkillBytes  = 50 << 20
	maxSkillFiles  = 5000
	maxSkillsCount = 200
	skillImported  = "imported"
	skillInstalled = "installed"
	skillEnabled   = "enabled"
)

var errSkillTooLarge = errors.New("这个 Skill 太大了（超过 50 MB 或 5000 个文件）")

const maxSkillDirRunes = 64

// skillDirProblem says why a folder name cannot be managed, or "" when it can.
// Everyday names (Chinese, spaces, brackets) are fine; only names that could
// leave the skills folder or that Windows cannot create are refused. Listing
// and importing share this rule, so a listed folder never fails to import.
func skillDirProblem(dir string) string {
	switch {
	case dir == "" || dir == "." || dir == ".." || !utf8.ValidString(dir):
		return "文件夹名无效"
	case strings.HasPrefix(dir, "."):
		return "以点开头的文件夹不会被助手读取"
	case utf8.RuneCountInString(dir) > maxSkillDirRunes:
		return "文件夹名太长（超过 64 个字）"
	case strings.ContainsAny(dir, `/\:*?"<>|`) || strings.IndexFunc(dir, unicode.IsControl) >= 0:
		return "文件夹名含有不能使用的字符"
	case strings.HasSuffix(dir, " ") || strings.HasSuffix(dir, "."):
		return "文件夹名不能以空格或点结尾"
	}
	if reservedSkillDirName(dir) {
		return "这是 Windows 保留的名字"
	}
	return ""
}

func reservedSkillDirName(dir string) bool {
	base, _, _ := strings.Cut(strings.ToLower(dir), ".")
	base = strings.TrimRight(base, " ")
	switch base {
	case "con", "prn", "aux", "nul", "conin$", "conout$":
		return true
	}
	if strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt") {
		digit, size := utf8.DecodeRuneInString(base[3:])
		return len(base) == 3+size && (digit >= '1' && digit <= '9' || strings.ContainsRune("¹²³", digit))
	}
	return false
}

type Skill struct {
	Dir         string `json:"dir"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Origin is the assistant the skill was imported from.
	Origin string `json:"origin,omitempty"`
	// Source is set for app-installed skills. Older records may omit it.
	Source string `json:"source,omitempty"`
	// Derived on every read, never stored.
	Enabled  bool `json:"enabled"`
	Managed  bool `json:"managed"`
	Conflict bool `json:"conflict,omitempty"`
	// Unsupported says why an unmanaged folder cannot be taken under management.
	Unsupported string `json:"unsupported,omitempty"`
}

var skillMu sync.Mutex

func skillAgentDir(agent string) (string, error) {
	switch agent {
	case "claude":
		return filepath.Join(homeDir(), ".claude", "skills"), nil
	case "codex":
		return filepath.Join(homeDir(), ".codex", "skills"), nil
	}
	return "", errors.New("请选择 Claude Code 或 Codex")
}

func skillRoot() string      { return filepath.Join(homeDir(), ".jieshangai", "skills") }
func skillIndexPath() string { return filepath.Join(skillRoot(), "index.json") }
func skillFiles(dir string) string {
	return filepath.Join(skillRoot(), "files", dir)
}

func loadSkills() ([]Skill, error) {
	if !plainClaudePath(homeDir(), skillIndexPath(), false, runtimeLink) ||
		!plainClaudePath(homeDir(), filepath.Join(skillRoot(), "files"), true, runtimeLink) {
		return nil, errSkillStorage
	}
	data, err := os.ReadFile(skillIndexPath())
	if os.IsNotExist(err) {
		return []Skill{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Skill
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, errors.New("Skills 记录已损坏，原文件未改动")
	}
	for _, s := range list {
		if skillDirProblem(s.Dir) != "" {
			return nil, errors.New("Skills 目录记录无效，原文件未改动")
		}
	}
	return list, nil
}

func saveSkills(list []Skill) error {
	clean := make([]Skill, len(list))
	for i, s := range list {
		clean[i] = Skill{Dir: s.Dir, Name: s.Name, Description: s.Description, Origin: s.Origin, Source: s.Source}
	}
	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(skillRoot(), 0o700); err != nil {
		return err
	}
	return writeRuntimeFile(skillIndexPath(), data, 0o600)
}

// readSkillMeta takes name and description from the SKILL.md front matter.
func readSkillMeta(dir, fallback string) (string, string) {
	f, err := os.Open(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return fallback, ""
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, 16<<10))
	lines := strings.Split(strings.ReplaceAll(string(head), "\r\n", "\n"), "\n")
	name, desc := fallback, ""
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return name, desc
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch strings.TrimSpace(key) {
		case "name":
			if value != "" {
				name = value
			}
		case "description":
			desc = value
		}
	}
	return clip(name, 80), clip(desc, 240)
}

func clip(s string, n int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func isSkillFolder(path string) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() {
		return false
	}
	return isRegularSkillFile(filepath.Join(path, "SKILL.md"))
}

// linkedSkillFolder reports a symlink or junction that leads to a skill. Copies
// never follow links, so such a folder is listed but cannot be managed.
func linkedSkillFolder(path string) bool {
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
		return false
	}
	target, err := os.Stat(path)
	if err != nil || !target.IsDir() {
		return false
	}
	return isRegularSkillFile(filepath.Join(path, "SKILL.md"))
}

func isRegularSkillFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func skillMarkerKind(path string) string {
	marker := filepath.Join(path, skillMarker)
	if !isRegularSkillFile(marker) {
		return ""
	}
	f, err := os.Open(marker)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil || len(data) == 64 {
		return ""
	}
	kind := strings.TrimSpace(string(data))
	switch kind {
	case skillImported, skillInstalled, skillEnabled:
		return kind
	}
	return ""
}

func hasMarker(path string) bool {
	return skillMarkerKind(path) != ""
}

// copySkill copies regular files only; links are skipped rather than followed
// so a skill can never pull in files from elsewhere on the disk.
func copySkill(src, dst string) error {
	var files int
	var total int64
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == skillMarker {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files++
		if files > maxSkillFiles || info.Size() > maxSkillBytes-total {
			return errSkillTooLarge
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		opened, err := in.Stat()
		if err != nil {
			return err
		}
		if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			return errors.New("Skill 文件在复制期间发生了变化，请重试")
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm()|0o200)
		if err != nil {
			return err
		}
		written, copyErr := io.Copy(out, io.LimitReader(in, info.Size()+1))
		if err := errors.Join(copyErr, out.Close()); err != nil {
			return err
		}
		if written != info.Size() {
			return errors.New("Skill 文件在复制期间发生了变化，请重试")
		}
		total += written
		return nil
	})
}

// placeSkill copies a folder next to its destination and renames it into place.
func placeSkill(src, dst, marker string) error {
	stage, err := os.MkdirTemp(filepath.Dir(dst), ".jieshangai-tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tmp := filepath.Join(stage, "skill")
	if err := copySkill(src, tmp); err != nil {
		return err
	}
	if !isSkillFolder(tmp) {
		return errors.New("Skill 缺少有效的 SKILL.md")
	}
	if marker != "" {
		if err := os.WriteFile(filepath.Join(tmp, skillMarker), []byte(marker+"\n"), 0o644); err != nil {
			return err
		}
	}
	return os.Rename(tmp, dst)
}

func findSkill(list []Skill, dir string) int {
	for i := range list {
		if list[i].Dir == dir {
			return i
		}
	}
	return -1
}

// skillState says whether a managed skill is live in an assistant's directory,
// and whether a folder of the same name belongs to the user instead.
func skillState(agentDir, dir string) (enabled, conflict bool) {
	path := filepath.Join(agentDir, dir)
	if _, err := os.Lstat(path); err != nil {
		return false, false
	}
	if isSkillFolder(path) && hasMarker(path) {
		return true, false
	}
	return false, true
}

func listSkills(agent string) ([]Skill, error) {
	agentDir, err := skillAgentDir(agent)
	if err != nil {
		return nil, err
	}
	stored, err := loadSkills()
	if err != nil {
		return nil, err
	}
	out := make([]Skill, 0, len(stored))
	known := map[string]bool{}
	for _, s := range stored {
		s.Managed = true
		s.Enabled, s.Conflict = skillState(agentDir, s.Dir)
		known[s.Dir] = true
		out = append(out, s)
	}
	entries, _ := os.ReadDir(agentDir)
	for _, e := range entries {
		dir := e.Name()
		path := filepath.Join(agentDir, dir)
		if known[dir] || strings.HasPrefix(dir, ".") {
			continue
		}
		problem := ""
		switch {
		case isSkillFolder(path):
			problem = skillDirProblem(dir)
		case linkedSkillFolder(path):
			problem = "这是链接文件夹，暂不支持纳入管理"
		default:
			continue
		}
		name, desc := readSkillMeta(path, dir)
		out = append(out, Skill{Dir: dir, Name: name, Description: desc, Enabled: true, Unsupported: problem})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Managed != out[j].Managed {
			return out[i].Managed
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func ListSkills(agent string) ([]Skill, error) {
	skillMu.Lock()
	defer skillMu.Unlock()
	return listSkills(agent)
}

// ImportSkill takes a folder the user already has under management. The
// folder stays where it is and only gains a marker; a copy is kept so the
// skill can be enabled for the other assistant or after being disabled.
func ImportSkill(agent, dir string) ([]Skill, error) {
	skillMu.Lock()
	defer skillMu.Unlock()
	if err := registerSkill(agent, dir, ""); err != nil {
		return nil, err
	}
	return listSkills(agent)
}

// registerSkill requires skillMu and takes ownership of a live skill folder.
func registerSkill(agent, dir, source string) error {
	agentDir, err := skillAgentDir(agent)
	if err != nil {
		return err
	}
	if problem := skillDirProblem(dir); problem != "" {
		return errors.New("Skill " + problem)
	}
	stored, err := loadSkills()
	if err != nil {
		return err
	}
	key := skillPathKey(dir)
	for _, skill := range stored {
		if skillPathKey(skill.Dir) == key {
			return errors.New("已经有同名的 Skill")
		}
	}
	if len(stored) >= maxSkillsCount {
		return errors.New("Skills 太多了，请先删掉一些")
	}
	src := filepath.Join(agentDir, dir)
	// A marker without an index entry (lost index, folder copied from another
	// machine) is stale; the folder is unmanaged and the marker is rewritten below.
	if !isSkillFolder(src) {
		return errors.New("没有找到这个 Skill，或它缺少 SKILL.md")
	}
	marker := filepath.Join(src, skillMarker)
	if st, err := os.Lstat(marker); err == nil && !st.Mode().IsRegular() {
		return errors.New("Skill 的管理标记不是普通文件，原文件未改动")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	previous, err := snapshotRuntimeFile(marker)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(skillRoot(), "files"), 0o700); err != nil {
		return err
	}
	if err := forgetSkillBase(agent, dir); err != nil {
		return err
	}
	if err := os.RemoveAll(skillFiles(dir)); err != nil {
		return err
	}
	if err := placeSkill(src, skillFiles(dir), ""); err != nil {
		return err
	}
	name, desc := readSkillMeta(src, dir)
	skill := Skill{Dir: dir, Name: name, Description: desc, Source: source}
	kind := skillInstalled
	if source == "" {
		kind, skill.Origin = skillImported, agent
	}
	if err := writeRuntimeFile(marker, []byte(kind+"\n"), 0o644); err != nil {
		return errors.Join(errors.New("没能标记这个 Skill"), err, os.RemoveAll(skillFiles(dir)))
	}
	if err := previous.rollbackOnError(saveSkills(append(stored, skill))); err != nil {
		return errors.Join(err, os.RemoveAll(skillFiles(dir)))
	}
	return nil
}

func SetSkillEnabled(agent, dir string, on bool) ([]Skill, error) {
	skillMu.Lock()
	defer skillMu.Unlock()
	agentDir, err := skillAgentDir(agent)
	if err != nil {
		return nil, err
	}
	stored, err := loadSkills()
	if err != nil {
		return nil, err
	}
	if findSkill(stored, dir) < 0 {
		return nil, errors.New("没有找到这个 Skill")
	}
	enabled, conflict := skillState(agentDir, dir)
	switch {
	case on && conflict:
		return nil, errors.New("助手目录里已有同名文件夹，接上AI不会覆盖它")
	case on && !enabled:
		if err := os.MkdirAll(agentDir, 0o755); err != nil {
			return nil, err
		}
		if err := forgetSkillBase(agent, dir); err != nil {
			return nil, err
		}
		if err := placeSkill(skillFiles(dir), filepath.Join(agentDir, dir), skillEnabled); err != nil {
			return nil, errors.New("没能启用这个 Skill：" + err.Error())
		}
	case !on && enabled:
		if err := disableSkill(agent, agentDir, dir); err != nil {
			return nil, err
		}
	}
	return listSkills(agent)
}

// A live copy normally matches the shared folder. If the other assistant
// publishes edits first, remember the pre-edit content across restarts.
// Keep the existing marker format compatible with installed clients.
func skillBase(agent, dir string) string {
	return filepath.Join(skillRoot(), "bases", agent, dir)
}

var errSkillStorage = errors.New("Skills 存储路径或记录异常，已保留原文件")

// Only manage a regular file containing our fixed-length fingerprint.
func readSkillBase(agent, dir string) (string, error) {
	path := skillBase(agent, dir)
	if !plainClaudePath(homeDir(), path, false, runtimeLink) {
		return "", errSkillStorage
	}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	const size = sha256.Size * 2
	raw, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil || len(raw) != size {
		return "", errSkillStorage
	}
	if _, err := hex.DecodeString(string(raw)); err != nil {
		return "", errSkillStorage
	}
	return string(raw), nil
}

func forgetSkillBase(agent, dir string) error {
	if hash, err := readSkillBase(agent, dir); err != nil || hash == "" {
		return err
	}
	if err := os.Remove(skillBase(agent, dir)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func skillFingerprint(root string) (string, error) {
	h := sha256.New()
	files, bytes := 0, int64(0)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == skillMarker && !entry.IsDir() {
			return nil
		}
		if entry.IsDir() {
			fmt.Fprintf(h, "d%q\n", filepath.ToSlash(rel))
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("Skill 含链接或特殊文件，原目录已保留")
		}
		files++
		bytes += info.Size()
		if files > maxSkillFiles || bytes > maxSkillBytes {
			return errSkillTooLarge
		}
		fmt.Fprintf(h, "f%q %d %d\n", filepath.ToSlash(rel), info.Mode().Perm()|0200, info.Size())
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !os.SameFile(st, info) {
			return errSkillChanged
		}
		n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
		if err != nil {
			return err
		}
		if n != info.Size() {
			return errSkillChanged
		}
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

var errSkillChanged = errors.New("Skill 文件在复制期间发生了变化，请重试")

// disableSkill keeps hand edits made in the assistant's copy, then removes it.
func disableSkill(agent, agentDir, dir string) error {
	live := filepath.Join(agentDir, dir)
	canonical := skillFiles(dir)
	if err := os.MkdirAll(filepath.Dir(canonical), 0o700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(canonical), ".jieshangai-disable-")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(stage)
		}
	}()
	fresh := filepath.Join(stage, "new")
	if err := copySkill(live, fresh); err != nil {
		return fmt.Errorf("没能保存 Skill 的修改：%w", err)
	}
	if !isSkillFolder(fresh) {
		return errors.New("没能保存 Skill 的修改：缺少有效的 SKILL.md")
	}
	edited, err := skillFingerprint(fresh)
	if err != nil {
		return err
	}
	current, err := skillFingerprint(canonical)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if os.IsNotExist(err) {
		current = ""
	}
	base, err := readSkillBase(agent, dir)
	if err != nil {
		return err
	}
	other := "codex"
	if agent == "codex" {
		other = "claude"
	}
	// Compare the source again before removing it. A skipped symlink or a
	// concurrent edit must never disappear with the staged copy.
	removeLive := func() error {
		actual, err := skillFingerprint(live)
		if err != nil {
			return err
		}
		if actual != edited || !hasMarker(live) {
			return errSkillChanged
		}
		if err := os.RemoveAll(live); err != nil {
			return errors.New("没能停用这个 Skill，请关闭正在使用它的程序后再试")
		}
		return nil
	}
	if current != "" && (edited == current || edited == base) {
		return removeLive()
	}
	otherDir, _ := skillAgentDir(other)
	if on, _ := skillState(otherDir, dir); on && current != "" {
		otherBase := skillBase(other, dir)
		if hash, err := readSkillBase(other, dir); err != nil {
			return err
		} else if hash == "" {
			if err := os.MkdirAll(filepath.Dir(otherBase), 0700); err != nil {
				return err
			}
			if err := writePrivateFile(otherBase, []byte(current)); err != nil {
				return err
			}
		}
	}
	old := filepath.Join(stage, "old")
	if base != "" && current != "" && base != current {
		// Both branches changed. Keep the earlier edit outside the disposable
		// staging directory, even when this is part of a full restore.
		recovery := filepath.Join(skillRoot(), "recovery")
		if !plainClaudePath(homeDir(), recovery, true, runtimeLink) {
			return errSkillStorage
		}
		if err := os.MkdirAll(recovery, 0700); err != nil {
			return err
		}
		saved, err := os.MkdirTemp(recovery, other+"-")
		if err != nil {
			return err
		}
		old = filepath.Join(saved, dir)
	}
	hadOld := true
	if err := os.Rename(canonical, old); os.IsNotExist(err) {
		hadOld = false
	} else if err != nil {
		return err
	}
	if err := os.Rename(fresh, canonical); err != nil {
		if hadOld {
			if restoreErr := os.Rename(old, canonical); restoreErr != nil {
				cleanup = false
				return errors.Join(err, fmt.Errorf("无法恢复原 Skill 副本，副本保存在 %s：%w", old, restoreErr))
			}
		}
		return err
	}
	return removeLive()
}

// DeleteSkill refuses while the skill is still enabled for either assistant.
func DeleteSkill(agent, dir string) ([]Skill, error) {
	skillMu.Lock()
	defer skillMu.Unlock()
	stored, err := loadSkills()
	if err != nil {
		return nil, err
	}
	i := findSkill(stored, dir)
	if i < 0 {
		return nil, errors.New("没有找到这个 Skill")
	}
	for _, a := range []string{"claude", "codex"} {
		d, _ := skillAgentDir(a)
		if on, _ := skillState(d, dir); on {
			return nil, errors.New("请先在 Claude Code 和 Codex 里都停用它，再删除")
		}
	}
	if err := saveSkills(append(stored[:i:i], stored[i+1:]...)); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(skillFiles(dir))
	return listSkills(agent)
}

// clearSkills is part of the global restore. A skill the user had before
// importing stays where it was and only loses its marker; every copy this app
// put there is removed. The stored copies stay so they can be enabled again.
func clearSkills() error {
	skillMu.Lock()
	defer skillMu.Unlock()
	stored, err := loadSkills()
	if err != nil {
		return err
	}
	for _, agent := range []string{"claude", "codex"} {
		agentDir, _ := skillAgentDir(agent)
		for _, s := range stored {
			if on, _ := skillState(agentDir, s.Dir); !on {
				continue
			}
			live := filepath.Join(agentDir, s.Dir)
			if s.Source == "" && s.Origin == agent && skillMarkerKind(live) == skillImported {
				err = os.Remove(filepath.Join(live, skillMarker))
			} else {
				err = disableSkill(agent, agentDir, s.Dir)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

var (
	skillCacheMu sync.Mutex
	skillCache   = map[string][]Skill{}
)

func cacheSkills(agent string, list []Skill) {
	skillCacheMu.Lock()
	defer skillCacheMu.Unlock()
	skillCache[agent] = append([]Skill(nil), list...)
}

func skillSnapshot() map[string][]Skill {
	skillCacheMu.Lock()
	defer skillCacheMu.Unlock()
	if len(skillCache) == 0 {
		return nil
	}
	out := make(map[string][]Skill, len(skillCache))
	for agent, list := range skillCache {
		out[agent] = append([]Skill(nil), list...)
	}
	return out
}
