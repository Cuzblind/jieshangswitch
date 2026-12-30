package clientruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jieshangai/client/core"
)

func TestChildProcessesDoNotInheritStaleLaunchCredentials(t *testing.T) {
	for _, key := range []string{"jieshangai_codex_key", "JIESHANGAI_CLI_ENTRY", "JIESHANGAI_CLI_FILE", "JIESHANGAI_WORKDIR", "psmodulepath"} {
		t.Setenv(key, "previous-launch")
	}
	t.Setenv("KEEP_USER_SETTING", "ok")
	for _, extra := range [][]string{nil, {"JIESHANGAI_CODEX_KEY=current-login"}} {
		count := 0
		kept := false
		for _, kv := range cmdEnv(extra...) {
			if strings.HasSuffix(kv, "=previous-launch") {
				t.Fatal("inherited a stale launch override")
			}
			if kv == "JIESHANGAI_CODEX_KEY=current-login" {
				count++
			}
			if kv == "KEEP_USER_SETTING=ok" {
				kept = true
			}
		}
		if count != len(extra) || !kept {
			t.Fatal("lost an explicit credential or user setting")
		}
	}
}

func TestExternalCLIAndOfflineBuildDoNotChangeUserPath(t *testing.T) {
	for _, isolated := range []bool{false, true} {
		root := t.TempDir()
		t.Setenv("RELAY_HOME", root)
		m := newToolManager()
		m.isolate = isolated
		m.probeCLI = func(agent string) (toolEntry, cliProbe) {
			program := filepath.Join(root, "external", agent)
			if isolated {
				program = filepath.Join(m.root, "codex", "cli")
			}
			return toolEntry{Program: program, Version: "1.2.3"}, cliFound
		}
		var progress []string
		if err := m.installCLI(context.Background(), "codex", false, func(s string) { progress = append(progress, s) }); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{".zprofile", ".bash_profile"} {
			if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
				t.Error("unexpected profile write", name, err)
			}
		}
		if strings.Contains(strings.Join(progress, " "), "PATH") {
			t.Error("unexpected PATH setup", progress)
		}
	}
}

func TestCodexEnvironmentFailureDoesNotSuggestReinstall(t *testing.T) {
	for _, reason := range []error{errCodexEnvWrite, errCodexRollback} {
		a := newApp(Env{})
		a.desktop = true
		a.fail("codex", errors.Join(reason, errors.New("secret details")), "config-write-failed", "")
		v := a.getView()
		if v.Screen != "error" || v.Line != reason.Error() || strings.Contains(v.Line, "secret") || v.Action == "install-cli" {
			t.Fatal("wrong guidance", v)
		}
	}
}

func TestWindowsPathOnlyChangesLaunchers(t *testing.T) {
	const old = `C:\Users\我\.jieshangai\tools`
	const dir = old + `\bin`
	for _, raw := range []string{"", `C:\Users\me\AppData\Local\Microsoft\WindowsApps;;%ProgramFiles%\Other; ;D:\custom;`, `C:\extra\tools\bin;C:\Users\a\.jieshangai\tools`} {
		if got := editWindowsPath(raw, dir, old, false); got != raw {
			t.Fatalf("unrelated PATH was changed: %q", got)
		}
		added := editWindowsPath(raw, dir, old, true)
		if !strings.HasSuffix(added, dir) || editWindowsPath(added, dir, old, true) != added || editWindowsPath(added, dir, old, false) != raw {
			t.Fatalf("not reversible: %q", added)
		}
	}
	orig := ` A ;` + strings.ToUpper(old) + `\;B;;` + dir + `\;D`
	if got := editWindowsPath(orig, dir, old, true); got != ` A ;B;;`+dir+`\;D` {
		t.Fatalf("legacy migration: %q", got)
	}
	if got := editWindowsPath(orig, dir, old, false); got != " A ;B;;D" {
		t.Fatalf("restore: %q", got)
	}
}

func TestWindowsLauncherUsesRelativePathsAndLocalEnvironment(t *testing.T) {
	t.Setenv("RELAY_HOME", filepath.Join(t.TempDir(), "中文 name %USER% & tools"))
	m := newToolManager()
	m.goos = "windows"
	node := filepath.Join(m.root, "node", "v24", "node.exe")
	for _, name := range []string{"codex", "claude"} {
		entry := toolEntry{Program: node, Args: []string{filepath.Join(m.root, name, "cli.js")}}
		if err := m.writeLauncher(name, entry, node); err != nil {
			t.Fatal(err)
		}
		path := m.managedCLIPath(name) + ".cmd"
		body, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(body), m.root) ||
			!strings.Contains(string(body), "setlocal DisableDelayedExpansion\r\n") ||
			!strings.Contains(string(body), `set "PATH=%~dp0..\node\v24;%PATH%"`) ||
			!strings.Contains(string(body), `"%~dp0..\node\v24\node.exe" "%~dp0..\`+name+`\cli.js" %*`) {
			t.Fatal("the launcher embeds the profile path or leaks PATH", name, err)
		}
		for _, arg := range []string{filepath.Join(m.root, "..", "other.js"), filepath.Join(m.root, "node", "%TEMP%", "test.js")} {
			entry.Args[0] = arg
			if err := m.writeLauncher(name, entry, node); err == nil {
				t.Fatal("accepted a redirected entry")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != string(body) {
				t.Fatal("previous launcher lost", err)
			}
		}
	}
}

// The model writer, the MCP editor and the CLI launcher all write different
// artifacts. None may change profile permissions, auth or sessions.
func checkCodexFiles(t *testing.T, permissions func(*testing.T, string) string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	p := paths()
	if p.CodexConfig() != filepath.Join(home, ".codex", "config.toml") || p.Dir() != filepath.Join(home, ".jieshangai") {
		t.Fatal("unsafe fixture root")
	}
	before := map[string]string{}
	for _, dir := range []string{"", ".codex", ".codex/sessions", "AppData", "AppData/Local", "AppData/Local/Microsoft", "AppData/Local/Microsoft/WindowsApps", ".jieshangai", ".jieshangai/tools", ".jieshangai/tools/codex", ".jieshangai/tools/bin", ".jieshangai/launch"} {
		path := filepath.Join(home, dir)
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		before[path] = permissions(t, path)
	}
	untouched := map[string]string{
		".codex/auth.json": "fixture-auth", ".codex/sessions/fixture.jsonl": "fixture-content", ".claude.json": "{}",
	}
	for name, body := range untouched {
		path := filepath.Join(home, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		before[path] = permissions(t, path)
	}
	const orig = "model = 'native'\r\n[projects.'C:\\Work']\r\ntrust_level = 'trusted'\r\n"
	if err := writePrivateFile(p.CodexConfig(), []byte(orig)); err != nil {
		t.Fatal(err)
	}
	before[p.CodexConfig()] = permissions(t, p.CodexConfig())
	check := func(op string) {
		t.Helper()
		for name, want := range before {
			if got := permissions(t, name); got != want {
				t.Fatalf("%s changed permissions on %s", op, filepath.Base(name))
			}
		}
		for name, body := range untouched {
			if data, err := os.ReadFile(filepath.Join(home, name)); err != nil || string(data) != body {
				t.Fatalf("%s changed %s: %v", op, name, err)
			}
		}
	}
	opts := core.CodexOpts{Origin: "https://example.invalid", Secret: "fixture-key", Model: "test-one", SkipShellEnv: true, CatalogModels: []core.CatalogModel{{ID: "test-one"}, {ID: "test-two"}}}
	if err := p.WriteCodex(opts); err != nil {
		t.Fatal(err)
	}
	check("import")
	list, err := SaveMCP("codex", MCPServer{Type: "stdio", Name: "managed", Command: "echo"})
	if err != nil || len(list) != 1 {
		t.Fatal("save MCP", err)
	}
	if _, err = SetMCPEnabled("codex", list[0].ID, true); err != nil {
		t.Fatal(err)
	}
	check("MCP")
	opts.Model = "test-two"
	if err := p.WriteCodex(opts); err != nil {
		t.Fatal(err)
	}
	if err := saveModelPrefs(modelPrefs{CodexModel: opts.Model}); err != nil {
		t.Fatal(err)
	}
	check("model switch")
	if data, err := os.ReadFile(p.CodexConfig()); err != nil || !strings.Contains(string(data), "trust_level") || !strings.Contains(string(data), mcpBlockStart) {
		t.Fatal("lost project or MCP settings", err)
	}
	manager := newToolManager()
	if err := manager.activateCLI("codex", toolEntry{Program: filepath.Join(manager.root, "codex", "test"), Version: "1.2.3"}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(filepath.Join(p.Dir(), "launch", "codex-terminal.cmd"), []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	check("CLI preparation")
	if _, err := p.RestoreAgent("codex", core.RestoreOpts{Origin: opts.Origin, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	check("restore")
	if raw, err := os.ReadFile(p.CodexConfig()); err != nil || string(raw) != orig {
		t.Fatal("original config not restored", err)
	}
}
