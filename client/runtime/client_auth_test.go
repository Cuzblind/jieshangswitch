package clientruntime

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Keep every write in a synthetic home, including onboarding backup and
// restore. Windows additionally checks the exact descriptors of this tree.
func checkOnboardingWrites(t *testing.T, snapshot func(*testing.T, string) string, checkFile func(*testing.T, string)) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("RELAY_HOME", root)
	config := filepath.Join(root, ".claude.json")
	if claudeJSONPath() != config || filepath.Dir(claudeOnboardingBackupPath()) != filepath.Join(root, ".jieshangai") {
		t.Fatal("expected an isolated user profile")
	}
	dir := root
	before := make(map[string]string)
	for _, name := range []string{"", "AppData", "Local", "Microsoft", "WindowsApps"} {
		dir = filepath.Join(dir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		before[dir] = snapshot(t, dir)
	}
	if err := os.WriteFile(config, []byte(`{"preserve":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, run := range []func() error{ensureClaudeOnboarding, ensureClaudeOnboarding, restoreClaudeOnboarding} {
		if err := run(); err != nil {
			t.Fatal(err)
		}
		for path, want := range before {
			if snapshot(t, path) != want {
				t.Fatalf("step %d changed permissions on %s", i, filepath.Base(path))
			}
		}
		checkFile(t, config)
		b, err := os.ReadFile(config)
		var doc map[string]bool
		if err != nil || json.Unmarshal(b, &doc) != nil || !doc["preserve"] || doc["hasCompletedOnboarding"] != (i != 2) {
			t.Fatalf("step %d: unexpected config %v, err %v", i, doc, err)
		}
	}
}

func TestOnboardingRequiresRecoverableBackup(t *testing.T) {
	for _, tc := range []string{"blocked", "bad-record", "incomplete-record", "link"} {
		t.Run(tc, func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			path, backup := claudeJSONPath(), claudeOnboardingBackupPath()
			const orig = `{"account":9007199254740993,"hasCompletedOnboarding":false}`
			switch tc {
			case "blocked":
				writeHardeningFixture(t, path, orig)
				if err := os.MkdirAll(backup, 0700); err != nil {
					t.Fatal(err)
				}
			case "bad-record", "incomplete-record":
				writeHardeningFixture(t, path, orig)
				body := map[string]string{"bad-record": "{", "incomplete-record": "{}"}[tc]
				writeHardeningFixture(t, backup, body)
			case "link":
				other := filepath.Join(t.TempDir(), "unrelated")
				writeHardeningFixture(t, other, orig)
				if err := os.Symlink(other, path); err != nil {
					t.Skip("symlinks unavailable")
				}
			}
			if err := ensureClaudeOnboarding(); err == nil {
				t.Error("accepted an unsafe onboarding edit")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != orig {
				t.Fatal("modified configuration without a safe backup", err)
			}
			if tc == "link" {
				if _, err := os.Readlink(path); err != nil {
					t.Fatal("replaced link")
				}
			}
		})
	}
}

func TestOnboardingPreservesLargeValuesAndInterruptedRestore(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	path, backup := claudeJSONPath(), claudeOnboardingBackupPath()
	const orig = `{"account":9007199254740993,"hasCompletedOnboarding":false,"mcpServers":{}}`
	writeHardeningFixture(t, path, orig)
	if err := ensureClaudeOnboarding(); err != nil {
		t.Fatal(err)
	}
	active, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(active, []byte("9007199254740993")) {
		t.Fatal("changed unrelated JSON number", err)
	}
	writeHardeningFixture(t, path, "{")
	if err := restoreClaudeOnboarding(); err == nil {
		t.Fatal("reported success with a partial configuration")
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatal("lost backup during a failed restore", err)
	}
	writeHardeningFixture(t, path, string(active))
	if err := restoreClaudeOnboarding(); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(restored, []byte("9007199254740993")) || !bytes.Contains(restored, []byte(`"hasCompletedOnboarding": false`)) {
		t.Fatal("incomplete restore", err)
	}
}

func TestOnboardingRestorePreflightOnlyChecksOwnedState(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	writeHardeningFixture(t, claudeJSONPath(), "{")
	if _, _, err := onboardingRestoreState(); err != nil {
		t.Fatal("an unrelated Claude file prevented restore", err)
	}
	writeHardeningFixture(t, claudeOnboardingBackupPath(), "{}")
	if _, err := scopedSnapshots("codex"); err != nil {
		t.Fatal("unrelated backup blocked Codex restore", err)
	}
	if _, err := scopedSnapshots("claude"); err == nil {
		t.Fatal("accepted an incomplete backup for restore")
	}
	if _, err := os.Stat(claudeOnboardingBackupPath()); err != nil {
		t.Fatal("lost original backup", err)
	}
}

func TestPrivateWriteNeverUsesPredictableTempOrDeletesDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".tmp", []byte("unrelated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(path, []byte("private")); err == nil {
		t.Fatal("replaced an existing directory")
	}
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		t.Fatal("lost original directory", err)
	}
	if data, err := os.ReadFile(path + ".tmp"); err != nil || string(data) != "unrelated" {
		t.Fatal("clobbered a different file", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatal("left private data behind", err)
	}
}
