package clientruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDesktopRuntimeRequiresUnambiguousClaudeImage(t *testing.T) {
	home := t.TempDir()
	roots := windowsClaudeRoots(home)
	old := filepath.Join(roots[1][1], "claude-code", "2.1.121", "0123abcdefff", "claude.exe")
	mac := filepath.Join(roots[0][1], "claude-code", "2.1.347", "0123abcdefff", "claude.app", "Contents", "MacOS", "claude")
	cli := filepath.Join(home, "node_modules", "claude-code", "2.1.347", "claude.exe")
	for _, tc := range []struct {
		images []string
		want   string
	}{
		{[]string{cli, old, old}, "2.1.121"}, {[]string{cli, mac}, "2.1.347"}, {[]string{cli}, ""},
		{[]string{old, mac}, ""}, {[]string{old + ".bak"}, ""}, {nil, ""},
	} {
		if got := runningClaudeVersion(tc.images, roots); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
}

func TestCodexVersionOnlyFromRecentDesktopHeader(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	write := func(name, origin, version, source string, at time.Time) string {
		dir := filepath.Join(home, ".codex", "sessions", at.Format("2006/01/02"))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "rollout-"+name+".jsonl")
		data := fmt.Sprintf(`{"timestamp":"%s","type":"session_meta","payload":{"timestamp":"%s","originator":"%s","cli_version":"%s","source":%s,"base_instructions":"%s"}}`,
			at.Format(time.RFC3339), at.Format(time.RFC3339), origin, version, source, strings.Repeat("X", 9000))
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("cli", "codex_cli_rs", "0.177.4", `"cli"`, now)
	write("other", "T3 Code", "0.177.3", `"vscode"`, now)
	write("agent", "Codex Desktop", "0.177.2", `{"subagent":"test"}`, now)
	write("bad", "Codex Desktop", "not-a-version", `"vscode"`, now)
	write("stale", "Codex Desktop", "0.174.1", `"vscode"`, now.Add(-25*time.Hour))
	if v, _ := recentCodexVersion(t.Context(), home, now); v != "" {
		t.Fatal(v)
	}
	stamp := now.Add(-2 * time.Hour)
	write("desktop", "Codex Desktop", "0.176.1", `"vscode"`, stamp)
	if v, at := recentCodexVersion(t.Context(), home, now); v != "0.176.1" || at != stamp.Format(time.RFC3339) {
		t.Fatalf("%q %q", v, at)
	}
	if v, _ := recentCodexVersion(t.Context(), home, now.Add(25*time.Hour)); v != "" {
		t.Fatal("outdated session retained")
	}
}

func TestVersionErrorsKeepOnlyNumericVersions(t *testing.T) {
	for _, agent := range []string{"Claude Code", "Codex CLI"} {
		msg := agent + " 2.1.121 does not support this model; version 2.1.280 or newer is required. secret-do-not-display"
		raw, _ := json.Marshal(map[string]any{"error": map[string]string{"message": msg}})
		err := classifyChatProbeFailure(400, raw)
		if err == nil || !strings.Contains(err.Error(), "2.1.280") || !strings.Contains(err.Error(), "2.1.121") || strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
	}
}

func TestUpdateSelectionDoesNotTouchOtherComponentOrConfiguration(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		for _, kind := range []string{"cli", "gui", ""} {
			t.Run(agent+"/"+kind, func(t *testing.T) {
				gw := httptest.NewServer((&fakeGW{models: 200}).handler())
				defer gw.Close()
				a, _ := testDesktopApp(t, gw)
				tool := ToolStatus{Agent: agent, CLIInstalled: true, GUIInstalled: true, CLIVersion: "1.0.0", GUIVersion: "2.0.0", LatestCLI: "1.1.0", LatestGUI: "2.1.0"}
				a.env.ToolSnapshot = func() []ToolStatus { return []ToolStatus{tool} }
				a.env.Running = func(string) bool { return kind == "gui" }
				a.env.guiRunning = func(string) bool { return kind == "cli" }
				installed := ""
				a.env.InstallDesktop = func(ctx context.Context, name, component string, progress func(string)) error {
					installed = component
					return nil
				}
				a.env.SyncGUIModels = func(string, string, string, *DesktopCatalogPayload) error {
					t.Error("model sync during update")
					return nil
				}
				r := DesktopRequest{Action: "update-tool", Agent: agent, Mode: kind}
				if err := a.DesktopAction(r); err != nil {
					t.Fatal(err)
				}
				a.installMu.Lock()
				op := a.installations[agent]
				a.installMu.Unlock()
				select {
				case <-op.done:
				case <-time.After(5 * time.Second):
					t.Fatal("update stalled")
				}
				want := "update"
				if kind != "" {
					want += "-" + kind
				}
				if installed != want || op.state.Component != want {
					t.Fatalf("%s %+v", installed, op.state)
				}
				tool.CLIExternal = true
				tool.GUIExternal = true
				if err := a.DesktopAction(r); err == nil {
					t.Fatal("external update admitted")
				}
				r.Mode = "anything"
				if err := a.DesktopAction(r); err == nil {
					t.Fatal("invalid mode admitted")
				}
			})
		}
	}
}

func TestVersionCheckRefreshesBothAgentsAndPreservesTimedOutInstall(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	for _, agent := range []string{"claude", "codex"} {
		m.probed[agent], m.guiProbed[agent] = time.Now(), time.Now()
		m.put(ToolStatus{Agent: agent, Inspected: true, CLIInstalled: true, CLIVersion: "1.0.0", LatestCLI: "1.2.0"})
	}
	// All four local probes must be started independently despite a fresh cache.
	started := make(chan string, 4)
	proceed := make(chan struct{})
	m.probeCLI = func(agent string) (toolEntry, cliProbe) {
		started <- agent + "-cli"
		<-proceed
		if agent == "claude" {
			return toolEntry{}, cliUnknown
		}
		return toolEntry{Program: "codex", Version: "1.1.0"}, cliFound
	}
	m.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) {
		started <- agent + "-gui"
		<-proceed
		return guiInfo{}, nil
	}
	down := httptest.NewServer((&fakeGW{}).handler())
	down.Close()
	m.download = testDownloader(down)
	m.npmRegistries = []string{down.URL}
	done := make(chan error, 1)
	go func() { done <- m.checkUpdates(t.Context()) }()
	for i := 0; i < 4; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(proceed)
			t.Fatal("did not refresh all components")
		}
	}
	close(proceed)
	if err := <-done; err == nil {
		t.Fatal("offline lookup reported success")
	}
	if s := m.state("claude"); !s.CLIInstalled || s.CLIVersion != "1.0.0" || s.LatestCLI != "1.2.0" {
		t.Fatal(s)
	}
	if s := m.state("codex"); s.CLIVersion != "1.1.0" || s.LatestCLI != "1.2.0" {
		t.Fatal(s)
	}
}

func TestUpdateLauncherFailureRestoresPreviousReceipt(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	if err := os.MkdirAll(filepath.Dir(m.receipt("codex")), 0700); err != nil {
		t.Fatal(err)
	}
	old := toolEntry{Program: filepath.Join(m.root, "old-codex"), Version: "1.0.0"}
	if err := m.activateCLI("codex", old); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(m.root, "bin", "codex")
	if m.goos == "windows" {
		shim += ".cmd"
	}
	if err := os.Remove(shim); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(shim, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.activateCLI("codex", toolEntry{Program: filepath.Join(m.root, "next"), Version: "1.0.1"}); err == nil {
		t.Fatal("broken launcher accepted")
	}
	if got, ok := m.readEntry("codex"); !ok || got.Version != old.Version {
		t.Fatal("failed update lost working receipt", got)
	}
}

func TestExternalExecutableNeverOfferedAsManagedPackage(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	m.goos = "windows"
	m.recordGUI("claude", guiInfo{Path: "claude.exe", External: true, Version: "1.2.3.0"})
	m.recordLatest("claude", "", "19.0.0.0")
	s := m.snapshot()[0]
	if s.UpdateAvailable || !s.GUIExternal || !s.GUIInstalled {
		t.Fatal(s)
	}
}

func TestVersionCheckWhileLaunchingUsesKnownCLI(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	m.entries["codex"] = toolEntry{Program: "codex", Version: "0.177.3"}
	m.put(ToolStatus{Agent: "codex", CLIInstalled: true, Inspected: true, CLIVersion: "0.177.3"})
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.probeCLI = func(agent string) (toolEntry, cliProbe) {
		close(started)
		<-release
		return toolEntry{Program: "codex", Version: "0.177.4"}, cliFound
	}
	go func() { m.inspectCLI(t.Context(), "codex", true); close(done) }()
	<-started
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	ready := m.cliReadyContext(ctx, "codex")
	close(release)
	<-done
	if !ready || ctx.Err() != nil || m.state("codex").CLIVersion != "0.177.4" {
		t.Fatal("version probe delayed launch or lost result")
	}
}
