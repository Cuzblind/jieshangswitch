package clientruntime

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUserLaunchCodexNeverSyncs(t *testing.T) {
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); http.Error(w, "offline", 503) }))
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	if err := a.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	a.env.FindCLI = func(string) bool { return false }
	a.env.ToolSnapshot = func() []ToolStatus {
		return []ToolStatus{{Agent: "codex", Inspected: true, GUIInspected: true, GUIInstalled: true, GUIAvailable: true}}
	}
	launches := 0
	a.env.LaunchGUI = func(_, _, _ string) error { launches++; return nil }
	before, _ := os.ReadFile(paths().CodexConfig())
	for _, state := range []string{"checking", "offline", "ok"} {
		a.statuses = []AgentStatus{{Agent: "codex", Configured: true, State: state}}
		if err := a.DesktopAction(DesktopRequest{Agent: "codex", Action: "launch-gui"}); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := os.ReadFile(paths().CodexConfig())
	if launches != 3 || calls.Load() != 0 || string(before) != string(after) {
		t.Fatalf("launches %d, network %d", launches, calls.Load())
	}
	writeCatalogCache(gw.URL, "codex", fakeKey, catalogCacheEntry{Withdrawn: true})
	if err := a.DesktopAction(DesktopRequest{Agent: "codex", Action: "launch-gui"}); err == nil || launches != 3 {
		t.Fatal("accepted revoked connection")
	}
}

func TestUserLaunchSyncedClaudeIsLocal(t *testing.T) {
	a, _, launched := claudeLaunchFixture(t)
	a.syncDesktopCatalog("claude", fakeKey)
	a.env.HTTP = &http.Client{Transport: gatewayTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("opening a synchronized menu contacted gateway")
		return nil, context.Canceled
	})}
	if err := a.DesktopAction(DesktopRequest{Action: "launch-gui", Agent: "claude"}); err != nil || *launched != 1 {
		t.Fatal(err)
	}
}

func TestUserLaunchWhileOtherBalanceStalls(t *testing.T) {
	hold := make(chan struct{})
	entered := make(chan struct{}, 1)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/install/balance":
			if strings.HasSuffix(r.Header.Get("Authorization"), "slow") {
				select {
				case entered <- struct{}{}:
				default:
				}
				select {
				case <-hold:
				case <-r.Context().Done():
					return
				}
			}
			io.WriteString(w, `{"success":true,"data":{"balance_cny":"12"}}`)
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer gw.Close()
	defer close(hold)
	a, _ := testDesktopApp(t, gw)
	a.env.Configured = func(agent, _ string) (string, bool) {
		if agent == "claude" {
			return "slow", true
		}
		return fakeKey, true
	}
	a.env.FindCLI = func(agent string) bool { return agent == "claude" }
	a.env.ToolSnapshot = func() []ToolStatus {
		return []ToolStatus{{Agent: "codex", Inspected: true, GUIInspected: true, GUIInstalled: true, GUIAvailable: true}}
	}
	a.env.LaunchGUI = func(_, _, _ string) error { return nil }
	p := startRuntimePipe(t, a)
	first := p.receive(t, "").State.Statuses[1]
	if !first.Configured || first.State == "nocli" {
		t.Fatalf("desktop misclassified: %+v", first)
	}
	waitDesktopRead(t, entered)
	p.send(t, `{"id":"go","action":"launch-gui","agent":"codex"}`)
	if r := p.receive(t, "go"); r.Error != "" {
		t.Fatal(r.Error)
	}
	deadline := time.Now().Add(time.Second)
	for a.DesktopState().Statuses[1].State != "ok" {
		if time.Now().After(deadline) {
			t.Fatal("Codex still waiting for Claude")
		}
		time.Sleep(time.Millisecond * 10)
	}
}

func TestUserLaunchDoesNotQueueBehindOtherAssistant(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.Configured = func(string, string) (string, bool) { return fakeKey, true }
	started, release := make(chan struct{}), make(chan struct{})
	a.env.Launch = func(agent, secret string) error {
		if agent == "claude" {
			close(started)
			<-release
		}
		return nil
	}
	p := startRuntimePipe(t, a)
	defer close(release)
	p.receive(t, "")
	p.send(t, `{"id":"one","action":"launch","agent":"claude"}`)
	waitDesktopRead(t, started)
	p.send(t, `{"id":"two","action":"launch","agent":"codex"}`)
	if r := p.receive(t, "two"); r.Error != "" {
		t.Fatal(r.Error)
	}
	p.send(t, `{"id":"dup","action":"launch","agent":"claude"}`)
	if r := p.receive(t, "dup"); r.Error == "" {
		t.Fatal("duplicate launch")
	}
}

func TestSingleRestoreAndSignOut(t *testing.T) {
	for _, agent := range []string{"codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			gw := httptest.NewServer((&fakeGW{models: 200}).handler())
			defer gw.Close()
			a, _ := testDesktopApp(t, gw)
			for _, name := range []string{"claude", "codex"} {
				if err := a.env.Write(name, gw.URL, fakeKey); err != nil {
					t.Fatal(err)
				}
			}
			a.saveClientAuth("local-test")
			if err := saveModelPrefs(modelPrefs{CodexModel: "keep-codex", ClaudeModel: "keep-claude"}); err != nil {
				t.Fatal(err)
			}
			other, path := "claude", paths().ClaudeSettings()
			if agent == "claude" {
				other, path = "codex", paths().CodexConfig()
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			action := func(op, which string, confirm bool) error {
				return a.DesktopAction(DesktopRequest{Action: op, Agent: which, Confirm: confirm})
			}
			if err := action("restore", agent, false); err != nil {
				t.Fatal(err)
			}
			if action("restore-confirm", other, true) == nil || action("sign-out-confirm", "", true) == nil {
				t.Fatal("confirmation changed scope")
			}
			if err := action("restore-confirm", agent, true); err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(path)
			prefs := loadModelPrefs()
			if err != nil || string(before) != string(after) || a.configuredDesktopSecret(agent) != "" || a.configuredDesktopSecret(other) != fakeKey || !a.hasClientAuth() {
				t.Fatal("restore leaked across scopes", err)
			}
			if (prefs.CodexModel == "keep-codex") != (other == "codex") || (prefs.ClaudeModel == "keep-claude") != (other == "claude") {
				t.Fatal("wrong preference scope")
			}
			if err := action("sign-out", "", false); err != nil {
				t.Fatal(err)
			}
			if err := action("sign-out-confirm", "", true); err != nil {
				t.Fatal(err)
			}
			if a.configuredDesktopSecret(other) != "" || a.hasClientAuth() || loadClientAuth(gw.URL) != "" || a.DesktopState().Balance != nil || NewDesktop(a.env, "test").hasClientAuth() {
				t.Fatal("residual login")
			}
		})
	}
}

func TestExistingDesktopConnectAndRefresh(t *testing.T) {
	base := (&fakeGW{models: 200}).handler()
	var posts, installs atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.URL.Path != "/api/install/progress" {
			posts.Add(1)
		}
		base.ServeHTTP(w, r)
	}))
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.FindCLI = func(string) bool { return false }
	a.env.ToolSnapshot = func() []ToolStatus {
		return []ToolStatus{{Agent: "codex", Inspected: true, GUIInspected: true, GUIAvailable: true, GUIInstalled: true}}
	}
	a.env.InstallDesktop = func(context.Context, string, string, func(string)) error { installs.Add(1); return nil }
	if err := a.DesktopAction(DesktopRequest{Action: "connect-ticket", Agent: "codex", Ticket: "goodticket123"}); err != nil {
		t.Fatal(err)
	}
	if a.configuredDesktopSecret("codex") != fakeKey || installs.Load() != 0 {
		t.Fatal("existing desktop required CLI installation")
	}
	before, err := os.ReadFile(paths().CodexConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DesktopAction(DesktopRequest{Action: "refresh"}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(paths().CodexConfig())
	if err != nil || string(before) != string(after) || posts.Load() != 1 || installs.Load() != 0 {
		t.Fatal("refresh modified configuration, installed software or requested a new credential")
	}
}

func TestSeparateWalletAndUnknownRecharge(t *testing.T) {
	var offline atomic.Bool
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			w.WriteHeader(503)
			return
		}
		if r.Header.Get("Authorization") == "Bearer team" {
			io.WriteString(w, `{"success":true,"data":{"balance_cny":"28.5","account_label":"B","workspace":{"kind":"team","team_id":10,"label":"B team"}}}`)
		} else {
			io.WriteString(w, `{"success":true,"data":{"balance_cny":"17","account_label":"A","workspace":{"kind":"personal","label":"Personal"}}}`)
		}
	}))
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.Configured = func(agent, _ string) (string, bool) {
		if agent == "codex" {
			return "team", true
		}
		return "personal", true
	}
	a.refreshStatus(true)
	cards := a.DesktopState().Statuses
	if cards[0].AccountLabel != "A" || cards[1].AccountLabel != "B" || cards[1].WorkspaceLabel != "B team" || cards[0].BalanceText == cards[1].BalanceText {
		t.Fatal("mixed up billing identities")
	}
	offline.Store(true)
	a.refreshStatus(true)
	a.env.Open = func(string) error { t.Fatal("opened a personal recharge when the workspace is unknown"); return nil }
	if err := a.DesktopAction(DesktopRequest{Action: "recharge"}); err == nil {
		t.Fatal("unknown billing target")
	}
}

func TestInstalledAppWithoutCatalogIsNotSynced(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
	a.env.InstallDesktop = func(context.Context, string, string, func(string)) error { return nil }
	if err := a.startDesktopInstall("codex", "gui"); err != nil {
		t.Fatal(err)
	}
	a.installMu.Lock()
	op := a.installations["codex"]
	a.installMu.Unlock()
	waitDesktopRead(t, op.done)
	if op.state.Component != "sync-pending" || op.state.Error != "" || !strings.Contains(op.state.Line, "尚未同步") {
		t.Fatalf("misleading install result %+v", op.state)
	}
}

func TestUserLaunchRejectsExternallyChangedProvider(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.codexLaunchModel = paths().CodexLaunchModel
	if err := a.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	launches := 0
	a.env.LaunchGUI = func(string, string, string) error { launches++; return nil }
	launch := DesktopRequest{Agent: "codex", Action: "launch-gui"}
	if err := a.DesktopAction(launch); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(paths().CodexConfig())
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(before), `model_provider = "jieshangai"`, `model_provider = "other"`, 1)
	if err := os.WriteFile(paths().CodexConfig(), []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.DesktopAction(launch); err == nil || launches != 1 {
		t.Fatal("wrong provider launched")
	}
	after, err := os.ReadFile(paths().CodexConfig())
	if err != nil || string(after) != edited {
		t.Fatal("external config overwritten")
	}
}

func TestCodexNativeProjectEditKeepsBothLaunchesLocal(t *testing.T) {
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "offline", 503)
	}))
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.codexLaunchModel = paths().CodexLaunchModel
	if err := a.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	path := paths().CodexConfig()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const end = "# jieshangai-provider-end"
	edited := strings.Replace(string(raw), end, "[projects.'C:\\Work']\ntrust_level = \"trusted\"\n"+end, 1)
	if edited == string(raw) || os.WriteFile(path, []byte(edited), 0600) != nil {
		t.Fatal("could not simulate the native project edit")
	}
	var cli, gui int
	a.env.FindCLI = func(string) bool { return true }
	a.env.Launch = func(string, string) error { cli++; return nil }
	a.env.LaunchGUI = func(string, string, string) error { gui++; return nil }
	for _, action := range []string{"launch", "launch-gui"} {
		if err := a.DesktopAction(DesktopRequest{Agent: "codex", Action: action}); err != nil {
			t.Fatal(err)
		}
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != edited || cli != 1 || gui != 1 || calls.Load() != 0 {
		t.Fatal("launch changed the project, contacted the gateway or did not open both components")
	}
}

func TestScopedRestoreRollsBackOnPreferenceFailure(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	if err := a.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelPrefsPath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.DesktopAction(DesktopRequest{Agent: "codex", Action: "restore"}); err != nil {
		t.Fatal(err)
	}
	if err := a.DesktopAction(DesktopRequest{Agent: "codex", Action: "restore-confirm", Confirm: true}); err == nil {
		t.Fatal("bad preference file reported success")
	}
	if a.configuredDesktopSecret("codex") != fakeKey {
		t.Fatal("failed restore disconnected Codex")
	}
}

func TestWindowsDesktopKeyMismatchPreservesCLI(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.GOOS = "windows"
	a.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
	a.env.LaunchGUI = func(string, string, string) error { return errCodexUserKey }
	if err := a.DesktopAction(DesktopRequest{Action: "launch-gui", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	if v := a.getView(); v.Action != "switch-account" || v.Agent != "codex" {
		t.Fatal("missing guided recovery")
	}
	if err := a.DesktopAction(DesktopRequest{Action: "launch", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
}
