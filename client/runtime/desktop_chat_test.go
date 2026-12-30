package clientruntime

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Lower-level transport tests exercise catalog validation and POST semantics
// independently of desktop confirmation. Only the desktop action can accept a
// confirmation from the renderer.
func (a *App) testChat(agent string) (string, time.Duration, error) {
	r := a.beginDesktopRead(a.reserveDesktopRead(agent, false), "")
	model, err := a.prepareChatModel(r)
	if err != nil {
		return "", 0, err
	}
	return a.sendChatProbe(agent, r.secret, model)
}

func TestChatApprovalBindsOneSendToCurrentPayerAndModel(t *testing.T) {
	for _, change := range []string{"credential", "team", "tier", "model", "catalog-agent", "other-assistant", "unconfirmed", "disabled", "forbidden", "outage", "replay"} {
		t.Run(change, func(t *testing.T) {
			var changed atomic.Bool
			var sends atomic.Int32
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tier, team, model := "balanced", 1, "current"
				if changed.Load() {
					switch change {
					case "team":
						team = 2
					case "tier":
						tier = "stable"
					case "model":
						model = "new"
					}
				}
				switch r.URL.Path {
				case "/api/install/balance":
					data := map[string]any{"tier": tier, "account_label": "m***@example.com", "balance_cny": "10",
						"workspace": map[string]any{"kind": "team", "label": "设计组", "team_id": team}}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
				case "/api/install/catalog":
					if changed.Load() && change == "forbidden" {
						w.WriteHeader(403)
						return
					}
					if changed.Load() && change == "outage" {
						w.WriteHeader(503)
						return
					}
					data := map[string]any{"tier": tier, "enabled": !(changed.Load() && change == "disabled"), "default_model": model, "models": []map[string]string{{"id": model}}}
					if changed.Load() && change == "catalog-agent" {
						data["agent"] = "claude_code"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
				case "/v1/responses", "/v1/messages":
					sends.Add(1)
					if change != "replay" || r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer "+fakeKey {
						t.Error("unapproved paid request")
					}
					io.WriteString(w, `{"output_text":"OK"}`)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			}))
			defer gw.Close()
			a, _ := testDesktopApp(t, gw)
			a.env.FindCLI = func(string) bool { return true }
			a.env.Configured = func(agent, _ string) (string, bool) {
				if change == "credential" && changed.Load() {
					return "other-connection", true
				}
				return fakeKey, true
			}
			a.refreshStatus(true)
			if err := a.loadDesktopCatalog("codex", fakeKey, false); err != nil {
				t.Fatal(err)
			}
			approval := a.DesktopState().Statuses[1].TestProof
			if approval == "" || strings.Contains(approval, fakeKey) {
				t.Fatal("missing or unsafe proof")
			}
			req := DesktopRequest{Action: "test-chat", Agent: "codex", Confirm: change != "unconfirmed", Approval: approval}
			if change == "other-assistant" {
				req.Agent = "claude"
			}
			changed.Store(true)
			err := a.DesktopAction(req)
			if change == "replay" {
				if err != nil || sends.Load() != 1 {
					t.Fatalf("expected one confirmed request, got %d, %v", sends.Load(), err)
				}
				if a.DesktopAction(req) == nil || sends.Load() != 1 {
					t.Fatal("accepted a replay")
				}
			} else if err == nil || sends.Load() != 0 {
				t.Fatalf("stale or disallowed consent, sends %d, err %v", sends.Load(), err)
			}
		})
	}
}

func TestChatReplyRequiresActualText(t *testing.T) {
	for _, tc := range []struct {
		agent, reply string
		valid        bool
	}{
		{"codex", `{"output":[null]}`, false},
		{"codex", `{"output":[{"type":"reasoning"}]}`, false},
		{"codex", `{"status":"incomplete","output_text":"part"}`, false},
		{"codex", `{"status":"failed","error":{"type":"server_error"},"output_text":"x"}`, false},
		{"codex", `{"output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}]}`, true},
		{"codex", `{"output_text":"OK"}`, true},
		{"claude", `{"content":[null,{"type":"text","text":" "}]}`, false},
		{"claude", `{"content":[{"type":"text","text":"OK"}]}`, true},
	} {
		if _, err := parseChatReply(tc.agent, []byte(tc.reply)); (err == nil) != tc.valid {
			t.Errorf("%s accepted=%t", tc.reply, err == nil)
		}
	}
}

func TestBalanceDenialsRespectNewerPermissionChecks(t *testing.T) {
	for _, action := range []string{"test-chat", "balance-refresh", "check-tier", "recharge", "recovered", "outage"} {
		t.Run(action, func(t *testing.T) {
			var reject atomic.Bool
			var sends atomic.Int32
			started, release := make(chan struct{}), make(chan struct{})
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/install/balance":
					if reject.CompareAndSwap(true, false) {
						if action == "recovered" {
							close(started)
							<-release
						}
						if action == "outage" {
							w.WriteHeader(503)
						} else {
							w.WriteHeader(403)
						}
						return
					}
					io.WriteString(w, `{"success":true,"data":{"balance_cny":"8","tier":"balanced","account_label":"m***","workspace":{"kind":"personal","label":"个人"}}}`)
				case "/api/install/catalog":
					io.WriteString(w, cacheCatalog)
				default:
					sends.Add(1)
				}
			}))
			defer gw.Close()
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			a, _ := testDesktopApp(t, gw)
			a.env.FindCLI = func(string) bool { return true }
			a.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
			refresh := func() {
				a.refreshStatus(true)
				if err := a.loadDesktopCatalog("codex", fakeKey, false); err != nil {
					t.Fatal(err)
				}
			}
			refresh()
			req := DesktopRequest{Action: action, Agent: "codex", Confirm: true, Approval: a.DesktopState().Statuses[1].TestProof}
			if req.Approval == "" {
				t.Fatal("missing initial permission")
			}
			if action == "recovered" || action == "outage" {
				req.Action = "test-chat"
			}
			reject.Store(true)
			done := make(chan error, 1)
			go func() { done <- a.DesktopAction(req) }()
			if action == "recovered" {
				select {
				case <-started:
				case <-time.After(3 * time.Second):
					t.Fatal("preflight did not start")
				}
				refresh()
				close(release)
			}
			if err := <-done; err == nil || sends.Load() != 0 {
				t.Fatal("an unverified action was allowed", err)
			}
			denied := action != "recovered" && action != "outage"
			card := a.DesktopState().Statuses[1]
			if (card.State == "withdrawn") != denied || (a.checkLocalLaunch("codex", fakeKey, false) != nil) != denied ||
				readCatalogCache(a.origin, "codex", fakeKey).Withdrawn != denied || denied && card.TestProof != "" {
				t.Fatalf("action=%s, card=%s, expected denied=%t", action, card.State, denied)
			}
		})
	}
}
