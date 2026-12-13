//go:build windows

package clientruntime

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGUIRootsHonorWindowsTestIsolation(t *testing.T) {
	home, unrelated := t.TempDir(), t.TempDir()
	t.Setenv("RELAY_HOME", home)
	t.Setenv("LOCALAPPDATA", unrelated)
	t.Setenv("CLAUDE_USER_DATA_DIR", "")
	_, third, err := resolveGUIConfigDirs()
	if err != nil || third != filepath.Join(home, "AppData", "Local", "Claude-3p") {
		t.Fatalf("expected isolated profile, got %q, %v", third, err)
	}
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "local_override"))
	t.Setenv("CLAUDE_USER_DATA_DIR", unrelated)
	if _, _, err := resolveGUIConfigDirs(); !errors.Is(err, errGUIAmbiguous) {
		t.Fatal("custom profile must not receive credentials")
	}
	roots := guiConfigRootCandidates()
	if len(roots) != 3 || roots[0][1] != filepath.Join(home, "local_override", "Claude-3p") {
		t.Fatal("unexpected roots")
	}
	for _, pair := range roots {
		for _, dir := range pair {
			if !safeGUIConfigPath(filepath.Join(dir, "claude_desktop_config.json")) {
				t.Fatal("trusted candidate blocked")
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("created user data")
			}
		}
	}
	for _, dir := range []string{unrelated, filepath.Join(home, "local_override", "Claude-3p-other"), filepath.Join(home, "local_override", "Packages", "Claude_FAKE", "LocalCache", "Local", "Claude-3p")} {
		if safeGUIConfigPath(filepath.Join(dir, "claude_desktop_config.json")) {
			t.Fatal("untrusted path accepted")
		}
	}
}
