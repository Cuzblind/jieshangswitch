package core

// Backup + fingerprint + restore (TRD §11.0 / M4). Shared with
// install/sh/install.sh (/i) and install/sh/uninstall.sh (/u), which read and
// write the same manifest byte-for-byte.
//
// Manifest: ~/.jieshangai/backup-manifest.tsv
//   line 1: "# jieshangai backup manifest v1"
//   optional comment recording the Claude origin for fallback cleanup
//   then one line per touched user file, sorted by path (bytewise):
//   <path relative to root>\t<had_original 0|1>\t<sha256 of backup|->\t<sha256 of our last write|->
//
// First write of each file: copy original to <file>.jieshangai.bak (an existing
// .bak from an older /i is adopted) and record its fingerprint. Each write
// records the fingerprint of what we wrote.
//
// Restore (= /u):
//   1. any tracked file whose current hash != our last write -> user edited
//      after our write -> ErrNeedsConfirm unless Confirm; nothing changed.
//   2. verify originals and restore them verbatim; only strip files without
//      usable backups. A file we created is removed if it becomes empty.
//   3. remove the manifest, consumed backups and any empty site directory.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	manifestName       = "backup-manifest.tsv"
	manifestHeader     = "# jieshangai backup manifest v1"
	claudeOriginPrefix = "# jieshangai Claude origin: "

	// NoBackupMessage is the exact copy /u prints when no backup was used.
	NoBackupMessage = "已去掉我们加的设置。如果你以前自己选过模型，需要重新选一次。"
	// RestoredMessage is what /u prints when at least one backup was used
	// (CLIENT-ZERO-BASE-COPY ③ 完成).
	RestoredMessage = "已经恢复好了。"
	// EditedNotice is the client's restore-edited line (CLIENT-ZERO-BASE-COPY ③,
	// restore-edited.png), verbatim.
	EditedNotice = "你后来自己改过的地方，也会一起恢复。"
	// EditedConfirmPrompt is the one line /u prints before asking to continue.
	EditedConfirmPrompt = EditedNotice + "要恢复请输入 y 后按回车："
	// DeclinedMessage is printed when the user does not confirm.
	DeclinedMessage = "没有动任何文件。"
)

type BackupEntry struct {
	HadOriginal bool
	Original    string // fingerprint of the backed-up original
	Written     string // fingerprint of our last write
}

type manifest struct {
	writes       *configWrites
	path         string
	root         string
	exists       bool
	claudeOrigin string
	Files        map[string]*BackupEntry // key: path relative to Root
}

func (p Paths) manifestPath() string { return filepath.Join(p.Dir(), manifestName) }

func (p Paths) loadManifest() (*manifest, error) { return p.loadManifestFor("") }

func (p Paths) loadManifestFor(agent string) (*manifest, error) {
	if err := checkContainedFile(p.Root, ".jieshangai/"+manifestName); err != nil {
		return nil, err
	}
	m := &manifest{path: p.manifestPath(), root: p.Root, Files: map[string]*BackupEntry{}}
	raw, err := os.ReadFile(m.path)
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	m.exists = true
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if origin, ok := strings.CutPrefix(line, claudeOriginPrefix); ok && m.claudeOrigin == "" {
			if _, err := NormalizeOrigin(origin); err == nil {
				m.claudeOrigin = strings.TrimSpace(origin)
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 4 || (f[1] != "0" && f[1] != "1") || !validFingerprint(f[2]) || !validFingerprint(f[3]) {
			return nil, ErrConfigUnreadable
		}
		dash := func(s string) string {
			if s == "-" {
				return ""
			}
			return strings.ToLower(s)
		}
		path, err := managedPathFor(m.root, f[0], agent)
		if err != nil {
			return nil, err
		}
		key := m.key(path)
		if _, duplicate := m.Files[key]; duplicate {
			return nil, ErrConfigUnreadable
		}
		m.Files[key] = &BackupEntry{HadOriginal: f[1] == "1", Original: dash(f[2]), Written: dash(f[3])}
	}
	return m, nil
}

func validFingerprint(value string) bool {
	if value == "-" {
		return true
	}
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == sha256.Size
}

func (m *manifest) keys() []string {
	ks := make([]string, 0, len(m.Files))
	for k := range m.Files {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (m *manifest) key(path string) string {
	root, _ := filepath.Abs(m.root)
	full, _ := filepath.Abs(path)
	rel, _ := filepath.Rel(root, full)
	return filepath.ToSlash(rel)
}

func (m *manifest) abs(key string) string {
	return filepath.Join(m.root, filepath.FromSlash(key))
}

func (m *manifest) save() error {
	if len(m.Files) == 0 {
		if err := os.Remove(m.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(manifestHeader + "\n")
	if m.claudeOrigin != "" {
		b.WriteString(claudeOriginPrefix + m.claudeOrigin + "\n")
	}
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	for _, k := range m.keys() {
		e := m.Files[k]
		had := "0"
		if e.HadOriginal {
			had = "1"
		}
		b.WriteString(k + "\t" + had + "\t" + dash(e.Original) + "\t" + dash(e.Written) + "\n")
	}
	return m.writes.write(m.path, []byte(b.String()), 0o600)
}

// backupOnce mirrors backup_once in install.sh.
func (m *manifest) backupOnce(path string) error {
	k := m.key(path)
	if _, err := resolveManagedPath(m.root, k); err != nil {
		return err
	}
	if err := checkContainedFile(m.root, k+BackupSuffix); err != nil {
		return err
	}
	if _, ok := m.Files[k]; ok {
		return nil
	}
	bak := path + BackupSuffix
	e := &BackupEntry{}
	if st, err := os.Stat(bak); err == nil && st.Mode().IsRegular() {
		h, err := fileHash(bak)
		if err != nil {
			return err
		}
		e.HadOriginal, e.Original = true, h
	} else if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := m.writes.write(bak, b, st.Mode().Perm()); err != nil {
			return err
		}
		h, err := fileHash(bak)
		if err != nil {
			return err
		}
		e.HadOriginal, e.Original = true, h
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	m.Files[k] = e
	return m.save()
}

// A model refresh can carry project trust, MCP servers or manual shell
// changes forward. Keep the last known clean fingerprint so restore still
// warns and saves the edited file, including after subsequent refreshes.
func (m *manifest) recordCodexUpdate(path, previous, next string) error {
	if e := m.Files[m.key(path)]; e != nil && e.Written != "" {
		h := hashBytes([]byte(previous))
		if h != e.Written && (!e.HadOriginal || h != e.Original) {
			return nil
		}
	}
	return m.recordWrite(path, []byte(next))
}

// recordWrite mirrors record_write in install.sh.
func (m *manifest) recordWrite(path string, data []byte) error {
	e, ok := m.Files[m.key(path)]
	if !ok {
		return ErrConfigUnreadable
	}
	e.Written = hashBytes(data)
	return m.save()
}

type RestoreOpts struct {
	Confirm bool   // required when a tracked file was edited after our write
	Origin  string // Relay origin for Claude cleanup when no backup can be used
}

// FileResult is the per-file outcome of Restore.
type FileResult struct {
	Path       string
	UsedBackup bool // true: original copied back from backup; false: only our entries removed
}

type RestoreReport struct {
	UsedBackup     bool         // overall: true if at least one file was restored from backup
	Files          []FileResult // one per tracked file, sorted by path
	Edited         []string     // files changed after our write (need/used Confirm)
	Restored       []string     // replaced from backup
	Cleaned        []string     // no usable backup: only our entries removed
	RecoveryCopies []string     // private copies of malformed user edits replaced during restore
}

// Message is the closing line /u prints for this outcome.
func (r RestoreReport) Message() string {
	if r.UsedBackup {
		return RestoredMessage
	}
	return NoBackupMessage
}

// EditedSinceWrite lists tracked files the user changed after our last write.
func (p Paths) EditedSinceWrite() ([]string, error) { return p.EditedForAgent("") }

// EditedForAgent inspects only the restore scope selected in the client.
func (p Paths) EditedForAgent(agent string) ([]string, error) {
	if agent != "" && agent != "codex" && agent != "claude" {
		return nil, ErrBadInput
	}
	configMu.Lock()
	defer configMu.Unlock()
	m, err := p.loadManifestFor(agent)
	if err != nil {
		return nil, err
	}
	return m.edited(agent), nil
}

func (m *manifest) edited(agent string) []string {
	var out []string
	for _, k := range m.keys() {
		if !inRestoreScope(k, agent) {
			continue
		}
		e := m.Files[k]
		if e.Written == "" {
			if k == claudeKey || k == codexKey {
				live, state := inspectArtifact(m.root, k)
				if _, edited := repairWriteState(e, live); state == ConfigMalformed && edited {
					out = append(out, m.abs(k))
				}
			}
			continue
		}
		h, err := fileHash(m.abs(k))
		if err != nil || (h != e.Written && (!e.HadOriginal || h != e.Original)) {
			out = append(out, m.abs(k))
		}
	}
	return out
}

func (m *manifest) matchesOriginal(key string) bool {
	e := m.Files[key]
	if e == nil || !e.HadOriginal || e.Original == "" {
		return false
	}
	hash, err := fileHash(m.abs(key))
	return err == nil && hash == e.Original
}

// Restore is the client's /u. Without Confirm it changes nothing when any
// tracked file was edited after our write.
func (p Paths) Restore(o RestoreOpts) (RestoreReport, error) {
	return p.restore(o, "")
}

// RestoreAgent leaves the other assistant's manifest entries, the shared
// tool path, preferences and desktop login intact.
func (p Paths) RestoreAgent(agent string, o RestoreOpts) (RestoreReport, error) {
	if agent != "claude" && agent != "codex" {
		return RestoreReport{}, ErrConfigUnreadable
	}
	return p.restore(o, agent)
}

func (p Paths) restore(o RestoreOpts, agent string) (RestoreReport, error) {
	configMu.Lock()
	defer configMu.Unlock()
	var r RestoreReport
	m, err := p.loadManifestFor(agent)
	if err != nil {
		return r, err
	}
	remaining := make(map[string]*BackupEntry)
	if agent != "" {
		for key, entry := range m.Files {
			if !inRestoreScope(key, agent) {
				remaining[key] = entry
				delete(m.Files, key)
			}
		}
	}
	r.Edited = m.edited(agent)
	if len(r.Edited) > 0 && !o.Confirm {
		return r, ErrNeedsConfirm
	}
	if err := p.checkCleanupPaths(agent); err != nil {
		return r, err
	}
	backups := make(map[string]originalBackup)
	for _, key := range m.keys() {
		backup, err := readOriginalBackup(m.abs(key), m.Files[key])
		if err != nil {
			return r, err
		}
		if backup != nil {
			backups[key] = *backup
		}
	}
	for _, path := range r.Edited {
		key := m.key(path)
		if agent != "" {
			data, readErr := os.ReadFile(path)
			if os.IsNotExist(readErr) {
				continue
			}
			if readErr != nil {
				return r, readErr
			}
			copyPath, copyErr := p.saveRecoveryCopy(filepath.Base(path), data)
			if copyErr != nil {
				return r, copyErr
			}
			r.RecoveryCopies = append(r.RecoveryCopies, copyPath)
			continue
		}
		if _, ok := backups[key]; !ok || (key != claudeKey && key != codexKey) {
			continue
		}
		live, state := inspectArtifact(p.Root, key)
		if state == ConfigUnreadable {
			return r, ErrConfigUnreadable
		}
		if state == ConfigMalformed {
			copyPath, err := p.saveRecoveryCopy(filepath.Base(path), live)
			if err != nil {
				return r, err
			}
			r.RecoveryCopies = append(r.RecoveryCopies, copyPath)
		}
	}
	// Validate and clean fallback files before consuming any backups.
	if err := p.clearFiles(m, backups, o.Origin, agent); err != nil {
		return r, err
	}
	for _, key := range m.keys() {
		path := m.abs(key)
		backup, ok := backups[key]
		if ok {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return r, err
			}
			if err := atomicWrite(path, backup.data, backup.mode); err != nil {
				return r, err
			}
			r.Restored = append(r.Restored, path)
			r.UsedBackup = true
		} else {
			if !m.Files[key].HadOriginal {
				if err := removeIfLeftEmpty(path); err != nil {
					return r, err
				}
			}
			r.Cleaned = append(r.Cleaned, path)
		}
		r.Files = append(r.Files, FileResult{Path: path, UsedBackup: ok})
	}
	if err := p.clearSiteFiles(agent); err != nil {
		return r, err
	}
	m.Files = remaining
	if agent == "claude" {
		m.claudeOrigin = ""
	}
	if err := m.save(); err != nil {
		return r, err
	}
	for _, path := range r.Restored {
		if err := removeFile(path + BackupSuffix); err != nil {
			return r, err
		}
	}
	_ = os.Remove(p.Dir())
	return r, nil
}

func (p Paths) saveRecoveryCopy(name string, data []byte) (string, error) {
	copyFile, err := CreatePrivateTemp(p.Dir(), name+".recovery.")
	if err != nil {
		return "", err
	}
	path := copyFile.Name()
	if _, err = copyFile.Write(data); err == nil {
		err = copyFile.Sync()
	}
	if closeErr := copyFile.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

type originalBackup struct {
	data []byte
	mode os.FileMode
}

func readOriginalBackup(path string, entry *BackupEntry) (*originalBackup, error) {
	if !entry.HadOriginal || entry.Original == "" {
		return nil, nil
	}
	bak := path + BackupSuffix
	mode, err := existingMode(bak, 0o600)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(bak)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if hashBytes(data) != entry.Original {
		return nil, nil
	}
	return &originalBackup{data: data, mode: mode}, nil
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// removeIfLeftEmpty deletes a file we created when nothing but our (now
// stripped) content was in it. Mirrors remove_if_left_empty in uninstall.sh.
func removeIfLeftEmpty(path string) error {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	switch string(b) {
	case "", "\n", "\r\n", "{}\n":
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func hashBytes(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
