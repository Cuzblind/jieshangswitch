package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var managedKeys = [...]string{".bashrc", ".claude/settings.json", ".codex/config.toml", ".zshrc"}

const (
	claudeKey = ".claude/settings.json"
	codexKey  = ".codex/config.toml"
)

var siteFiles = [...]string{"codex.env", "codex-catalog.json", "model-prefs.json", "install-stamp.json", "install-error.log"}

func resolveManagedPath(root, key string) (string, error) {
	return managedPathFor(root, key, "")
}

// Validate every manifest key, but only inspect the filesystem for files
// this operation can touch. A broken Claude path must not block Codex.
func managedPathFor(root, key, agent string) (string, error) {
	// Older Windows manifests used backslashes or absolute paths. Normalize
	// separators before checking traversal, and match the canonical spelling.
	key = strings.ReplaceAll(key, "\\", "/")
	for _, part := range strings.Split(key, "/") {
		if part == ".." {
			return "", ErrConfigUnreadable
		}
	}
	name := filepath.FromSlash(key)
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", ErrConfigUnreadable
	}
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(absRoot, name)
		if err != nil {
			return "", ErrConfigUnreadable
		}
		key = filepath.ToSlash(rel)
	}
	for _, allowed := range managedKeys {
		if key == allowed || (runtime.GOOS == "windows" && strings.EqualFold(key, allowed)) {
			path := filepath.Join(absRoot, filepath.FromSlash(allowed))
			if !inRestoreScope(allowed, agent) {
				return path, nil
			}
			return path, checkContainedFile(absRoot, allowed)
		}
	}
	return "", ErrConfigUnreadable
}

// Reject links and special files below the selected home, including Windows
// junctions, before reading, replacing or removing managed artifacts.
func checkContainedFile(root, rel string) error {
	p := root
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		p = filepath.Join(p, part)
		st, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil || !isPlainFileInfo(st, i < len(parts)-1) {
			return ErrConfigUnreadable
		}
	}
	return nil
}

func siteInScope(name, agent string) bool {
	return agent == "" || agent == "codex" && (name == "codex.env" || name == "codex-catalog.json")
}

func (p Paths) checkCleanupPaths(agent string) error {
	if agent == "" || agent == "codex" {
		if err := checkContainedFile(p.Root, legacyTerminalPath); err != nil {
			return err
		}
	}
	for _, key := range managedKeys {
		if !inRestoreScope(key, agent) {
			continue
		}
		if _, err := resolveManagedPath(p.Root, key); err != nil {
			return err
		}
		if err := checkContainedFile(p.Root, key+BackupSuffix); err != nil {
			return err
		}
	}
	for _, name := range siteFiles {
		if !siteInScope(name, agent) {
			continue
		}
		if err := checkContainedFile(p.Root, ".jieshangai/"+name); err != nil {
			return err
		}
	}
	return nil
}
