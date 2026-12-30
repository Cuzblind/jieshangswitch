//go:build windows

package clientruntime

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func platformOSLabel() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "Windows"
	}
	defer key.Close()
	build, _, _ := key.GetStringValue("CurrentBuild")
	if value, _ := strconv.Atoi(build); value >= 22000 {
		return "Windows 11"
	}
	return "Windows 10"
}

func openTarget(target string) error {
	return hidden(exec.Command("rundll32", "url.dll,FileProtocolHandler", target)).Start()
}

func openDir(which string) error {
	p := paths()
	dir := map[string]string{"claude": filepath.Dir(p.ClaudeSettings()), "codex": filepath.Dir(p.CodexConfig()), "jieshangai": p.Dir()}[which]
	if dir == "" {
		return nil
	}
	if _, err := os.Stat(dir); err != nil {
		dir = homeDir()
	}
	return exec.Command("explorer.exe", dir).Start()
}

// A pre-existing Windows Terminal process can have the previous account's
// environment. For Codex start a child with the verified key in its environment
// only. Never put the key in a script, command line, or persistent launch file.
func launch(agent, secret string) error {
	return launchWindowsCLI(agent, secret, toolEntry{})
}

func launchWindowsCLI(agent, secret string, entry toolEntry) error {
	if !validAgent(agent) {
		return errors.New("invalid assistant")
	}
	workDir := resolveLaunchWorkDir()
	// A successful wt.exe exit only means the tab was created. Its wrapper
	// calls our .cmd shim, which does not exist for an external CLI. Older
	// shims also embed UTF-8 paths which cmd may decode in a legacy code page.
	shim := filepath.Join(toolRoot(), "bin", agent+".cmd")
	st, err := os.Stat(shim)
	managed := entry.Program == "" || pathInside(toolRoot(), entry.Program)
	if agent == "claude" && managed && err == nil && st.Mode().IsRegular() &&
		cmdSafeEnvValue(shim) && !strings.Contains(workDir, ";") {
		if wt := windowsTerminalPath(); wt != "" && launchWindowsTerminal(wt, workDir) == nil {
			return nil
		}
	}
	if agent == "codex" && entry.Program == "" && err == nil && st.Mode().IsRegular() {
		entry.Program = shim
	}
	command, extra := windowsCLICommand(agent, entry, []string{"JIESHANGAI_WORKDIR=" + workDir})
	if command == agent && entry.Program != "" {
		return errors.New("无法核对命令行入口，请重新检查安装状态")
	}
	if agent == "codex" && secret != "" {
		extra = append(extra, "JIESHANGAI_CODEX_KEY="+secret)
	}
	if err := launchPowerShellTerminal(command, extra); err == nil || command == agent {
		return err
	}
	return launchCmdTerminal(len(entry.Args) == 1, extra)
}

// Prefer the entry already verified by the version probe if the shim is
// unavailable. Paths travel as data, never as PowerShell source.
func windowsCLICommand(agent string, entry toolEntry, extra []string) (string, []string) {
	valid := func(path string) bool { return filepath.IsAbs(path) && !strings.ContainsAny(path, "\"\r\n\x00") }
	if !valid(entry.Program) || len(entry.Args) > 1 || len(entry.Args) == 1 && !valid(entry.Args[0]) {
		return agent, extra
	}
	extra = append(extra, "JIESHANGAI_CLI_FILE="+entry.Program)
	if len(entry.Args) == 1 {
		return "& $env:JIESHANGAI_CLI_FILE $env:JIESHANGAI_CLI_ENTRY", append(extra, "JIESHANGAI_CLI_ENTRY="+entry.Args[0])
	}
	return "& $env:JIESHANGAI_CLI_FILE", extra
}

// windowsTerminalPath prefers Windows Terminal (Windows 11 default; Windows 10
// only when the Store package is installed).
func windowsTerminalPath() string {
	if p, err := exec.LookPath("wt.exe"); err == nil {
		return p
	}
	// App execution aliases are per-user and not always inherited by helper
	// processes; probe the well-known alias location as well.
	candidate := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", "wt.exe")
	if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
		return candidate
	}
	return ""
}

func launchWindowsTerminal(wt, workDir string) error {
	dir := filepath.Join(homeDir(), ".jieshangai", "launch")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	wrapper := filepath.Join(dir, "claude-terminal.cmd")
	if err := writePrivateFile(wrapper, []byte(claudeTerminalWrapper)); err != nil {
		return err
	}
	target := wrapper
	if strings.ContainsAny(target, " ") {
		// wt re-tokenizes its command line; a short path avoids quote mangling
		// when the profile directory contains spaces.
		if sp := shortPath(target); sp != "" {
			target = sp
		} else {
			return errors.New("terminal wrapper path cannot be passed to wt safely")
		}
	}
	if workDir == "" {
		workDir = homeDir()
	}
	c := exec.Command(wt, "-w", "0", "new-tab", "--title", agentName("claude"), "--startingDirectory", workDir, "cmd", "/d", "/k", target)
	c.Env = cmdEnv()
	return c.Run()
}

// Keep paths relative and ASCII so cmd's codepage cannot corrupt the profile.
const claudeTerminalWrapper = "@echo off\r\n" +
	"set \"PATH=%~dp0..\\tools\\bin;%PATH%\"\r\n" +
	"call \"%~dp0..\\tools\\bin\\claude.cmd\"\r\n"

// cmdSafeEnvValue reports whether a value survives batch-file parsing: cmd
// expands %...% sequences and decodes batch files in the console codepage.
// The wrapper path is also passed to cmd /k as a command. Use PowerShell
// for special characters, even in home directories without spaces.
func cmdSafeEnvValue(v string) bool {
	if strings.ContainsAny(v, "%\"!&|<>^();") {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

// shortPath returns an 8.3 path without spaces, or "" when unavailable.
func shortPath(p string) string {
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return ""
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(p16, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		return ""
	}
	s := windows.UTF16ToString(buf[:n])
	if strings.ContainsAny(s, " \"") {
		return ""
	}
	return s
}

func launchPowerShellTerminal(command string, extra []string) error {
	// Start-Process already sets the directory. "(if ...)" in the nested
	// command was parsed as an attempt to run a program named "if".
	script := "$wd = if ($env:JIESHANGAI_WORKDIR) { $env:JIESHANGAI_WORKDIR } else { $env:USERPROFILE }; Start-Process -FilePath (Join-Path $PSHOME 'powershell.exe') -WorkingDirectory $wd -ArgumentList @('-NoExit','-NoProfile','-Command','" + command + "') -ErrorAction Stop"
	cmd := hidden(exec.Command(powershell(), "-NoProfile", "-NonInteractive", "-Command", script))
	cmd.Env = cmdEnv(extra...)
	return cmd.Run()
}

// Do not search the selected workspace for an executable named codex/claude.
// Keep the probed executable and optional Node entry on the fallback path too.
func cmdTerminalArgs(hasEntry bool) string {
	if hasEntry {
		return `/d /v:off /s /k ""%JIESHANGAI_CLI_FILE%" "%JIESHANGAI_CLI_ENTRY%""`
	}
	return `/d /v:off /s /k ""%JIESHANGAI_CLI_FILE%""`
}

func launchCmdTerminal(hasEntry bool, extra []string) error {
	script := "$wd = if ($env:JIESHANGAI_WORKDIR) { $env:JIESHANGAI_WORKDIR } else { $env:USERPROFILE }; Start-Process -FilePath (Join-Path $env:SystemRoot 'System32\\cmd.exe') -WorkingDirectory $wd -ArgumentList '" + cmdTerminalArgs(hasEntry) + "' -ErrorAction Stop"
	cmd := hidden(exec.Command(powershell(), "-NoProfile", "-NonInteractive", "-Command", script))
	cmd.Env = cmdEnv(extra...)
	return cmd.Run()
}
