package core

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercise the shipped PowerShell on a synthetic home. Even on Windows,
// replace every persistent environment access before running the fixture.
func runCodexScriptFixture(t *testing.T, root, name, fixture string) {
	t.Helper()
	exe, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh missing")
	}
	body, err := os.ReadFile(filepath.Join("..", "..", "install", "ps1", name+".ps1"))
	if err != nil {
		t.Fatal(err)
	}
	src, _, ok := strings.Cut(string(body), "\n$relayExit = 1")
	if !ok {
		t.Fatal("entry point not found")
	}
	src = strings.NewReplacer("[Environment]::SetEnvironmentVariable", "[FixtureEnv]::SetEnvironmentVariable",
		"[Environment]::GetEnvironmentVariable", "[FixtureEnv]::GetEnvironmentVariable",
		"function Ensure-PersistentToolPath", "function Invoke-PathFixture",
		"function Remove-PersistentToolPath", "function Invoke-PathFixture",
		"[JieshangaiEnvBroadcast]::SendMessageTimeout", "return # fixture skips broadcast ",
		"[Microsoft.Win32.Registry]::CurrentUser", "[FixtureRegistry]::CurrentUser").Replace(src)
	script := filepath.Join(t.TempDir(), "fixture.ps1")
	const mock = `
class FixtureEnv {
 static [object] $Value = 'old-key'
 static [string] $Failure
 static [int] $Writes
 static [string] GetEnvironmentVariable($name) {return [Environment]::GetEnvironmentVariable($name)}
 static [object] GetEnvironmentVariable($name, $scope) {
  if ($name -cne 'JIESHANGAI_CODEX_KEY' -or $scope -ne 'User') {throw 'unexpected read'}
  return [FixtureEnv]::Value
 }
 static [void] SetEnvironmentVariable($name, $value, $scope) {
  if ($name -cne 'JIESHANGAI_CODEX_KEY' -or $scope -ne 'User') {throw 'unexpected write'}
  [FixtureEnv]::Writes++
  if ([FixtureEnv]::Failure -eq 'denied') {throw 'access denied'}
  [FixtureEnv]::Value=$value
  if ([FixtureEnv]::Failure -eq 'after' -and [FixtureEnv]::Writes -eq 1) {throw 'failed after write'}
 }
}
function Test-TrialHome { return $false }
function Ensure-PersistentToolPath { throw 'import must not edit PATH' }
function Remove-PersistentToolPath {}
function Test-Tool {return $false}
function Get-RelayInstallCatalog($origin,$secret,$agent,$root) {
 return @{CodexPath=(Join-Path $root '.jieshangai/codex-catalog.json');CodexJson='{"models":[{"slug":"new-model"}]}';CodexModel='new-model'}
}
$env:JIESHANGAI_CODEX_KEY='old-key'
`
	if err := os.WriteFile(script, []byte(src+"\n"+mock+"\n"+fixture), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-NoProfile", "-NonInteractive", "-File", script)
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin", "RELAY_HOME=" + root, "RELAY_SKIP_CLI=1", "RELAY_AGENT=codex", "RELAY_TOKEN=" + testSecret, "RELAY_SITE_ORIGIN=" + testOrigin, "RELAY_CONFIRM=1", "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off"}
	if system := os.Getenv("SystemRoot"); system != "" {
		cmd.Env = append(cmd.Env, "SystemRoot="+system)
	}
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), testSecret) || strings.Contains(string(out), "old-key") {
		t.Fatal("credential printed")
	}
	if err != nil {
		t.Fatalf("PowerShell %s: %v\n%s", name, err, out)
	}
}

func TestCodexScriptPathRequiresWriteAccessOnlyForChanges(t *testing.T) {
	for _, action := range []string{"install", "uninstall"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			seed(t, root, map[string]string{".jieshangai/tools/bin/codex.cmd": "fixture"})
			runCodexScriptFixture(t, root, action, `
class FixtureRegistry {
 static [object] $CurrentUser
 [object] $Value
 [string] $Concurrent
 [int] $Reads
 [int] $WriteOpens
 [int] $Writes
 [object] OpenSubKey($name, $write) {
  if ($name -cne 'Environment') {throw 'wrong key'}
  if ($write) {
   $this.WriteOpens++
   if ($this.Concurrent) { $this.Value = $this.Concurrent }
  }
  return $this
 }
 [object] GetValue($name,$fallback,$options) {
  if ($name -cne 'Path' -or [int]$options -ne 1) {throw 'variable expansion'}
  $this.Reads++
  return $this.Value
 }
 [object] GetValueKind($name) {return [Microsoft.Win32.RegistryValueKind]::String}
 [void] SetValue($name,$next,$kind) {
  if ($name -cne 'Path' -or $kind -ne [Microsoft.Win32.RegistryValueKind]::String) {throw 'wrong type'}
  $this.Writes++
  $this.Value=$next
 }
 [void] Close() {}
}
$key = [FixtureRegistry]::new()
[FixtureRegistry]::CurrentUser = $key
$dir = Join-Path (Join-Path $env:RELAY_HOME '.jieshangai') 'tools\bin'
$raw = '%SystemRoot%\System32;;%LOCALAPPDATA%\Microsoft\WindowsApps;'
$adding = '`+action+`' -eq 'install'
$key.Value = if ($adding) { $raw+';'+$dir } else { $raw }
Invoke-PathFixture 'codex'
if ($key.Writes -or $key.WriteOpens -or $key.Reads -ne 1) {throw 'requested write access without a change'}
$key.Value = if ($adding) { $raw } else { $raw+';'+$dir }
$key.Concurrent = 'D:\new;'+$key.Value
$want = if ($adding) { 'D:\new;'+$raw+';'+$dir } else { 'D:\new;'+$raw }
Invoke-PathFixture 'codex'
if ($key.Writes -ne 1 -or $key.Value -cne $want) {throw 'lost newer PATH, type or other entries'}
`)
		})
	}
}

func TestCodexPS1DeniedUserEnvironmentKeepsOldConfiguration(t *testing.T) {
	for _, failure := range []string{"denied", "after", "fresh"} {
		t.Run(failure, func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{codexKey: "model = \"native\"\r\n# custom\r\n", ".codex/auth.json": "untouched", ".codex/sessions/old.jsonl": "untouched", claudeKey: "{}"})
			if failure != "fresh" {
				if err := p.WriteCodex(CodexOpts{Origin: testOrigin, Secret: "old-key", Model: "old-model", CatalogModels: []CatalogModel{{ID: "old-model"}}}); err != nil {
					t.Fatal(err)
				}
			}
			before := tree(t, p.Root)
			if failure == "fresh" {
				failure = "denied"
			}
			runCodexScriptFixture(t, p.Root, "install", `
[FixtureEnv]::Failure='`+failure+`'
if ((Invoke-RelayInstall) -ne 1) {throw 'failure missing'}
if ([FixtureEnv]::Value -cne 'old-key' -or $env:JIESHANGAI_CODEX_KEY -cne 'old-key') {throw 'wrong active account'}
`)
			code, err := os.ReadFile(p.ErrorLog())
			if err != nil || strings.TrimSpace(string(code)) != "user-env-failed" {
				t.Fatal("wrong failure type", err)
			}
			after := tree(t, p.Root)
			delete(after, ".jieshangai/install-error.log")
			diffTrees(t, "failed connection", before, after)
		})
	}
}

func TestCodexPS1RestoreDoesNotClearAnotherCredential(t *testing.T) {
	for _, state := range []string{"same", "changed", "missing", "claude-only"} {
		t.Run(state, func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			if state != "claude-only" {
				seed(t, p.Root, map[string]string{".jieshangai/codex.env": "export JIESHANGAI_CODEX_KEY='old-key'\n"})
			}
			runCodexScriptFixture(t, p.Root, "uninstall", `
$state='`+state+`'
if ($state -eq 'changed') {[FixtureEnv]::Value='newer';$env:JIESHANGAI_CODEX_KEY='newer'}
if ($state -eq 'missing') {[FixtureEnv]::Value=$null}
$before=[FixtureEnv]::Value
if ((Invoke-RelayUninstall) -ne 0) {throw 'restore failed'}
if ($state -eq 'same') {
 if ([FixtureEnv]::Value -or $env:JIESHANGAI_CODEX_KEY) {throw 'managed value remains'}
} elseif ([FixtureEnv]::Writes -or [FixtureEnv]::Value -cne $before) {throw 'unrelated credential changed'}
if ($state -eq 'changed' -and $env:JIESHANGAI_CODEX_KEY -cne 'newer') {throw 'process credential changed'}
`)
			if _, err := os.Stat(p.CodexEnv()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("managed file cleanup: %v", err)
			}
		})
	}
}

func TestCodexModelSyncKeepsWarningForNativeEdits(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{codexKey: "model='native'\n"})
	opts := CodexOpts{Origin: testOrigin, Secret: testSecret, Model: "old", SkipShellEnv: true}
	if err := p.WriteCodex(opts); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p.CodexConfig())
	if err != nil {
		t.Fatal(err)
	}
	const native = "\n[projects.'C:\\Work']\ntrust_level='trusted'\n[mcp_servers.local]\ncommand='echo'\n"
	if err := os.WriteFile(p.CodexConfig(), append(raw, native...), 0600); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"new", "newer"} {
		opts.Model = model
		if err := p.WriteCodex(opts); err != nil {
			t.Fatal(err)
		}
	}
	before := tree(t, p.Root)
	if _, err := p.RestoreAgent("codex", RestoreOpts{}); !errors.Is(err, ErrNeedsConfirm) {
		t.Fatalf("silently lost warning on project/MCP edits: %v", err)
	}
	diffTrees(t, "unconfirmed restore", before, tree(t, p.Root))
	r, err := p.RestoreAgent("codex", RestoreOpts{Confirm: true})
	if err != nil || len(r.RecoveryCopies) != 1 {
		t.Fatalf("missing recovery copy %v", err)
	}
	saved, err := os.ReadFile(r.RecoveryCopies[0])
	if err != nil || !strings.Contains(string(saved), strings.TrimSpace(native)) {
		t.Fatal("lost user edits", err)
	}
}

func TestScopedCodexRestoreDoesNotDependOnClaudeDirectory(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	if err := p.WriteCodex(CodexOpts{Origin: testOrigin, Secret: testSecret, Shell: "bash"}); err != nil {
		t.Fatal(err)
	}
	if err := p.WriteClaude(ClaudeOpts{Origin: testOrigin, Secret: testSecret}); err != nil {
		t.Fatal(err)
	}
	// A third-party manager replaced Claude's settings with an unreadable node.
	if err := os.Rename(p.ClaudeSettings(), p.ClaudeSettings()+".external"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.ClaudeSettings(), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RestoreAgent("codex", RestoreOpts{Confirm: true}); err != nil {
		t.Fatal("unrelated Claude path blocked Codex", err)
	}
	if _, err := os.Stat(p.CodexEnv()); !os.IsNotExist(err) {
		t.Fatal("Codex key file remains")
	}
	if st, err := os.Stat(p.ClaudeSettings()); err != nil || !st.IsDir() {
		t.Fatal("changed unrelated path")
	}
	if _, err := p.Restore(RestoreOpts{Confirm: true}); err == nil {
		t.Fatal("full restore should still reject invalid Claude directory")
	}
}

func TestLockedCodexConfigKeepsWorkingModelCatalog(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	opts := CodexOpts{Origin: testOrigin, Secret: testSecret, Model: "old", CatalogModels: []CatalogModel{{ID: "old"}}, SkipShellEnv: true}
	if err := p.WriteCodex(opts); err != nil {
		t.Fatal(err)
	}
	// A Windows reader without FILE_SHARE_DELETE holds the file. On Unix,
	// disallow staging in this synthetic .codex directory only.
	if runtime.GOOS == "windows" {
		f, err := os.Open(p.CodexConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
	} else {
		dir := filepath.Dir(p.CodexConfig())
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0700)
		if f, err := os.CreateTemp(dir, "probe"); err == nil {
			f.Close()
			os.Remove(f.Name())
			t.Skip("caller bypasses permission checks")
		}
	}
	before := tree(t, p.Root)
	opts.Model = "new"
	opts.CatalogModels = []CatalogModel{{ID: "new"}}
	if err := p.WriteCodex(opts); err == nil {
		t.Fatal("unexpected success writing locked config")
	}
	diffTrees(t, "failed model switch", before, tree(t, p.Root))
}

func TestCodexRepeatedInstallKeepsUserEditsVisible(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{codexKey: "model = 'original'\n"})
			if err := engine.write(t, p, "codex"); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(p.CodexConfig())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p.CodexConfig(), append(data, []byte("\n[projects.example]\ntrust_level='trusted'\n")...), 0600); err != nil {
				t.Fatal(err)
			}
			if err := engine.write(t, p, "codex"); err != nil {
				t.Fatal(err)
			}
			edited, err := p.EditedForAgent("codex")
			if err != nil || len(edited) != 1 || edited[0] != p.CodexConfig() {
				t.Fatalf("warning lost: %v %v", edited, err)
			}
		})
	}
}

func TestCodexRollbackDoesNotOverwriteLaterEdits(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{codexKey: "old", ".jieshangai/codex-catalog.json": "old catalog"})
	w := configWrites{root: p.Root}
	if err := w.config(p.CodexConfig(), "stale", "new", 0600); !errors.Is(err, ErrConfigChanged) {
		t.Fatal("stale write accepted", err)
	}
	if err := w.write(p.CodexCatalog(), []byte("new catalog"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := w.config(p.CodexConfig(), "old", "new", 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.CodexConfig(), []byte("newer user edit"), 0600); err != nil {
		t.Fatal(err)
	}
	err := os.ErrPermission
	w.rollback(&err)
	if !errors.Is(err, ErrConfigChanged) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("lost write failure: %v", err)
	}
	if got, _ := readText(p.CodexConfig()); got != "newer user edit" {
		t.Fatal("overwrote external edit")
	}
	if got, _ := readText(p.CodexCatalog()); got != "old catalog" {
		t.Fatal("failed to roll back unrelated catalog")
	}
}

func TestCodexPS1FileErrorBeforeUserKeyDoesNotSwitchAccount(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{codexKey: "model='native'\r\n", ".jieshangai/codex.env": "previous key file"})
	before := tree(t, p.Root)
	runCodexScriptFixture(t, p.Root, "install", `
function Write-CodexEnvFile { throw 'file locked' }
if ((Invoke-RelayInstall) -ne 1 -or [FixtureEnv]::Writes -ne 0) {throw 'switched workspace on file error'}
`)
	after := tree(t, p.Root)
	delete(after, ".jieshangai/install-error.log")
	diffTrees(t, "failed env write", before, after)
}

func TestCodexPS1AlreadyConfiguredDoesNotRewriteRegistryOrPath(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	runCodexScriptFixture(t, p.Root, "install", `
function Test-Tool {return $true}
[FixtureEnv]::Value=$env:RELAY_TOKEN
[FixtureEnv]::Failure='denied'
if ((Invoke-RelayInstall) -ne 0 -or [FixtureEnv]::Writes -ne 0) {throw 'rewrote registry for a matching key'}
if ($env:JIESHANGAI_CODEX_KEY -cne $env:RELAY_TOKEN) {throw 'process still on old account'}
`)
	if model, err := p.CodexLaunchModel(testOrigin); err != nil || model != "new-model" {
		t.Fatal(model, err)
	}
	for name := range tree(t, p.Root) {
		if strings.HasSuffix(name, ".previous") {
			t.Fatal("left transient backup", name)
		}
	}
}

func TestTruncatedCodexShellMarkerDoesNotEatUserSettings(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			const original = "export BEFORE=1\n" + RCStart + "\nexport KEEP=1\n# end of user file\n"
			seed(t, p.Root, map[string]string{".bashrc": original})
			if err := engine.write(t, p, "codex"); err != nil {
				t.Fatal(err)
			}
			if text, _ := readText(p.Bashrc()); !strings.Contains(text, original) {
				t.Fatalf("install lost unrelated shell settings: %q", text)
			}
			if err := os.Remove(p.Bashrc() + BackupSuffix); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := engine.restore(t, p, true); err != nil {
				t.Fatal(err)
			}
			if text, _ := readText(p.Bashrc()); text != original {
				t.Fatalf("restore lost unrelated shell settings: %q", text)
			}
		})
	}
}
