package clientruntime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestClaudeMCPKeepsOtherFieldsAndUserServers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	original := `{"numStartups":7,"projects":{"/x":{"allowedTools":["a"]}},"mcpServers":{"mine":{"type":"stdio","command":"my-tool","args":[]}}}`
	if err := os.WriteFile(claudeJSONPath(), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := SaveMCP("claude", MCPServer{Name: "fs", Type: "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "C:\\Users\\a b"}, Env: map[string]string{"TOKEN": "s3cret"}})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, s := range list {
		if s.Name == "fs" {
			id = s.ID
		}
		if s.Name == "mine" && !s.External {
			t.Fatal("user server not marked external")
		}
	}
	if list, err = SetMCPEnabled("claude", id, true); err != nil {
		t.Fatal(err)
	}
	v := readJSON(t, claudeJSONPath())
	if v["numStartups"].(float64) != 7 || v["projects"] == nil {
		t.Fatalf("other fields lost: %v", v)
	}
	servers := v["mcpServers"].(map[string]any)
	if servers["mine"] == nil || servers["fs"] == nil {
		t.Fatalf("servers = %v", servers)
	}
	if got := servers["fs"].(map[string]any)["env"].(map[string]any)["TOKEN"]; got != "s3cret" {
		t.Fatalf("env = %v", got)
	}
	if _, err := os.Stat(claudeJSONPath() + ".jieshangai-mcp.bak"); err != nil {
		t.Fatal("no backup of the original file")
	}
	// The UI state never carries env values.
	cacheMCP("claude", list)
	for _, s := range mcpSnapshot()["claude"] {
		for _, val := range s.Env {
			if val != "" {
				t.Fatal("env value leaked into state")
			}
		}
	}
	// Editing with a blank env value keeps the stored secret.
	if _, err := SaveMCP("claude", MCPServer{ID: id, Name: "fs", Type: "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "C:\\Users\\a b"}, Env: map[string]string{"TOKEN": ""}}); err != nil {
		t.Fatal(err)
	}
	servers = readJSON(t, claudeJSONPath())["mcpServers"].(map[string]any)
	if got := servers["fs"].(map[string]any)["env"].(map[string]any)["TOKEN"]; got != "s3cret" {
		t.Fatalf("secret lost on edit: %v", got)
	}
	// A name the user already uses is refused, not overwritten.
	if _, err := SaveMCP("claude", MCPServer{Name: "mine", Type: "http", URL: "https://x"}); err == nil {
		t.Fatal("accepted a name that clashes with a user server")
	}
	if err := clearMCP(); err != nil {
		t.Fatal(err)
	}
	servers = readJSON(t, claudeJSONPath())["mcpServers"].(map[string]any)
	if servers["fs"] != nil || servers["mine"] == nil {
		t.Fatalf("restore removed the wrong servers: %v", servers)
	}
	if list, _ := ListMCP("claude"); len(list) != 2 {
		t.Fatalf("stored list should survive restore: %+v", list)
	}
}

func TestCodexMCPUsesItsOwnBlock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	cfg := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	original := "model_provider = \"jieshangai\"\n\n[mcp_servers.mine]\ncommand = \"x\"\n\n# jieshangai-provider-start\n[model_providers.jieshangai]\nname = \"接上AI\"\n# jieshangai-provider-end\n"
	if err := os.WriteFile(cfg, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := SaveMCP("codex", MCPServer{Name: "web", Type: "stdio", Command: "uvx", Args: []string{`say "hi"`}, Env: map[string]string{"K": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	id := list[0].ID
	if _, err := SetMCPEnabled("codex", id, true); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(cfg)
	text := string(got)
	for _, want := range []string{"[mcp_servers.mine]", "# jieshangai-provider-start", mcpBlockStart, "[mcp_servers.web]", `args = ["say \"hi\""]`, "[mcp_servers.web.env]", `K = "v"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	list, _ = ListMCP("codex")
	if !list[0].Enabled {
		t.Fatal("enabled state not read back from config.toml")
	}
	if _, err := SaveMCP("codex", MCPServer{Name: "mine", Type: "http", URL: "https://x"}); err == nil {
		t.Fatal("accepted a name that clashes with a user server")
	}
	if _, err := DeleteMCP("codex", id); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(cfg)
	if strings.Contains(string(got), "mcp_servers.web") || strings.Contains(string(got), mcpBlockStart) {
		t.Fatalf("block left behind:\n%s", got)
	}
	if !strings.Contains(string(got), "[mcp_servers.mine]") || !strings.Contains(string(got), "# jieshangai-provider-end") {
		t.Fatalf("user content lost:\n%s", got)
	}
}

func TestMCPValidation(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	bad := []MCPServer{
		{Name: "has space", Type: "stdio", Command: "x"},
		{Name: "a.b", Type: "stdio", Command: "x"},
		{Name: "ok", Type: "stdio"},
		{Name: "ok", Type: "http", URL: "file:///etc/passwd"},
		{Name: "ok", Type: "stdio", Command: "x", Env: map[string]string{"BAD-KEY": "v"}},
		{Name: "ok", Type: "shell", Command: "x"},
	}
	for _, s := range bad {
		if _, err := SaveMCP("claude", s); err == nil {
			t.Fatalf("accepted %+v", s)
		}
	}
	if _, err := SaveMCP("claude", MCPServer{Name: "remote", Type: "sse", URL: "https://mcp.example.com/sse"}); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeMCPRefusesBrokenConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	if err := os.WriteFile(claudeJSONPath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := SaveMCP("claude", MCPServer{Name: "fs", Type: "http", URL: "https://x"})
	if err == nil {
		_, err = SetMCPEnabled("claude", list[0].ID, true)
	}
	if err == nil {
		t.Fatal("wrote into a broken ~/.claude.json")
	}
	got, _ := os.ReadFile(claudeJSONPath())
	if string(got) != "{broken" {
		t.Fatal("broken file was changed")
	}
}

func assertRuntimeFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s: got %q, %v, want %q", path, got, err, want)
	}
}

func runtimeFileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func preventRegistryWrite(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permissions required")
	}
	dir := filepath.Dir(path)
	mode := runtimeFileMode(t, dir)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, mode) })
	if f, err := os.CreateTemp(dir, "write-probe-"); err == nil {
		f.Close()
		os.Remove(f.Name())
		t.Skip("process can write to a read-only directory")
	} else if !os.IsPermission(err) {
		t.Fatal(err)
	}
}

func TestMCPBackupLeavesHomeAndConfigModesAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes required")
	}
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	if err := os.Chmod(home, 0o751); err != nil {
		t.Fatal(err)
	}
	original := "{\"preserved\":true}\n"
	path := claudeJSONPath()
	if err := os.WriteFile(path, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	// A predictable temp path used by older writers is user-owned.
	blockedTemp := path + ".jieshangai.tmp"
	if err := os.WriteFile(blockedTemp, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}
	enableMCP(t, "claude", MCPServer{Name: "one", Type: "http", URL: "https://example.test/mcp"})
	assertRuntimeFile(t, blockedTemp, "untouched")
	backup := path + ".jieshangai-mcp.bak"
	assertRuntimeFile(t, backup, original)
	for path, want := range map[string]os.FileMode{home: 0o751, path: 0o640, backup: 0o600, mcpStore("claude"): 0o600} {
		if got := runtimeFileMode(t, path); got != want {
			t.Fatalf("mode of %s is %o, want %o", path, got, want)
		}
	}
}

func TestClaudeMCPRequiresObjectRoot(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	list, err := SaveMCP("claude", MCPServer{Name: "one", Type: "stdio", Command: "example"})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{" \nnull\n", "[]", "17", "\"string\"", "\n"} {
		if err := os.WriteFile(claudeJSONPath(), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ListMCP("claude"); err == nil || !strings.Contains(err.Error(), "JSON 对象") {
			t.Fatalf("read %q: %v", raw, err)
		}
		if _, err := SetMCPEnabled("claude", list[0].ID, true); err == nil || !strings.Contains(err.Error(), "JSON 对象") {
			t.Fatalf("enable with %q: %v", raw, err)
		}
		assertRuntimeFile(t, claudeJSONPath(), raw)
	}
}

func TestCodexMCPRejectsMalformedBlockWithoutChangingConfig(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	list, err := SaveMCP("codex", MCPServer{Name: "one", Type: "stdio", Command: "example"})
	if err != nil {
		t.Fatal(err)
	}
	path := codexConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		mcpBlockStart + "\r\n[mcp_servers.one]\r\ncommand = 'example'\r\n# keep\r\n[profiles.work]\r\nmodel = 'x'\r\n",
		mcpBlockEnd + "\n# keep\n",
		mcpBlockStart + "\n" + mcpBlockStart + "\n" + mcpBlockEnd + "\n",
		mcpBlockStart + "\n[profiles.work]\nmodel = 'x'\n" + mcpBlockEnd + "\n",
	} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := SetMCPEnabled("codex", list[0].ID, true); !errors.Is(err, errCodexMCPBlock) {
			t.Fatalf("enable should reject malformed block: %v", err)
		}
		if err := clearMCP(); !errors.Is(err, errCodexMCPBlock) {
			t.Fatalf("restore should reject malformed block: %v", err)
		}
		assertRuntimeFile(t, path, raw)
	}
}

func TestCodexMCPRecognizesInlineAndDottedExternalServers(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	const agent = "codex"
	list, err := SaveMCP(agent, MCPServer{Name: "foo", Type: "stdio", Command: "managed"})
	if err != nil {
		t.Fatal(err)
	}
	id := list[0].ID
	for _, config := range []string{
		"[mcp_servers]\nfoo = { command = \"external\" }\n",
		"['mcp_servers'] # external\n\"\\u0066oo\".command = 'external'\n",
		"mcp_servers . \"foo\" = { command = 'external' }\n",
	} {
		writeHardeningFixture(t, codexConfigPath(), config)
		list, err := ListMCP(agent)
		if err != nil || len(list) != 1 || !list[0].Conflict || list[0].Enabled {
			t.Fatalf("inline/external conflict missing from list: %+v, %v", list, err)
		}
		if _, err := SetMCPEnabled(agent, id, true); !errors.Is(err, errMCPConflict) {
			t.Fatalf("enable did not recognize inline/dotted conflict: %v", err)
		}
		assertRuntimeFile(t, codexConfigPath(), config)
	}
	const config = "[mcp_servers]\nother = { command = 'external' }\n"
	writeHardeningFixture(t, codexConfigPath(), config)
	list, err = SetMCPEnabled(agent, id, true)
	if err != nil || len(list) != 2 || !list[0].Enabled || !list[1].External {
		t.Fatalf("valid inline server did not coexist with managed table: %+v, %v", list, err)
	}
}

func TestCodexMCPValidatesEntireCandidateBeforeReplacement(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	list, err := SaveMCP("codex", MCPServer{Name: "managed", Type: "stdio", Command: "example"})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"model = 'a'\nmodel = 'b'\n",
		"[profiles.work]\nsettings = { a = 1, a = 2 }\n",
		"[profiles.work]\nnumber = 01\n",
		"[profiles.work]\nvalue = \"\\q\"\n",
		"mcp_servers = { external = { command = 'example' } }\n",
	} {
		writeHardeningFixture(t, codexConfigPath(), bad)
		if _, err := SetMCPEnabled("codex", list[0].ID, true); !errors.Is(err, errInvalidCodexTOML) {
			t.Fatalf("unsafe candidate was accepted: %q, %v", bad, err)
		}
		assertRuntimeFile(t, codexConfigPath(), bad)
		if _, err := os.Stat(codexConfigPath() + ".jieshangai-mcp.bak"); !os.IsNotExist(err) {
			t.Fatalf("invalid candidate unexpectedly touched the backup: %v", err)
		}
	}
}

func TestClearMCPWithEmptyRegistryLeavesEmptyUserFiles(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	writeHardeningFixture(t, claudeJSONPath(), "")
	writeHardeningFixture(t, codexConfigPath(), "")
	if err := clearMCP(); err != nil {
		t.Fatal(err)
	}
	assertRuntimeFile(t, claudeJSONPath(), "")
	assertRuntimeFile(t, codexConfigPath(), "")
}

func TestCodexMCPPreservesCRLFAndRecognizesQuotedTables(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	path := codexConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	before := strings.Join([]string{
		"developer_instructions = '''", mcpBlockStart, "[mcp_servers.fake]", "'''",
		"[ 'mcp_servers' . 'two.parts' ] # external literal key", "command = 'custom'",
		"[mcp_servers . \"\\u006dine\" . env]", "USER_KEY = 'custom'", "# trailing comment", "", "",
	}, "\r\n")
	after := "[profiles.work]\r\nmodel = 'x'\r\n\r\n# keep this exact tail\r\n"
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	list := enableMCP(t, "codex", MCPServer{Name: "fake", Type: "stdio", Command: "example"})
	externals := map[string]bool{}
	for _, s := range list {
		if s.External {
			externals[s.Name] = true
		}
	}
	if !externals["two.parts"] || !externals["mine"] || externals["fake"] {
		t.Fatalf("wrong external names: %v", externals)
	}
	if _, err := SaveMCP("codex", MCPServer{Name: "mine", Type: "stdio", Command: "another"}); err == nil {
		t.Fatal("accepted name already defined by a quoted subtable")
	}
	block := mcpBlockStart + "\r\n[mcp_servers.fake]\r\ncommand = \"example\"\r\nargs = []\r\n" + mcpBlockEnd + "\r\n"
	assertRuntimeFile(t, path, before+block)
	if err := os.WriteFile(path, []byte(before+block+after), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := clearMCP(); err != nil {
		t.Fatal(err)
	}
	assertRuntimeFile(t, path, before+after)
}

func TestActiveMCPChangesRollBackOnRegistryFailure(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			s := enableMCP(t, agent, MCPServer{Name: "one", Type: "stdio", Command: "old"})[0]
			path := claudeJSONPath()
			if agent == "codex" {
				path = codexConfigPath()
			}
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			registry, err := os.ReadFile(mcpStore(agent))
			if err != nil {
				t.Fatal(err)
			}
			mode := runtimeFileMode(t, path)
			preventRegistryWrite(t, mcpStore(agent))
			s.Name, s.Command = "new", "new"
			if _, err := SaveMCP(agent, s); !os.IsPermission(err) {
				t.Fatalf("active edit = %v, want permission error", err)
			}
			assertRuntimeFile(t, path, string(original))
			if _, err := DeleteMCP(agent, s.ID); !os.IsPermission(err) {
				t.Fatalf("active delete = %v, want permission error", err)
			}
			assertRuntimeFile(t, path, string(original))
			assertRuntimeFile(t, mcpStore(agent), string(registry))
			if got := runtimeFileMode(t, path); got != mode {
				t.Fatalf("rollback changed live mode from %o to %o", mode, got)
			}
		})
	}
}
