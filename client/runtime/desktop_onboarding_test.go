package clientruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Use an isolated home and the real native model writers. The initial credential
// hook is local, so Windows tests never run the PowerShell user installer.
func onboardingApp(t *testing.T, agent string, extra func(http.ResponseWriter, *http.Request) bool) *App {
	t.Helper()
	base := (&fakeGW{models: 200}).handler()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if extra(w, r) {
			return
		}
		switch r.URL.Path {
		case "/api/install/client/token", "/api/install/claim", "/api/install/progress", "/api/install/balance", "/v1/models":
			base.ServeHTTP(w, r)
		case "/api/install/catalog":
			if r.Header.Get("Authorization") != "Bearer "+fakeKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			model := "gpt-6.3-astra"
			if agent == "claude" {
				model = "claude-sonnet-5"
			}
			_, _ = fmt.Fprintf(w, `{"success":true,"data":{"enabled":true,"tier":"balanced","default_model":"%s","models":[{"id":"%s"}]}}`, model, model)
		default:
			t.Errorf("unexpected onboarding request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gw.Close)
	oldOrigin := TestOrigin
	TestOrigin = gw.URL
	t.Cleanup(func() { TestOrigin = oldOrigin })
	a, _ := testDesktopApp(t, gw)
	var connected atomic.Bool
	a.env.Write = func(name, origin, secret string) error {
		if name != agent || origin != gw.URL || secret != fakeKey {
			return errExpired
		}
		connected.Store(true)
		return nil
	}
	a.env.Configured = func(name, origin string) (string, bool) {
		if name == agent && origin == gw.URL && connected.Load() {
			return fakeKey, true
		}
		return "", false
	}
	return a
}

func TestDesktopOnboardingDoesNotWaitForProgress(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var reports atomic.Int32
	a := onboardingApp(t, "codex", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/install/progress" {
			return false
		}
		var step struct {
			Status string
			Beat   int
		}
		if json.NewDecoder(r.Body).Decode(&step) != nil || step.Status != "done" || step.Beat != 5 {
			t.Errorf("unexpected fast path report %+v", step)
		}
		if reports.Add(1) == 1 {
			close(started)
		}
		<-release
		return true
	})
	defer close(release)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := a.DesktopAction(DesktopRequest{Action: "connect-ticket", Agent: "codex", Ticket: "goodticket123"}); err != nil {
			t.Error(err)
		}
	}()
	waitDesktopRead(t, started)
	waitDesktopRead(t, done)
	if reports.Load() != 1 || a.getView().Screen != "home" || configuredCodexModel() != "gpt-6.3-astra" {
		t.Fatal("the model must be ready before the progress receipt")
	}
}

func TestDesktopOnboardingRetriesCancelledCLIAndConnectsFromAuth(t *testing.T) {
	for _, agent := range []string{"codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			var issued, claimed, checked, fetched atomic.Int32
			a := onboardingApp(t, agent, func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/api/install/client/token":
					issued.Add(1)
				case "/api/install/claim":
					claimed.Add(1)
				case "/v1/models":
					checked.Add(1)
				case "/api/install/catalog":
					fetched.Add(1)
				}
				return false
			})
			installed, attempts := false, 0
			a.env.FindCLI = func(name string) bool { return name == agent && installed }
			var opened string
			a.env.Web = "https://site.invalid"
			a.env.Open = func(url string) error { opened = url; return nil }
			if err := a.DesktopAction(DesktopRequest{Action: "switch-account", Agent: agent}); err != nil {
				t.Fatal(err)
			}
			if opened != a.env.Web+"/download?agent="+agent+"&continue=1" || claimed.Load() != 0 || issued.Load() != 0 {
				t.Fatal("first connection must take the chosen assistant to web authorization")
			}
			a.env.InstallDesktop = func(ctx context.Context, name, component string, progress func(string)) error {
				if name != agent || component != "cli" {
					t.Fatalf("unexpected installer %s/%s", name, component)
				}
				attempts++
				if attempts == 1 {
					a.cancelDesktopInstall(name)
					return ctx.Err()
				}
				installed = true
				return nil
			}
			if err := a.DesktopAction(DesktopRequest{Action: "connect-ticket", Agent: agent, Ticket: "goodticket123"}); err != nil {
				t.Fatal(err)
			}
			if !a.hasClientAuth() || checked.Load() != 0 || fetched.Load() != 0 {
				t.Fatal("cancelled setup must keep account authorization without probing a missing CLI")
			}
			if err := a.DesktopAction(DesktopRequest{Action: "connect", Agent: agent}); err != nil {
				t.Fatal(err)
			}
			if !installed || attempts != 2 || issued.Load() != 1 || claimed.Load() != 2 || checked.Load() != 1 || fetched.Load() != 1 {
				t.Fatalf("duplicate or skipped setup steps: attempts=%d issue=%d claim=%d check=%d catalog=%d", attempts, issued.Load(), claimed.Load(), checked.Load(), fetched.Load())
			}
			cat := a.DesktopState().Catalogs[agent]
			if cat == nil || !cat.Enabled || cat.ActiveModel == "" {
				t.Fatal("authorized setup did not select a model")
			}
			file := paths().CodexConfig()
			if agent == "claude" {
				file = paths().ClaudeSettings()
			}
			cfg, err := os.ReadFile(file)
			if err != nil || !strings.Contains(string(cfg), cat.DefaultModel) {
				t.Fatalf("default model was not installed for %s", agent)
			}
		})
	}
}

func TestDesktopOnboardingCatalogFailureIsNotSuccess(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusOK, http.StatusNotFound} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			reported := make(chan string, 4)
			a := onboardingApp(t, "codex", func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/api/install/catalog":
					w.WriteHeader(code)
					_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":false,"models":[]}}`)
					return true
				case "/api/install/progress":
					var step struct{ Status string }
					_ = json.NewDecoder(r.Body).Decode(&step)
					reported <- step.Status
					return true
				}
				return false
			})
			if err := a.DesktopAction(DesktopRequest{Action: "connect-ticket", Agent: "codex", Ticket: "goodticket123"}); err != nil {
				t.Fatal(err)
			}
			if msg := a.getView().Notice; msg == "" || strings.Contains(msg, "可以打开使用") {
				t.Fatalf("misleading notice %q", msg)
			}
			if code == http.StatusUnauthorized {
				for _, st := range a.DesktopState().Statuses {
					if st.Agent == "codex" && (st.State != "expired" || st.Action != "connect") {
						t.Fatalf("catalog denial overridden by balance check: %+v", st)
					}
				}
			}
			select {
			case status := <-reported:
				if status != "failed" {
					t.Fatalf("web reported %q for unusable catalog", status)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("missing failure status")
			}
		})
	}
}

func TestDesktopOnboardingRequiresChoiceForUnsupportedSavedModel(t *testing.T) {
	reported := make(chan string, 4)
	a := onboardingApp(t, "codex", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/install/progress" {
			return false
		}
		var step struct{ Status string }
		_ = json.NewDecoder(r.Body).Decode(&step)
		reported <- step.Status
		return true
	})
	const saved = "glm-5.3-flashx"
	if err := saveModelPrefs(modelPrefs{CodexModel: saved}); err != nil {
		t.Fatal(err)
	}
	if err := a.DesktopAction(DesktopRequest{Action: "connect-ticket", Agent: "codex", Ticket: "goodticket123"}); err != nil {
		t.Fatal(err)
	}
	if loadModelPrefs().CodexModel != saved || !strings.Contains(a.getView().Notice, "选择替代模型") {
		t.Fatal("unsupported model must wait for the user's choice")
	}
	select {
	case status := <-reported:
		if status != "failed" {
			t.Fatalf("web reported %q while a model choice is pending", status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing failure status")
	}
}
