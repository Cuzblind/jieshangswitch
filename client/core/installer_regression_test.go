package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func assertPOSIXMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %04o, want %04o", path, got, want)
	}
}

func TestClaudeCredentialWriteUsesPrivateMode(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{claudeKey: nativeClaude})
			if err := os.Chmod(p.ClaudeSettings(), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := engine.write(t, p, "claude"); err != nil {
				t.Fatal(err)
			}
			assertPOSIXMode(t, p.ClaudeSettings(), 0o600)
			assertPOSIXMode(t, p.ClaudeSettings()+BackupSuffix, 0o644)
			if err := engine.restore(t, p, false); err != nil {
				t.Fatal(err)
			}
			assertPOSIXMode(t, p.ClaudeSettings(), 0o644)
			raw, err := os.ReadFile(p.ClaudeSettings())
			if err != nil || string(raw) != nativeClaude {
				t.Fatalf("original Claude configuration was not restored: %v", err)
			}
		})
	}
}

func TestFallbackRestorePreservesNativeClaudeCredentials(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			for _, tc := range []struct {
				name, live string
			}{
				{"changed-to-native", nativeClaude},
				{"default-native-origin", `{"env":{"ANTHROPIC_API_KEY":"independent-user-key"}}`},
				{"native-matches-historical-digest", nativeClaude},
				{"legacy-stamp", `{"env":{"ANTHROPIC_API_KEY":"independent-user-key"}}`},
			} {
				t.Run(tc.name, func(t *testing.T) {
					p := Paths{Root: t.TempDir()}
					seed(t, p.Root, map[string]string{claudeKey: `{"original":true}`})
					if err := engine.write(t, p, "claude"); err != nil {
						t.Fatal(err)
					}
					if err := os.Remove(p.ClaudeSettings() + BackupSuffix); err != nil {
						t.Fatal(err)
					}
					seed(t, p.Root, map[string]string{claudeKey: tc.live})
					switch tc.name {
					case "native-matches-historical-digest":
						m, err := p.loadManifest()
						if err != nil {
							t.Fatal(err)
						}
						m.Files[claudeKey].Written = hashBytes([]byte(tc.live))
						if err := m.save(); err != nil {
							t.Fatal(err)
						}
					case "legacy-stamp":
						if err := os.Remove(p.manifestPath()); err != nil {
							t.Fatal(err)
						}
						seed(t, p.Root, map[string]string{".jieshangai/install-stamp.json": `{"assistant":"claude"}`})
					}
					if err := engine.restore(t, p, true); err != nil {
						t.Fatal(err)
					}
					raw, err := os.ReadFile(p.ClaudeSettings())
					if err != nil || string(raw) != tc.live {
						t.Fatalf("fallback restore changed native Claude credentials: %v", err)
					}
				})
			}
		})
	}
}

func TestFallbackRestoreUsesRecordedCustomOrigin(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			for _, agent := range []string{"claude", "codex"} {
				if err := engine.write(t, p, agent); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			switch engine {
			case "go":
				_, err = p.Restore(RestoreOpts{})
			case "bash":
				_, err = runScriptErr(t, "uninstall.sh", p.Root)
			case "powershell":
				_, err = runPS1(t, "uninstall.ps1", p.Root)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(p.ClaudeSettings()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("custom-origin Relay settings survived restore: %v", err)
			}
		})
	}
}

func TestClaudeInstallIgnoresUnrelatedDotfileSymlink(t *testing.T) {
	for _, engine := range []configEngine{"bash", "powershell"} {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			outside := filepath.Join(t.TempDir(), "shell-config")
			if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, p.Zshrc()); err != nil {
				t.Skipf("creating symlinks is unavailable: %v", err)
			}
			seed(t, p.Root, map[string]string{repairManifestPath: manifestHeader + "\n.zshrc\t0\t-\t-\n"})
			if err := engine.write(t, p, "claude", "SHELL=/bin/zsh"); err != nil {
				t.Fatal(err)
			}
			live, err := readText(p.ClaudeSettings())
			if err != nil || !strings.Contains(live, "ANTHROPIC_AUTH_TOKEN") {
				t.Fatalf("Claude settings were not written: %v", err)
			}
			link, err := os.Readlink(p.Zshrc())
			if err != nil || link != outside {
				t.Fatalf("installer changed unrelated symlink: %v", err)
			}
			raw, err := os.ReadFile(p.manifestPath())
			if err != nil || !strings.Contains(string(raw), ".zshrc\t0\t-\t-\n") {
				t.Fatalf("installer discarded unrelated manifest row: %v", err)
			}
		})
	}
}

func TestScriptCodexEditorsRejectUnrelatedTablesInsideMarkers(t *testing.T) {
	for _, engine := range []configEngine{"bash", "powershell"} {
		t.Run(string(engine), func(t *testing.T) {
			for _, table := range []string{"[mcp_servers.tools]", "[profiles.work]", "[[other]]"} {
				t.Run(table, func(t *testing.T) {
					p := Paths{Root: t.TempDir()}
					config := "model_provider = 'jieshangai'\n  " + MarkerStart + "  \n" +
						"[model_providers.jieshangai]\nname = 'Relay'\n" + table + "\nenabled = true\n" + MarkerEnd + "\n"
					seed(t, p.Root, map[string]string{
						codexKey:  config,
						claudeKey: `{"env":{"ANTHROPIC_BASE_URL":"https://jieshangai.com","ANTHROPIC_AUTH_TOKEN":"fixture-token"}}`,
					})
					before := tree(t, p.Root)
					if err := engine.restore(t, p, true); err == nil {
						t.Fatal("uninstaller accepted a foreign table inside the markers")
					}
					diffTrees(t, "uninstall refused before publication", before, tree(t, p.Root))
					if err := engine.write(t, p, "codex"); err == nil {
						t.Fatal("installer accepted a foreign table inside the markers")
					}
					after := tree(t, p.Root)
					delete(after, ".jieshangai/install-error.log")
					diffTrees(t, "install refused before publication", before, after)
				})
			}
		})
	}
}

func TestRestoreKeepsReferencedRelativeCodexCatalog(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			for _, literal := range []string{`'../.jieshangai/codex-catalog.json'`, `"../.jieshangai/./codex-catalog.json"`} {
				t.Run(literal, func(t *testing.T) {
					p := Paths{Root: t.TempDir()}
					// The escaped quote and backslash must stay inside the TOML string.
					const nativeLine = `custom = "an escaped \" quote, escaped \\ and # literal"`
					config := "model_provider = 'jieshangai'\nmodel_catalog_json = " + literal + "\n" + nativeLine + "\n"
					seed(t, p.Root, map[string]string{codexKey: config, repairCatalogPath: repairFixtureCatalog})
					if err := engine.restore(t, p, false); err != nil {
						t.Fatal(err)
					}
					raw, err := os.ReadFile(p.CodexCatalog())
					if err != nil || string(raw) != repairFixtureCatalog {
						t.Fatalf("active relative catalog was removed: %v", err)
					}
					live, err := readText(p.CodexConfig())
					if err != nil || live != "model_catalog_json = "+literal+"\n"+nativeLine+"\n" {
						t.Fatalf("relative reference or escaped setting changed: %v", err)
					}
				})
			}
		})
	}
}

func TestBashConcurrentInstallsPreserveManifest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX commands")
	}
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{claudeKey: nativeClaude, codexKey: "model = 'native'\n"})
	before := tree(t, p.Root)
	probes := t.TempDir()
	stubs := map[string]string{
		"mv": `#!/bin/bash
for last; do :; done
if [[ "$RELAY_AGENT:$last" == claude:*/backup-manifest.tsv ]] &&
   /bin/mkdir "$PROBES/paused" 2>/dev/null; then
  while [ ! -f "$PROBES/resume" ]; do sleep 0.05; done
fi
/bin/mv "$@" || exit $?
if [[ "$RELAY_AGENT:$last" == codex:*/backup-manifest.tsv ]]; then
  touch "$PROBES/codex-published"
fi
`,
		"mkdir": `#!/bin/bash
for last; do :; done
if [[ "$RELAY_AGENT:$last" == codex:*/install.lock ]] && [ -d "$last" ]; then
  touch "$PROBES/codex-contending"
fi
exec /bin/mkdir "$@"
`,
	}
	for name, stub := range stubs {
		if err := os.WriteFile(filepath.Join(probes, name), []byte(stub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := func(agent string) <-chan error {
		cmd := exec.CommandContext(ctx, "bash", filepath.Join(scriptDir, "install.sh"))
		cmd.Env = append(installEnv(agent, "bash"),
			"PATH="+probes+":/usr/bin:/bin", "PROBES="+probes,
			"HOME="+p.Root, "RELAY_HOME="+p.Root, "PYTHONDONTWRITEBYTECODE=1")
		isolateScript(t, cmd)
		done := make(chan error, 1)
		go func() { done <- cmd.Run() }()
		return done
	}
	resume := func() {
		t.Helper()
		if err := os.WriteFile(filepath.Join(probes, "resume"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(resume)
	waitFor := func(names ...string) string {
		t.Helper()
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			for _, name := range names {
				if _, err := os.Stat(filepath.Join(probes, name)); err == nil {
					return name
				}
			}
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for probes %v", names)
			case <-tick.C:
			}
		}
	}
	claude := start("claude")
	waitFor("paused")
	codex := start("codex")
	if got := waitFor("codex-published", "codex-contending"); got == "codex-published" {
		t.Fatal("Codex published a manifest while Claude's write was paused")
	}
	resume()
	for _, done := range []<-chan error{claude, codex} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	m, err := p.loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{claudeKey, codexKey, ".bashrc"} {
		entry := m.Files[key]
		sum, err := fileHash(m.abs(key))
		if err != nil || entry == nil || entry.Written != sum {
			t.Fatalf("missing or stale manifest fingerprint for %s", key)
		}
	}
	if _, err := os.Lstat(filepath.Join(p.Dir(), "install.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("installer left the lock behind: %v", err)
	}
	if err := configEngine("bash").restore(t, p, false); err != nil {
		t.Fatal(err)
	}
	diffTrees(t, "restore after concurrent Bash installs", before, tree(t, p.Root))
}

func TestBashInstallerReclaimsDeadLockOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX process IDs")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash missing")
	}
	child := exec.Command("bash", "-c", "exit 0")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	p := Paths{Root: t.TempDir()}
	lock := filepath.Join(p.Dir(), "install.lock")
	if err := os.MkdirAll(filepath.Join(lock, "owner."+strconv.Itoa(child.Process.Pid)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := configEngine("bash").write(t, p, "claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("installer left a stale lock behind: %v", err)
	}
}
