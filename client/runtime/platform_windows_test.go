//go:build windows

package clientruntime

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTerminalWrapperScriptStaysASCIIRelativeAndScoped(t *testing.T) {
	const agent = "claude"
	s := claudeTerminalWrapper
	for i := 0; i < len(s); i++ {
		if s[i] > 0x7e {
			t.Fatalf("%s: non-ASCII byte %q would be corrupted by cmd codepages", agent, s[i])
		}
	}
	// Paths must come from runtime expansion, never embedded absolutes that
	// break on non-ASCII profile directories.
	if !strings.Contains(s, "set \"PATH=%~dp0..\\tools\\bin;%PATH%\"") {
		t.Fatalf("%s: PATH line is not runtime-relative: %q", agent, s)
	}
	if !strings.Contains(s, "call \"%~dp0..\\tools\\bin\\"+agent+".cmd\"") {
		t.Fatalf("%s: shim call missing: %q", agent, s)
	}
	if strings.Contains(s, "JIESHANGAI_CODEX_KEY") {
		t.Fatalf("claude wrapper must not carry the codex key: %q", s)
	}
}

func TestWindowsVersionProbeWithBatchLauncher(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 profile & 100% !")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex.cmd", "claude.bat"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("@echo off\r\nif not \"%~1\"==\"--version\" exit /b 3\r\necho 1.2.3\r\n"), 0700); err != nil {
			t.Fatal(err)
		}
		out, err := runToolCommand(t.Context(), path, []string{"--version"}, cmdEnv(), false)
		if err != nil || strings.TrimSpace(out) != "1.2.3" {
			t.Fatal(name, err, out)
		}
	}
}

func TestCmdSafeEnvValue(t *testing.T) {
	for _, v := range []string{"", "ascii-key-123", "aB+/=~"} {
		if !cmdSafeEnvValue(v) {
			t.Fatalf("batch-safe value rejected: %q", v)
		}
	}
	for _, v := range []string{"a%PATH%", "密码", "tab\tchar", "nl\nchar", "a!b", "a\"b", "A&B", "a^b", "a;b", "a(b)"} {
		if cmdSafeEnvValue(v) {
			t.Fatalf("batch-unsafe value accepted: %q", v)
		}
	}
}

func TestWindowsCLIUsesProbedEntryWithoutInterpolatingPaths(t *testing.T) {
	for _, entry := range []toolEntry{
		{Program: `C:\Users\中文目录\tools & helpers\codex.cmd`},
		{Program: `C:\Users\O'Brien\node.exe`, Args: []string{`C:\Users\O'Brien\接上AI\codex.js`}},
	} {
		command, env := windowsCLICommand("codex", entry, nil)
		if command != "& $env:JIESHANGAI_CLI_FILE" && command != "& $env:JIESHANGAI_CLI_FILE $env:JIESHANGAI_CLI_ENTRY" {
			t.Fatal("interpolated shell command", command)
		}
		if len(env) != 1+len(entry.Args) || env[0] != "JIESHANGAI_CLI_FILE="+entry.Program ||
			len(entry.Args) == 1 && (env[1] != "JIESHANGAI_CLI_ENTRY="+entry.Args[0] || !strings.Contains(command, "CLI_ENTRY")) {
			t.Fatal("verified entry lost", env)
		}
	}
}

func TestCmdFallbackUsesOnlyVerifiedProgramAndCurrentCredential(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 & 100% !")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "launcher.cmd")
	if err := os.WriteFile(f, []byte("@echo off\r\nif not \"%JIESHANGAI_CODEX_KEY%\"==\"current\" exit /b 3\r\nif not \"%~1\"==\"%JIESHANGAI_CLI_ENTRY%\" exit /b 4\r\necho ok\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIESHANGAI_CLI_ENTRY", "wrong")
	t.Setenv("JIESHANGAI_CODEX_KEY", "old")
	for _, args := range [][]string{nil, {filepath.Join(dir, "codex.js")}} {
		_, extra := windowsCLICommand("codex", toolEntry{Program: f, Args: args}, []string{"JIESHANGAI_CODEX_KEY=current"})
		c := hidden(exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")))
		c.SysProcAttr.CmdLine = "cmd.exe " + strings.Replace(cmdTerminalArgs(len(args) == 1), "/k ", "/c ", 1)
		c.Env = cmdEnv(extra...)
		if out, err := c.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatal("verified CLI fallback failed", err)
		}
	}
}

func TestShortPathNeverReturnsSpaces(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "wrapper.cmd")
	if err := os.WriteFile(p, []byte("@echo off\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// The exact result depends on 8.3-name availability; both outcomes are
	// valid as long as a returned path is usable as one command-line token.
	if sp := shortPath(p); sp != "" && strings.ContainsAny(sp, " \"") {
		t.Fatalf("short path still contains separators: %q", sp)
	}
	if sp := shortPath(filepath.Join(dir, "definitely-missing-file")); sp != "" {
		t.Fatalf("short path returned for a missing file: %q", sp)
	}
}
