package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const nativeClaude = "{\"env\":{\"ANTHROPIC_BASE_URL\":\"https://api.anthropic.com\",\"ANTHROPIC_AUTH_TOKEN\":\"native-token-fixture\",\"ANTHROPIC_API_KEY\":\"native-api-fixture\"}}\n"

type configEngine string

var configEngines = []configEngine{"go", "bash", "powershell"}

func (e configEngine) write(t *testing.T, p Paths, agent string, extra ...string) error {
	t.Helper()
	switch e {
	case "go":
		if agent == "claude" {
			return p.WriteClaude(ClaudeOpts{Origin: testOrigin, Secret: testSecret})
		}
		return p.WriteCodex(CodexOpts{Origin: testOrigin, Secret: testSecret, Model: "relay-model"})
	case "bash":
		_, err := runScriptErr(t, "install.sh", p.Root,
			append(append(installEnv(agent, "bash"), "RELAY_CODEX_MODEL=relay-model"), extra...)...)
		return err
	case "powershell":
		out, err := runPS1(t, "install.ps1", p.Root, append(
			[]string{"RELAY_AGENT=" + agent, "RELAY_TOKEN=" + testSecret, "RELAY_SKIP_CLI=1",
				"RELAY_SITE_ORIGIN=" + testOrigin, "RELAY_CODEX_MODEL=relay-model"}, extra...)...)
		if err != nil {
			t.Log(out)
		}
		return err
	default:
		t.Fatalf("unknown engine %s", e)
		return nil
	}
}

func (e configEngine) restore(t *testing.T, p Paths, confirm bool, extra ...string) error {
	t.Helper()
	env := append([]string{"RELAY_SITE_ORIGIN=" + testOrigin}, extra...)
	if confirm {
		env = append(env, "RELAY_CONFIRM=1")
	}
	switch e {
	case "go":
		_, err := p.Restore(RestoreOpts{Confirm: confirm, Origin: testOrigin})
		return err
	case "bash":
		_, err := runScriptErr(t, "uninstall.sh", p.Root, env...)
		return err
	case "powershell":
		out, err := runPS1(t, "uninstall.ps1", p.Root, env...)
		if err != nil {
			t.Log(out)
		}
		return err
	default:
		t.Fatalf("unknown engine %s", e)
		return nil
	}
}

func TestRepeatRestorePreservesNativeClaude(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{claudeKey: nativeClaude})
			before := tree(t, p.Root)
			if err := engine.restore(t, p, false); err != nil {
				t.Fatal(err)
			}
			diffTrees(t, "native-only restore", before, tree(t, p.Root))
			if err := engine.write(t, p, "claude"); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := engine.restore(t, p, false); err != nil {
					t.Fatal(err)
				}
				diffTrees(t, "repeat restore", before, tree(t, p.Root))
			}
		})
	}
}

func TestLegacyRestoreRecognizesRelayOrigin(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{
				claudeKey: `{"env":{"ANTHROPIC_BASE_URL":"https://relay.example.com/v1/","ANTHROPIC_AUTH_TOKEN":"relay-fixture","KEEP":"yes"}}`,
			})
			if err := engine.restore(t, p, false); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(p.ClaudeSettings())
			if err != nil || strings.Contains(string(raw), "ANTHROPIC_") || !strings.Contains(string(raw), "KEEP") {
				t.Fatal("legacy Relay config was not cleaned")
			}
		})
	}
}

func TestRestoreRejectsUnsafeManifestBeforeMutation(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			outside := t.TempDir()
			seed(t, outside, map[string]string{".bashrc": "outside", ".bashrc" + BackupSuffix: "untouched"})
			outsideBefore := tree(t, outside)
			p := Paths{Root: t.TempDir()}
			for name, invalid := range map[string]string{
				"absolute": filepath.Join(outside, ".bashrc"), "traversal": ".codex/../.bashrc",
				"windows-traversal": `.codex\..\.bashrc`, "unmanaged": "notes.txt",
			} {
				t.Run(name, func(t *testing.T) {
					seed(t, p.Root, map[string]string{
						claudeKey: nativeClaude, ".bashrc": RCStart + "\nmanaged\n" + RCEnd + "\n",
						".jieshangai/" + manifestName: manifestHeader + "\n.bashrc\t0\t-\t-\n" + invalid + "\t0\t-\t-\n",
					})
					before := tree(t, p.Root)
					if err := engine.restore(t, p, true); err == nil {
						t.Fatal("restore accepted an unsafe manifest path")
					}
					if err := engine.write(t, p, "claude"); err == nil {
						t.Fatal("installer accepted an unsafe manifest path")
					}
					diffTrees(t, "inside home", before, tree(t, p.Root))
					diffTrees(t, "outside home", outsideBefore, tree(t, outside))
				})
			}
		})
	}
}

func TestResolveManagedPathLegacyAndSymlink(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{claudeKey, `.claude\settings.json`, filepath.Join(root, ".claude", "settings.json")} {
		if path, err := resolveManagedPath(root, key); err != nil || path != filepath.Join(root, ".claude", "settings.json") {
			t.Fatalf("resolve %q: %s, %v", key, path, err)
		}
	}
	outside := t.TempDir()
	seed(t, outside, map[string]string{"settings.json": nativeClaude})
	if err := os.Symlink(outside, filepath.Join(root, ".claude")); err != nil {
		t.Skipf("creating symlinks is unavailable: %v", err)
	}
	if _, err := resolveManagedPath(root, claudeKey); !errors.Is(err, ErrConfigUnreadable) {
		t.Fatalf("resolved through a symlink: %v", err)
	}
	initial := tree(t, outside)
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			if err := engine.restore(t, Paths{Root: root}, true); err == nil {
				t.Fatal("restore accepted linked settings directory")
			}
			diffTrees(t, "symlink target", initial, tree(t, outside))
		})
	}
}

func TestOnlyOwnedTerminalCredentialRemovedOnRestore(t *testing.T) {
	const legacy = "@echo off\r\nset \"PATH=%~dp0..\\tools\\bin;%PATH%\"\r\nset \"JIESHANGAI_CODEX_KEY=" + testSecret + "\"\r\ncall \"%~dp0..\\tools\\bin\\codex.cmd\"\r\n"
	for _, engine := range []configEngine{"go", "powershell"} {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			const relative = ".jieshangai/launch/codex-terminal.cmd"
			path := filepath.Join(p.Root, relative)
			seed(t, p.Root, map[string]string{relative: legacy + "rem user change\r\n"})
			if err := engine.restore(t, p, true); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != legacy+"rem user change\r\n" {
				t.Fatal("removed a modified file")
			}
			seed(t, p.Root, map[string]string{relative: legacy})
			if _, err := p.RestoreAgent("claude", RestoreOpts{Confirm: true}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("Claude restore touched Codex", err)
			}
			if err := engine.restore(t, p, true); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("credential script still exists", err)
			}
		})
	}
}

func TestClaudeResyncKeepsUserEditsRecoverable(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{claudeKey: nativeClaude})
			for i := range 4 {
				if i == 2 {
					raw, err := os.ReadFile(p.ClaudeSettings())
					if err != nil {
						t.Fatal(err)
					}
					edited := bytes.Replace(raw, []byte("{"), []byte("{\"userTheme\":\"green\","), 1)
					if err := os.WriteFile(p.ClaudeSettings(), edited, 0600); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				if engine == "go" {
					err = p.WriteClaude(ClaudeOpts{Origin: testOrigin, Secret: testSecret, Model: []string{"one", "two", "three", "four"}[i]})
				} else {
					err = engine.write(t, p, "claude")
				}
				if err != nil {
					t.Fatal(err)
				}
				paths, err := p.EditedForAgent("claude")
				if err != nil || (len(paths) == 1) != (i >= 2) {
					t.Fatalf("after sync %d: edited %v, error %v", i, paths, err)
				}
			}
			raw, err := os.ReadFile(p.ClaudeSettings())
			if err != nil || !bytes.Contains(raw, []byte("green")) {
				t.Fatal("synchronization lost edits", err)
			}
			before := tree(t, p.Root)
			if err := engine.restore(t, p, false); err == nil {
				t.Fatal("missing edit confirmation")
			}
			diffTrees(t, "declined", before, tree(t, p.Root))
			if err := engine.restore(t, p, true); err != nil {
				t.Fatal(err)
			}
			assertRecoveryCopy(t, p, claudeKey, raw)
			if orig, err := os.ReadFile(p.ClaudeSettings()); err != nil || string(orig) != nativeClaude {
				t.Fatal("original not restored", err)
			}
		})
	}
}

func assertRecoveryCopy(t *testing.T, p Paths, key string, expected []byte) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(p.Dir(), filepath.Base(key)+".recovery.*"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected one recovery copy for %s, got %d, %v", key, len(matches), err)
	}
	saved, err := os.ReadFile(matches[0])
	if err != nil || !bytes.Equal(saved, expected) {
		t.Fatalf("incorrect recovery bytes for %s: %v", key, err)
	}
	assertPOSIXMode(t, matches[0], 0600)
	return ".jieshangai/" + filepath.Base(matches[0])
}

func TestRestoreRecoversCorruptLiveConfig(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{claudeKey: nativeClaude, codexKey: "model = 'native'\n"})
			initial := tree(t, p.Root)
			for _, agent := range []string{"claude", "codex"} {
				if err := engine.write(t, p, agent); err != nil {
					t.Fatal(err)
				}
			}
			corrupt := map[string]string{claudeKey: "{garbled\x00\r\n", codexKey: "[garbled\r\n"}
			seed(t, p.Root, corrupt)
			before := tree(t, p.Root)
			if err := engine.restore(t, p, false); err == nil {
				t.Fatal("corrupt user edits must still prompt")
			}
			diffTrees(t, "declined corrupt config restore", before, tree(t, p.Root))
			if err := engine.restore(t, p, true); err != nil {
				t.Fatal(err)
			}
			after := tree(t, p.Root)
			for key, original := range corrupt {
				pattern := filepath.Join(p.Dir(), filepath.Base(key)+".recovery.*")
				copies, err := filepath.Glob(pattern)
				if err != nil || len(copies) != 1 {
					t.Fatalf("recovery copies for %s: %v, %v", key, copies, err)
				}
				raw, err := os.ReadFile(copies[0])
				if err != nil || string(raw) != original {
					t.Fatalf("recovery copy lost current bytes for %s: %v", key, err)
				}
				assertPOSIXMode(t, copies[0], 0o600)
				delete(after, ".jieshangai/"+filepath.Base(copies[0]))
			}
			diffTrees(t, "confirmed corrupt config restore", initial, after)
		})
	}
}

func TestCodexPreservesScopedKeysCommentsAndCRLF(t *testing.T) {
	for _, engine := range configEngines {
		for _, quotedRoot := range []bool{false, true} {
			t.Run(string(engine)+map[bool]string{true: "/quoted-root", false: "/profile-only"}[quotedRoot], func(t *testing.T) {
				scoped := "  [profiles.work]\r\n" +
					"  model = 'profile-model' # profile comment\r\n" +
					"  model_provider = 'jieshangai'\r\n" +
					"  model_catalog_json = 'local.json' # jieshangai-catalog\r\n" +
					"\r\n[mcp_servers.local]\r\ncommand = 'test'\r\n" +
					"args = [\r\n  '[fake-table]',\r\n]\r\n"
				header := "# root comment\r\n"
				if quotedRoot {
					header += "  'model_provider' = 'native' # provider comment\r\n  \"model\" = 'native-model' # model comment\r\n"
				}
				p := Paths{Root: t.TempDir()}
				seed(t, p.Root, map[string]string{codexKey: header + scoped})
				if err := engine.write(t, p, "codex"); err != nil {
					t.Fatal(err)
				}
				config, err := readText(p.CodexConfig())
				if err != nil {
					t.Fatal(err)
				}
				doc, err := parseCodex(config)
				if err != nil || doc.root[modelKey] != "relay-model" || doc.root[providerKey] != ProviderID {
					t.Fatalf("missing managed root keys: %v\n%s", err, config)
				}
				if !strings.Contains(config, scoped) || !strings.Contains(config, "# root comment\r\n") ||
					strings.Contains(strings.ReplaceAll(config, "\r\n", ""), "\n") {
					t.Fatalf("scoped config or newlines changed:\n%q", config)
				}
				if quotedRoot && (!strings.Contains(config, "  'model_provider' = \"jieshangai\" # provider comment") ||
					!strings.Contains(config, "  \"model\" = \"relay-model\" # jieshangai-model | # model comment")) {
					t.Fatalf("root formatting lost:\n%s", config)
				}
				if err := os.Remove(p.CodexConfig() + BackupSuffix); err != nil {
					t.Fatal(err)
				}
				if err := engine.restore(t, p, true); err != nil {
					t.Fatal(err)
				}
				config, _ = readText(p.CodexConfig())
				if !strings.Contains(config, scoped) {
					t.Fatalf("cleanup lost scoped configuration:\n%q", config)
				}
			})
		}
	}
}

func TestCatalogSurvivesFailedWithdrawal(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	opts := CodexOpts{Origin: testOrigin, Secret: testSecret, CatalogModels: []CatalogModel{{ID: "relay-model"}}}
	if err := p.WriteCodex(opts); err != nil {
		t.Fatal(err)
	}
	cfg, _ := readText(p.CodexConfig())
	seed(t, p.Root, map[string]string{codexKey: cfg + "[malformed"})
	before := tree(t, p.Root)
	opts.ClearCatalog = true
	if err := p.WriteCodex(opts); !errors.Is(err, ErrConfigUnreadable) {
		t.Fatalf("invalid TOML accepted: %v", err)
	}
	diffTrees(t, "failed withdrawal", before, tree(t, p.Root))
}

func TestInspectConfigHealthIsReadOnlyAndRedacted(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	report := InspectConfigHealth(filepath.Join(p.Root, "absent"), testOrigin)
	if report.Manifest != ConfigMissing || len(tree(t, p.Root)) != 0 {
		t.Fatalf("empty home was modified: %+v", report)
	}
	seed(t, p.Root, map[string]string{claudeKey: nativeClaude, codexKey: "model = 'native'\n"})
	if err := p.WriteClaude(ClaudeOpts{Origin: testOrigin, Secret: testSecret}); err != nil {
		t.Fatal(err)
	}
	if err := p.WriteCodex(CodexOpts{Origin: testOrigin, Secret: testSecret}); err != nil {
		t.Fatal(err)
	}
	seed(t, p.Root, map[string]string{
		claudeKey:               `{"env":{"ANTHROPIC_BASE_URL":"https://relay.example.com","ANTHROPIC_AUTH_TOKEN":"secret-live","ANTHROPIC_API_KEY":"conflict-secret"}}`,
		codexKey:                "# malformed\n[",
		codexKey + BackupSuffix: "tampered = true\n",
	})
	if err := os.Remove(p.ClaudeSettings() + BackupSuffix); err != nil {
		t.Fatal(err)
	}
	before := tree(t, p.Root)
	report = InspectConfigHealth(p.Root, testOrigin)
	claude, codex := report.Files[1], report.Files[2]
	if report.Manifest != ConfigValid || !report.ClaudeAuthConflict ||
		claude.Owner != OwnerRelay || !claude.Edited || claude.Backup != BackupMissing ||
		codex.Config != ConfigMalformed || codex.Backup != BackupMismatched {
		t.Fatalf("unexpected report: %+v", report)
	}
	encoded, _ := json.Marshal(report)
	for _, secret := range []string{testSecret, "secret-live", "conflict-secret", testOrigin, p.Root} {
		if bytes.Contains(encoded, []byte(secret)) {
			t.Fatal("health report leaked config contents")
		}
	}
	diffTrees(t, "health inspection", before, tree(t, p.Root))
	seed(t, p.Root, map[string]string{".jieshangai/" + manifestName: "notes.txt\t1\t-\t-\n", claudeKey: "{malformed"})
	report = InspectConfigHealth(p.Root, testOrigin)
	if report.Manifest != ConfigMalformed || report.Files[1].Config != ConfigMalformed {
		t.Fatalf("malformed inputs missed: %+v", report)
	}
}

func TestAtomicWritePreservesModeAndCleansFailedTemporaryFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "settings")
	if err := atomicWrite(path, []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := writeConfig(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o640) {
		t.Fatalf("permissions changed: %v %v", st, err)
	}
	dir := filepath.Join(root, "directory")
	seed(t, root, map[string]string{"directory/child": "keep"})
	before := tree(t, root)
	if err := atomicWrite(dir, []byte("must not replace a directory"), 0o600); err == nil {
		t.Fatal("expected replacement failure")
	}
	diffTrees(t, "failed replacement", before, tree(t, root))
	if raw, _ := os.ReadFile(path); string(raw) != "new" {
		t.Fatalf("successful replacement was not published: %q", raw)
	}
}

func TestBashSyntax(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash missing")
	}
	for _, script := range []string{"install.sh", "uninstall.sh"} {
		if out, err := exec.Command(bash, "-n", filepath.Join(scriptDir, script)).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
	}
}

func TestBashFailedReplaceDoesNotRecordOldFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command stubs")
	}
	p := Paths{Root: t.TempDir()}
	if err := configEngine("bash").write(t, p, "codex"); err != nil {
		t.Fatal(err)
	}
	beforeManifest, err := os.ReadFile(p.manifestPath())
	if err != nil {
		t.Fatal(err)
	}
	const userEdit = "model = 'user-edit'\n"
	seed(t, p.Root, map[string]string{codexKey: userEdit})
	fakeBin := t.TempDir()
	stub := "#!/bin/bash\nfor last; do :; done\ncase \"$last\" in */.codex/config.toml) exit 17;; esac\nexec /bin/mv \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "mv"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := configEngine("bash").write(t, p, "codex", "PATH="+fakeBin+":/usr/bin:/bin"); err == nil {
		t.Fatal("Bash installer reported success after mv failed")
	}
	afterManifest, _ := os.ReadFile(p.manifestPath())
	live, _ := readText(p.CodexConfig())
	if !bytes.Equal(beforeManifest, afterManifest) || live != userEdit {
		t.Fatal("failed replacement altered the live config or manifest fingerprint")
	}
	if entries, err := os.ReadDir(filepath.Dir(p.CodexConfig())); err != nil || len(entries) != 1 {
		t.Fatalf("left a temp file after failure: %v, %v", entries, err)
	}
}

func TestConcurrentConfigWritesKeepBothBackups(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{claudeKey: nativeClaude, codexKey: "model = 'native'\n"})
	before := tree(t, p.Root)
	errs := make(chan error, 2)
	go func() { errs <- p.WriteClaude(ClaudeOpts{Origin: testOrigin, Secret: testSecret}) }()
	go func() { errs <- p.WriteCodex(CodexOpts{Origin: testOrigin, Secret: testSecret, SkipShellEnv: true}) }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	report, err := p.Restore(RestoreOpts{})
	if err != nil || len(report.Restored) != 2 {
		t.Fatalf("expected both backups to remain tracked: %+v, %v", report, err)
	}
	diffTrees(t, "restore after concurrent writes", before, tree(t, p.Root))
}
