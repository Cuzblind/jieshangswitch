package clientruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestInstallCompletionHonorsCancellationAndOriginalConnection(t *testing.T) {
	for _, mode := range []string{"cancel", "different-account", "replaced-session", "install-only", "active"} {
		t.Run(mode, func(t *testing.T) {
			var requests atomic.Int32
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/install/catalog" {
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
				requests.Add(1)
				w.Write([]byte(`{"success":true,"data":{"enabled":true,"tier":"balanced","default_model":"claude-sonnet","models":[{"id":"claude-sonnet"}]}}`))
			}))
			defer gw.Close()
			a, _ := testDesktopApp(t, gw)
			var current atomic.Value
			current.Store(fakeKey)
			if mode == "install-only" {
				current.Store("")
			}
			a.env.Configured = func(agent, origin string) (string, bool) {
				k := current.Load().(string)
				if agent == "claude" && k != "" {
					return k, true
				}
				return "", false
			}
			started, release := make(chan struct{}), make(chan struct{})
			a.env.InstallDesktop = func(context.Context, string, string, func(string)) error {
				close(started)
				<-release
				return nil // native installer ignored cancel
			}
			if err := a.startDesktopInstall("claude", "gui"); err != nil {
				t.Fatal(err)
			}
			waitDesktopRead(t, started)
			a.installMu.Lock()
			op := a.installations["claude"]
			a.installMu.Unlock()
			switch mode {
			case "cancel":
				a.cancelDesktopInstall("claude")
			case "different-account":
				current.Store("another-local-key")
			case "install-only":
				current.Store(fakeKey)
			case "replaced-session":
				a.invalidateConnectionData()
			}
			close(release)
			waitDesktopRead(t, op.done)
			if mode == "active" {
				if requests.Load() != 1 {
					t.Fatalf("healthy install skipped synchronization: %+v", op.state)
				}
				return
			}
			if requests.Load() != 0 {
				t.Fatal("stale installation requested a catalog and could replace the new configuration")
			}
			if mode == "cancel" && !op.state.Cancelled {
				t.Fatal("cancelled install marked successful")
			}
		})
	}
}

func TestClaudeImportVerificationSurvivesUnrelatedAction(t *testing.T) {
	f := newImportFixture(t)
	f.act(t, claudeTicket)
	f.app.setView(View{Screen: "home", Agent: "codex", Notice: "other action"})
	_, third := guiConfigDirs()
	putClaudeFixture(t, filepath.Join(third, "logs", "main.log"), pickerStart+strings.Replace(pickerOK, "37", "1", 1))
	f.reported(t, "done")
	if v := f.app.getView(); v.Notice != "other action" {
		t.Fatal("late launch stole the user's screen")
	}
}

func TestClaudeImportDuplicateOpenDoesNotCancelVerification(t *testing.T) {
	f := newImportFixture(t)
	f.act(t, claudeTicket)
	f.act(t, DesktopRequest{Action: "launch-gui", Agent: "claude"})
	if f.launches.Load() != 1 {
		t.Fatal("re-opened the application while waiting for the model menu")
	}
	_, third := guiConfigDirs()
	putClaudeFixture(t, filepath.Join(third, "logs", "main.log"), pickerStart+strings.Replace(pickerOK, "37", "1", 1))
	f.reported(t, "done")
}

func TestClaudeImportInstallContinuationIsConsumedBeforePricePrompt(t *testing.T) {
	f := importWithModel(t, "claude-opus-5-5")
	var gui atomic.Bool
	f.app.env.ToolSnapshot = func() []ToolStatus {
		return []ToolStatus{{Agent: "claude", GUIAvailable: true, GUIInspected: true, GUIInstalled: gui.Load()}}
	}
	var cli atomic.Bool
	f.app.env.FindCLI = func(string) bool { return cli.Load() }
	f.app.env.InstallDesktop = func(ctx context.Context, agent, component string, progress func(string)) error {
		if component == "cli" {
			cli.Store(true)
		}
		if component == "gui" {
			gui.Store(true)
		}
		return nil
	}
	wait := f.act(t, claudeTicket).claudeImport
	if wait == nil || wait.installed == nil {
		t.Fatal("missing installation continuation")
	}
	waitDesktopRead(t, wait.installed)
	f.app.resumeClaudeInstall(wait)
	v := f.app.getView()
	if v.Screen != "confirm" || v.Note != "claude-opus-5-5" || v.claudeImport == nil || v.claudeImport.installed != nil {
		t.Fatal("a closed installation channel can repeatedly reopen the price prompt")
	}
	f.app.resumeClaudeInstall(wait)
	if f.app.getView().claudeImport != v.claudeImport || f.launches.Load() != 0 {
		t.Fatal("replayed completed installation")
	}
	f.act(t, DesktopRequest{Agent: "claude", Action: "launch-gui", Confirm: true})
	if f.launches.Load() != 1 || f.claims.Load() != 1 {
		t.Fatal("expected one approved launch")
	}
}

func TestClaudeImportDismissedInstallReportsStop(t *testing.T) {
	f := newImportFixture(t)
	pending := &claudeImport{ticket: claudeTicket.Ticket, installed: make(chan struct{})}
	f.app.setView(View{Screen: "home", Agent: "claude", claudeImport: pending})
	f.app.setLaunchNotice(View{Screen: "home", Agent: "codex", Notice: "Codex"})
	if f.app.getView().claudeImport != pending {
		t.Fatal("unrelated launch dropped the pending installation")
	}
	f.act(t, DesktopRequest{Action: "home"})
	f.reported(t, "failedCLIENT_NOT_RELOADED")
	f.app.resumeClaudeInstall(pending)
	if f.launches.Load() != 0 {
		t.Fatal("dismissed task launched")
	}
}

func TestClaudeCLICancelDuringFinalCheckStopsImport(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.InstallDesktop = func(context.Context, string, string, func(string)) error { return nil }
	a.env.FindCLI = func(string) bool { return true }
	a.env.Configured = func(agent, origin string) (string, bool) {
		a.cancelDesktopInstall(agent)
		return "", false
	}
	if err := a.installDesktopComponent("claude", "cli"); err != context.Canceled {
		t.Fatal("the import would continue writing configuration after the user cancelled", err)
	}
}
