package clientruntime

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestUncertainClaimReturnsToWebAndNeverReplaysTicket(t *testing.T) {
	var claims atomic.Int32
	a := onboardingApp(t, "codex", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/install/claim" {
			return false
		}
		claims.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		return true
	})
	req := DesktopRequest{Agent: "codex", Action: "connect-ticket", Ticket: "goodticket123"}
	for range 2 {
		if err := a.DesktopAction(req); err != nil {
			t.Fatal(err)
		}
	}
	if got := a.getView(); got.Action != "switch-account" || claims.Load() != 1 {
		t.Fatalf("action %s claims=%d", got.Action, claims.Load())
	}
}

func TestRetryWriteNeverClaimsOrInstallsAgain(t *testing.T) {
	for _, change := range []string{"retry", "file", "credential", "client", "dismiss", "bad-proof", "old-dialog"} {
		t.Run(change, func(t *testing.T) {
			var claims, writes, probes atomic.Int32
			a := onboardingApp(t, "codex", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/v1/models" {
					probes.Add(1)
				}
				if r.URL.Path == "/api/install/claim" {
					claims.Add(1)
				}
				return false
			})
			write := a.env.Write
			a.env.Write = func(agent, origin, secret string) error {
				if writes.Add(1) == 1 {
					return os.ErrPermission
				}
				return write(agent, origin, secret)
			}
			if err := a.DesktopAction(DesktopRequest{Action: "connect-ticket", Ticket: "goodticket123", Agent: "codex"}); err != nil {
				t.Fatal(err)
			}
			view := a.getView()
			if view.Action != "resume-write" || view.ResumeID == "" {
				t.Fatalf("retry action %q", view.Action)
			}
			req := DesktopRequest{Action: view.Action, Agent: view.Agent, Confirm: true, Approval: view.ResumeID}
			switch change {
			case "file":
				p := paths().CodexConfig()
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("model='manual'\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "credential":
				a.env.Configured = func(string, string) (string, bool) { return "other-account", true }
			case "client":
				if err := a.saveClientAuth("changed"); err != nil {
					t.Fatal(err)
				}
			case "dismiss":
				a.setView(View{Screen: "home"})
			case "bad-proof":
				req.Approval = "bad"
			case "old-dialog":
				a.mu.Lock()
				a.current = session{}
				a.mu.Unlock()
			}
			before := probes.Load()
			err := a.DesktopAction(req)
			if change == "retry" {
				if err != nil || writes.Load() != 2 || a.getView().Screen != "home" || a.configuredDesktopSecret("codex") != fakeKey {
					t.Fatalf("resume failed: %v, writes %d", err, writes.Load())
				}
				if a.DesktopAction(req) == nil || writes.Load() != 2 {
					t.Fatal("consumed retry was replayed")
				}
			} else if probes.Load() != before {
				t.Fatal("contacted an obsolete endpoint on a stale retry")
			} else if err == nil || writes.Load() != 1 {
				t.Fatalf("stale retry accepted: %v writes=%d", err, writes.Load())
			}
			if claims.Load() != 1 {
				t.Fatal("claimed more than once")
			}
		})
	}
}

func TestMalformedNewAuthCannotReusePreviousLogin(t *testing.T) {
	a := onboardingApp(t, "codex", func(http.ResponseWriter, *http.Request) bool { return false })
	if err := a.saveClientAuth("old"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(a.saveClientAuth("  "), errAuthWrite) || a.hasClientAuth() || NewDesktop(a.env, "test").hasClientAuth() {
		t.Fatal("malformed replacement kept previous authorization")
	}
}

func TestDesktopMissingAuthDirectoryCannotReviveOldLogin(t *testing.T) {
	for _, reason := range []string{"invalid-replacement", "sign-out"} {
		t.Run(reason, func(t *testing.T) {
			a := onboardingApp(t, "codex", func(http.ResponseWriter, *http.Request) bool { return false })
			if err := a.saveClientAuth("previous"); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Dir(clientAuthPath(a.origin))
			if err := os.Rename(dir, dir+"-unavailable"); err != nil {
				t.Fatal(err)
			}
			// A missing path and a successful deletion are indistinguishable
			// to an idempotent remove. Model both without OS-specific errors.
			if reason == "invalid-replacement" {
				if !errors.Is(a.saveClientAuth(" "), errAuthWrite) {
					t.Fatal("malformed login accepted")
				}
			} else if err := a.clearClientAuth(); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(dir+"-unavailable", dir); err != nil {
				t.Fatal(err)
			}
			restarted := NewDesktop(a.env, "test")
			if a.hasClientAuth() || restarted.hasClientAuth() {
				t.Fatal("a temporary missing directory resurrected the previous login")
			}
			if err := restarted.saveClientAuth("new-login"); err != nil {
				t.Fatal(err)
			}
			if NewDesktop(a.env, "test").clientAuth() != "new-login" {
				t.Fatal("a fresh authorization did not replace the previous login")
			}
		})
	}
}

func TestClaimWithoutLoginOnlyKeepsAuthorizationForOwnTicket(t *testing.T) {
	for _, tc := range []struct {
		name, action, authField string
		keepLogin, connected    bool
	}{
		{"own-ticket", "connect", "", true, true},
		{"web-ticket", "connect-ticket", "", false, true},
		{"web-empty", "connect-ticket", `,"client_auth":""`, false, true},
		{"invalid-header", "connect-ticket", `,"client_auth":"new\r\nsecond"`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := onboardingApp(t, "codex", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/install/claim" {
					return false
				}
				_, _ = w.Write([]byte(`{"success":true,"data":{"key":"` + fakeKey + `"` + tc.authField + `}}`))
				return true
			})
			if err := a.saveClientAuth(fakeClientAuth); err != nil {
				t.Fatal(err)
			}
			if err := a.DesktopAction(DesktopRequest{Action: tc.action, Agent: "codex", Ticket: "goodticket123"}); err != nil {
				t.Fatal(err)
			}
			if a.hasClientAuth() != tc.keepLogin || NewDesktop(a.env, "test").hasClientAuth() != tc.keepLogin {
				t.Fatal("unexpected login after claim or restart")
			}
			if (a.configuredDesktopSecret("codex") != "") != tc.connected {
				t.Fatal("unexpected configuration change")
			}
		})
	}
}

func TestLoginNeverRemovesUnexpectedMarkerDirectory(t *testing.T) {
	a := onboardingApp(t, "codex", func(http.ResponseWriter, *http.Request) bool { return false })
	marker := clientAuthBlockedPath(a.origin)
	if err := os.MkdirAll(marker, 0700); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(a.saveClientAuth("new-login"), errAuthWrite) || a.hasClientAuth() {
		t.Fatal("accepted login despite an unexpected blocking directory")
	}
	if st, err := os.Stat(marker); err != nil || !st.IsDir() {
		t.Fatal("removed another directory")
	}
}
