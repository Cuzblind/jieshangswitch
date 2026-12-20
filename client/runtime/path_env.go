package clientruntime

import (
	"path/filepath"
	"strings"
	"sync"
)

// toolBinDir is where writeLauncher puts the claude/codex shims.
func toolBinDir() string { return filepath.Join(toolRoot(), "bin") }

// legacyToolPathEntry is what an earlier build wrote by mistake: the tools
// root itself, which holds no launchers. Compare it without any separator:
// on Windows the old build stored "<root>;", and splitting PATH on ";"
// leaves "<root>".
func legacyToolPathEntry() string { return toolRoot() }

// Both assistants share one directory. Migrate the old entry and add the
// new one in one read/modify/write, including when installs overlap.
var toolPathMu sync.Mutex

func ensurePersistentToolPath() error {
	toolPathMu.Lock()
	defer toolPathMu.Unlock()
	return ensureUserPath(toolBinDir())
}

func removePersistentToolPath() error {
	toolPathMu.Lock()
	defer toolPathMu.Unlock()
	return removeUserPath(toolBinDir())
}

// Keep other PATH entries verbatim, including unexpanded variables and
// empty segments. Run these pure transformations in tests on every OS.
func samePathEntry(a, b string) bool {
	clean := func(s string) string { return strings.TrimRight(strings.TrimSpace(s), `\/`) }
	return strings.EqualFold(clean(a), clean(b))
}

func editWindowsPath(raw, dir, legacy string, add bool) string {
	if raw == "" {
		if add {
			return dir
		}
		return ""
	}
	parts := strings.Split(raw, ";")
	out := parts[:0]
	found := false
	for _, p := range parts {
		if samePathEntry(p, legacy) {
			continue
		}
		if samePathEntry(p, dir) {
			if !add {
				continue
			}
			found = true
		}
		out = append(out, p)
	}
	if add && !found {
		out = append(out, dir)
	}
	return strings.Join(out, ";")
}
