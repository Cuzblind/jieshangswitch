package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var claudeTicket = DesktopRequest{Action: "connect-ticket", Agent: "claude", Ticket: "goodticket123"}

type importFixture struct {
	app                        *App
	claims, launches, catalogs atomic.Int32
	running                    atomic.Bool
	reports                    chan string
}

func newImportFixture(t *testing.T) *importFixture {
	return importWithModel(t, "claude-sonnet-5")
}

func importWithModel(t *testing.T, model string) *importFixture {
	t.Helper()
	f := &importFixture{reports: make(chan string, 10)}
	a := onboardingApp(t, "claude", func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/status":
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
			return true
		case "/api/install/catalog":
			f.catalogs.Add(1)
			if model == "claude-sonnet-5" {
				return false
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": DesktopCatalogPayload{Enabled: true, Tier: "balanced", DefaultModel: model, Models: []DesktopCatalogModel{{ID: model}}}})
			return true
		case "/api/install/claim":
			f.claims.Add(1)
		case "/api/install/progress":
			var msg struct{ Status, Error string }
			_ = json.NewDecoder(r.Body).Decode(&msg)
			if msg.Status != "running" {
				f.reports <- msg.Status + msg.Error
			}
			w.Write([]byte(`{"success":true}`))
			return true
		}
		return false
	})
	f.app = a
	a.env.GOOS = "windows"
	a.env.SyncGUIModels = nil
	a.env.guiRunning = func(string) bool { return f.running.Load() }
	a.env.ToolSnapshot = func() []ToolStatus {
		return []ToolStatus{{Agent: "claude", GUIAvailable: true, GUIInstalled: true, GUIInspected: true, CLIInstalled: true, Inspected: true}}
	}
	a.env.watchClaudePicker = true
	a.env.LaunchGUI = func(agent, secret, origin string) error {
		if agent != "claude" || secret != fakeKey || offlineClaudeDesktopModel(origin, secret) != model {
			return errors.New("wrong launch identity or menu")
		}
		f.launches.Add(1)
		return nil
	}
	t.Cleanup(func() {
		a.mu.Lock()
		a.cancelPickerLocked()
		a.mu.Unlock()
	})
	return f
}
func (f *importFixture) act(t *testing.T, r DesktopRequest) View {
	t.Helper()
	if err := f.app.DesktopAction(r); err != nil {
		t.Fatal(err)
	}
	return f.app.getView()
}
func (f *importFixture) reported(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-f.reports:
		if got != want {
			t.Fatalf("reported %q, want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no terminal report")
	}
}

func TestClaudeImportVerifiesBeforeSuccess(t *testing.T) {
	f := newImportFixture(t)
	_, third := guiConfigDirs()
	path := filepath.Join(third, "logs", "main.log")
	putClaudeFixture(t, path, pickerStart+pickerOK)
	v := f.act(t, claudeTicket)
	if f.launches.Load() != 1 || v.NoticeTone != "info" || !strings.Contains(v.Notice, "核对") {
		t.Fatalf("not checking the new launch: %s", v.Notice)
	}
	f.act(t, claudeTicket)
	if f.launches.Load() != 1 || f.claims.Load() != 1 {
		t.Fatal("duplicate activation")
	}
	select {
	case got := <-f.reports:
		t.Fatalf("premature terminal report %q", got)
	case <-time.After(100 * time.Millisecond):
	}
	putClaudeFixture(t, path, pickerStart+pickerOK+pickerStart+strings.Replace(pickerOK, "37", "1", 1))
	f.reported(t, "done")
	if v = f.app.getView(); v.NoticeTone != "success" || !strings.Contains(v.Notice, "1 款") {
		t.Fatal(v.Notice)
	}
}
func TestClaudeImportProtectsRunningDesktop(t *testing.T) {
	f := newImportFixture(t)
	f.running.Store(true)
	v := f.act(t, claudeTicket)
	if v.Screen != "confirm" || v.Action != "connect" || f.claims.Load() != 0 || !strings.Contains(v.Line, "退出") {
		t.Fatal("credential rotated while Claude was open")
	}
	b, _ := json.Marshal(f.app.DesktopState())
	if strings.Contains(string(b), claudeTicket.Ticket) {
		t.Fatal("ticket exposed to renderer")
	}
	resume := DesktopRequest{Agent: "claude", Action: "connect", Confirm: true}
	f.act(t, resume)
	if f.claims.Load() != 0 {
		t.Fatal("confirmation bypassed running check")
	}
	f.running.Store(false)
	f.act(t, resume)
	if f.claims.Load() != 1 || f.launches.Load() != 1 {
		t.Fatal("did not resume the original import")
	}
}

func TestClaudeImportUnreadableAndCancelled(t *testing.T) {
	f := newImportFixture(t)
	p := desktopGUIFiles()[0]
	putClaudeFixture(t, p, "{")
	v := f.act(t, claudeTicket)
	if f.claims.Load() != 0 || f.launches.Load() != 0 || v.Action != "connect" {
		t.Fatal("claim before checking invalid desktop config")
	}
	requireClaudeFile(t, p, "{")
	f.act(t, DesktopRequest{Action: "home"})
	putClaudeFixture(t, p, "{}")
	_ = f.app.DesktopAction(DesktopRequest{Action: "connect", Agent: "claude", Confirm: true})
	if f.claims.Load() != 0 {
		t.Fatal("cancelled challenge replayed")
	}
}

func TestClaudeImportRejectsBrokenCLIConfigBeforeClaim(t *testing.T) {
	for name, raw := range map[string]string{"broken": "{", "array": "[]", "env": `{"env": "invalid"}`} {
		t.Run(name, func(t *testing.T) {
			f := newImportFixture(t)
			path := paths().ClaudeSettings()
			putClaudeFixture(t, path, raw)
			v := f.act(t, claudeTicket)
			if f.claims.Load() != 0 || v.Action != "connect" || !strings.Contains(v.Line, "settings.json") {
				t.Fatalf("replaced the connection before validating local settings, claims=%d", f.claims.Load())
			}
			requireClaudeFile(t, path, raw)
			putClaudeFixture(t, path, "{}")
			f.act(t, DesktopRequest{Action: "connect", Agent: "claude", Confirm: true})
			if f.claims.Load() != 1 || f.launches.Load() != 1 {
				t.Fatal("did not resume import after local repair")
			}
		})
	}
}

func TestClaudeImportUnknownDesktopStatusKeepsConnection(t *testing.T) {
	for _, cached := range []bool{false, true} {
		f := newImportFixture(t)
		f.app.env.ToolSnapshot = func() []ToolStatus {
			return []ToolStatus{{Agent: "claude", GUIAvailable: true, GUIInspected: cached, GUIProbeFailed: cached, CLIInstalled: true}}
		}
		if v := f.act(t, claudeTicket); v.Action != "connect" || f.claims.Load() != 0 || !strings.Contains(v.Line, "安装状态") {
			t.Fatal("an inconclusive Windows probe was treated as a CLI-only installation", cached)
		}
	}
}

func TestClaudeImportFailedLaunchProbeIsNotMissingApp(t *testing.T) {
	f := newImportFixture(t)
	manager := &toolManager{goos: "windows"}
	manager.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 10*time.Second || agent != "claude" {
			t.Error("cold Windows launch did not use full inspection budget")
		}
		return guiInfo{}, errors.New("private path")
	}
	f.app.env.LaunchGUI = manager.launchGUI
	v := f.act(t, claudeTicket)
	f.reported(t, "failedCLIENT_NOT_RELOADED")
	if v.Action != "launch-gui" || v.Line != errGUIProbe.Error() {
		t.Fatal("probe failure did not offer a local retry", v.Line)
	}
}

func TestClaudeImportFailureKeepsManualRetry(t *testing.T) {
	f := newImportFixture(t)
	start := f.app.env.LaunchGUI
	f.app.env.LaunchGUI = func(string, string, string) error { return errors.New("private details") }
	v := f.act(t, claudeTicket)
	if v.Action != "launch-gui" || strings.Contains(v.Line, "private") || v.Screen == "home" {
		t.Fatalf("no safe recovery: %+v", v)
	}
	f.reported(t, "failedCLIENT_NOT_RELOADED")
	f.app.env.LaunchGUI = start
	f.act(t, DesktopRequest{Agent: "claude", Action: v.Action})
	if f.launches.Load() != 1 || f.claims.Load() != 1 {
		t.Fatal("retry did not reuse the imported credential")
	}
}

func TestClaudeImportRequiresProfileAndOpusConfirmation(t *testing.T) {
	f := importWithModel(t, "claude-opus-5-5")
	original := `{"deploymentMode":"1p","keep":42}`
	p := desktopGUIFiles()[0]
	putClaudeFixture(t, p, original)
	v := f.act(t, claudeTicket)
	if v.guiSwitch == nil || v.Action != "launch-gui" || f.launches.Load() != 0 {
		t.Fatalf("missing switch prompt: %s", v.Line)
	}
	requireClaudeFile(t, p, original)
	if c := f.app.DesktopState().Catalogs["claude"]; c == nil || c.GUIModelIssue != "switch" {
		t.Fatal("missing switch reason")
	}
	approve := DesktopRequest{Agent: "claude", Action: "launch-gui", Confirm: true}
	v = f.act(t, approve)
	if v.Screen != "confirm" || v.Note != "claude-opus-5-5" || f.launches.Load() != 0 {
		t.Fatal("did not preserve separate price approval", v.Line)
	}
	v = f.act(t, approve)
	if f.claims.Load() != 1 || f.launches.Load() != 1 || v.ClaudeLaunch != "checking" {
		t.Fatal("missing confirmed launch", v.Line)
	}
	if c := f.app.DesktopState().Catalogs["claude"]; c == nil || c.GUIModelIssue != "" || c.GUIModelPending || !c.GUIModelSynced {
		t.Fatal("stale reason after recovery")
	}
	if err := restoreDesktopGUI(); err != nil {
		t.Fatal(err)
	}
	requireClaudeFile(t, p, original)
}

func TestClaudeImportResyncAfterLateStart(t *testing.T) {
	f := newImportFixture(t)
	write := f.app.env.Write
	f.app.env.Write = func(agent, origin, key string) error {
		f.running.Store(true)
		return write(agent, origin, key)
	}
	v := f.act(t, claudeTicket)
	f.reported(t, "failedCLIENT_NOT_RELOADED")
	if f.launches.Load() != 0 || v.NoticeTone != "warning" || loadModelPrefs().ClaudeGUIIssue != "running" {
		t.Fatal("missed late process conflict", v.Notice)
	}
	f.act(t, DesktopRequest{Action: "catalog-load", Agent: "claude"})
	if c := f.app.DesktopState().Catalogs["claude"]; c == nil || c.GUIModelIssue != "running" || !c.GUIModelPending {
		t.Fatal("lost reason after refresh")
	}
	f.running.Store(false)
	f.act(t, DesktopRequest{Action: "launch-gui", Agent: "claude"})
	if f.claims.Load() != 1 || f.launches.Load() != 1 || loadModelPrefs().ClaudeGUIPending {
		t.Fatal("did not recover locally")
	}
}

func TestClaudeImportRejectedPickerIsNotSuccess(t *testing.T) {
	f := newImportFixture(t)
	_, third := guiConfigDirs()
	path := filepath.Join(third, "logs", "main.log")
	f.act(t, claudeTicket)
	putClaudeFixture(t, path, pickerStart+strings.Replace(pickerOK, "37", "1", 1)+"[custom-3p] Credentials read failed: private-value\n")
	f.reported(t, "failedCLIENT_NOT_RELOADED")
	if v := f.app.getView(); v.ClaudeLaunch != "failed" || v.NoticeTone != "warning" || strings.Contains(v.Notice, "private-value") {
		t.Fatal("wrong activation status", v.Notice)
	}
}

func TestClaudeImportDoesNotChangeOtherWorkflows(t *testing.T) {
	for _, mode := range []string{"mac", "cli-only", "repair", "refresh"} {
		t.Run(mode, func(t *testing.T) {
			f := newImportFixture(t)
			switch mode {
			case "mac":
				f.app.env.GOOS = "darwin"
			case "cli-only":
				f.app.env.ToolSnapshot = func() []ToolStatus {
					return []ToolStatus{{Agent: "claude", GUIInspected: true, GUIAvailable: true, CLIInstalled: true, Inspected: true}}
				}
			case "repair", "refresh":
				if err := f.app.env.Write("claude", f.app.origin, fakeKey); err != nil {
					t.Fatal(err)
				}
				f.act(t, DesktopRequest{Action: mode, Agent: "claude"})
				if f.launches.Load() != 0 || f.claims.Load() != 0 {
					t.Fatal("unexpected launch/claim", mode)
				}
				return
			}
			f.act(t, claudeTicket)
			f.reported(t, "done")
			if f.launches.Load() != 0 {
				t.Fatal("unexpected activation", mode)
			}
		})
	}
}

func TestClaudeImportColdInstallation(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		name := "completed"
		if cancel {
			name = "cancelled"
		}
		t.Run(name, func(t *testing.T) {
			f := newImportFixture(t)
			var cli, gui atomic.Bool
			f.app.env.FindCLI = func(agent string) bool { return agent == "claude" && cli.Load() }
			f.app.env.ToolSnapshot = func() []ToolStatus {
				return []ToolStatus{{Agent: "claude", GUIInspected: true, GUIAvailable: true, GUIInstalled: gui.Load(), CLIInstalled: cli.Load(), Inspected: true}}
			}
			f.app.env.InstallDesktop = func(ctx context.Context, agent, component string, _ func(string)) error {
				if agent != "claude" {
					return errors.New("unexpected agent")
				}
				switch component {
				case "cli":
					cli.Store(true)
				case "gui":
					if cancel {
						return context.Canceled
					}
					gui.Store(true)
				default:
					return errors.New("unexpected installer")
				}
				return nil
			}
			pipe := startRuntimePipe(t, f.app)
			pipe.send(t, `{"id":"import","action":"connect-ticket","agent":"claude","ticket":"goodticket123"}`)
			if reply := pipe.receive(t, "import"); reply.Error != "" {
				t.Fatal(reply.Error)
			}
			if cancel {
				f.reported(t, "failedCLIENT_NOT_RELOADED")
				if f.launches.Load() != 0 {
					t.Fatal("cancelled installation launched")
				}
			} else {
				deadline := time.After(4 * time.Second)
				for {
					select {
					case reply := <-pipe.replies:
						if reply.State != nil && reply.State.View.ClaudeLaunch == "checking" {
							if !gui.Load() || f.launches.Load() != 1 || f.claims.Load() != 1 || f.catalogs.Load() != 1 {
								t.Fatal("launch before installation, redundant catalog fetch or duplicate activation", f.catalogs.Load())
							}
							return
						}
					case <-deadline:
						t.Fatal("no launch after installation", f.app.getView().Notice)
					}
				}
			}
		})
	}
}

func TestClaudeImportNoLogDoesNotProveReadiness(t *testing.T) {
	for _, running := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			app := newApp(Env{guiRunning: func(string) bool { return running }, Configured: func(string, string) (string, bool) { return fakeKey, true }})
			flow := &claudeImport{scope: desktopCredentialScope(app.origin, fakeKey)}
			app.beginClaudePickerWatch(&claudePickerWatch{stop: make(chan struct{}), imported: flow})
			time.Sleep(16 * time.Second)
			v := app.getView()
			if running && v.ClaudeLaunch != "unknown" {
				t.Fatal("claimed readiness with only a process", v.Notice)
			}
			if !running && (v.ClaudeLaunch != "failed" || !strings.Contains(v.Notice, "进程")) {
				t.Fatal("unexpected status for silent activation failure", v.Notice)
			}
		})
	}
}

func TestClaudeImportStaleContinuationCannotSwitchUsers(t *testing.T) {
	f := newImportFixture(t)
	a := f.app
	old := "previous-connection"
	a.env.Configured = func(agent, _ string) (string, bool) { return old, agent == "claude" }
	a.env.Running = func(agent string) bool { return agent == "claude" }
	if v := f.act(t, claudeTicket); v.Action != "connect" || f.claims.Load() != 0 {
		t.Fatal("changed connection during a live session")
	}
	old = "different-user"
	a.env.Running = func(string) bool { return false }
	if err := a.DesktopAction(DesktopRequest{Action: "connect", Agent: "claude", Confirm: true}); err == nil || f.claims.Load() != 0 {
		t.Fatal("stale confirmation replaced the new account")
	}
	op := &desktopInstallation{done: make(chan struct{}), state: InstallTask{Agent: "claude", Component: "gui"}}
	close(op.done)
	a.installations = map[string]*desktopInstallation{"claude": op}
	flow := &claudeImport{installed: op.done, scope: desktopCredentialScope(a.origin, "previous-connection")}
	a.setView(View{Screen: "home", Agent: "claude", claudeImport: flow})
	a.resumeClaudeInstall(flow)
	if f.launches.Load() != 0 || a.getView().Action == "launch-gui" {
		t.Fatal("tried to open the wrong connection")
	}
	a.setView(View{Screen: "confirm", Agent: "codex", Line: "keep"})
	a.resumeClaudeInstall(flow)
	if v := a.getView(); v.Line != "keep" {
		t.Fatal("late installation took over unrelated confirmation")
	}
}
