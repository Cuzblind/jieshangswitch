package clientruntime

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDesktopSwitchTierUpdatesStateAndNotice(t *testing.T) {
	currentTier := "balanced"
	var tierPuts, balanceReads, catalogReads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/install/balance":
			balanceReads.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"balance_cny": "25.00",
					"balance_low": false,
					"tier":        currentTier,
					"tiers": []map[string]any{
						{"name": "economy", "label": "省钱"},
						{"name": "balanced", "label": "均衡", "recommended": true},
						{"name": "stable", "label": "优选"},
					},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/install/tier":
			tierPuts.Add(1)
			if got := r.Header.Get("Authorization"); got != "Bearer sk-claude-test" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var body struct {
				Group string `json:"group"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			currentTier = body.Group
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"tier": currentTier,
					"tiers": []map[string]any{
						{"name": "economy", "label": "省钱"},
						{"name": "balanced", "label": "均衡", "recommended": true},
						{"name": "stable", "label": "优选"},
					},
				},
			})
		case r.URL.Path == "/api/install/catalog":
			catalogReads.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		case r.URL.Path == "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	app, _ := testDesktopApp(t, srv)
	var openedURL string
	app.env.Open = func(target string) error {
		openedURL = target
		return nil
	}
	app.env.FindCLI = func(agent string) bool { return agent == "claude" }
	app.env.Configured = func(agent, origin string) (string, bool) {
		if agent == "claude" {
			return "sk-claude-test", true
		}
		return "", false
	}
	app.desktopRefresh()

	st := app.DesktopState()
	if st.Statuses[0].Tier != "balanced" || len(st.Statuses[0].Tiers) != 3 {
		t.Fatalf("expected balanced with 3 tiers, got tier=%q len=%d", st.Statuses[0].Tier, len(st.Statuses[0].Tiers))
	}

	// Browsing pricing opens web /models and performs 0 PUT /api/install/tier requests.
	if err := app.DesktopAction(DesktopRequest{Action: "open-pricing"}); err != nil {
		t.Fatalf("open-pricing failed: %v", err)
	}
	if !strings.HasSuffix(openedURL, "/models") {
		t.Fatalf("open-pricing opened %q, want /models", openedURL)
	}
	if got := tierPuts.Load(); got != 0 {
		t.Fatalf("browsing pricing triggered %d tier PUTs, want 0", got)
	}

	balanceBefore := balanceReads.Load()
	app.env.InspectTools = func() { t.Fatal("switching a tier inspected installed tools") }
	app.catalogs["codex"] = desktopCatalogResult{catalog: &DesktopCatalogPayload{Version: 12}}
	if err := app.DesktopAction(DesktopRequest{Action: "switch-tier", Agent: "claude", Tier: "economy"}); err != nil {
		t.Fatalf("switch-tier failed: %v", err)
	}
	if got := tierPuts.Load(); got != 1 {
		t.Fatalf("explicit tier switch triggered %d tier PUTs, want 1", got)
	}
	after := app.DesktopState()
	if after.Statuses[0].Tier != "economy" {
		t.Fatalf("expected economy after switch, got %q", after.Statuses[0].Tier)
	}
	if got := balanceReads.Load() - balanceBefore; got != 0 || catalogReads.Load() != 1 {
		t.Fatalf("switch made %d balance and %d catalog requests", got, catalogReads.Load())
	}
	if after.Catalogs["codex"] == nil || after.Catalogs["codex"].Version != 12 || after.Balance == nil || after.Balance.Text != st.Balance.Text {
		t.Fatal("tier switch lost the other assistant's catalog or the current balance")
	}
	if !strings.Contains(after.View.Notice, "已切到「省钱」") || !strings.Contains(after.View.Notice, "未同步") {
		t.Fatalf("partial success not reported: %q", after.View.Notice)
	}
}

func TestDesktopBalanceExposesTeamTierLock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/install/balance":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"balance_cny":      nil,
					"balance_low":      false,
					"tier":             "balanced",
					"tier_locked":      true,
					"tier_lock_reason": "团队已锁定默认线路，如需调整请联系管理员。",
					"tiers": []map[string]any{
						{"name": "balanced", "label": "均衡", "recommended": true},
					},
				},
			})
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	app, _ := testDesktopApp(t, srv)
	app.env.FindCLI = func(agent string) bool { return agent == "claude" }
	app.env.Configured = func(agent, origin string) (string, bool) {
		if agent == "claude" {
			return "sk-claude-team", true
		}
		return "", false
	}
	app.desktopRefresh()

	st := app.DesktopState()
	if !st.Statuses[0].TierLocked || !strings.Contains(st.Statuses[0].TierLockReason, "团队已锁定") {
		t.Fatalf("expected team lock metadata in status, got %+v", st.Statuses[0])
	}
}

func TestDesktopTierCheckAndCatalogRecoveryNeverRepeatPUT(t *testing.T) {
	var puts, checks, catalogs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/install/tier":
			puts.Add(1)
			// The gateway applied the change but its reply was truncated.
			_, _ = w.Write([]byte(`{"success":true,`))
		case "/api/install/balance":
			if checks.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"tier":"economy","balance_cny":"12"}}`))
		case "/api/install/catalog":
			if catalogs.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"enabled":true,"default_model":"claude-test","models":[{"id":"claude-test"}]}}`))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	app, _ := testDesktopApp(t, srv)
	app.env.Configured = func(string, string) (string, bool) { return fakeKey, true }
	app.statuses = []AgentStatus{{Agent: "claude", Tier: "balanced"}}
	run := func(action string) error {
		return app.DesktopAction(DesktopRequest{Action: action, Agent: "claude", Tier: "economy"})
	}
	if err := run("switch-tier"); err != nil || app.getView().SwitchStatus != "check-tier" {
		t.Fatalf("unconfirmed switch: %v %+v", err, app.getView())
	}
	if err := run("check-tier"); err == nil || catalogs.Load() != 0 {
		t.Fatal("unconfirmed read must not sync")
	}
	if err := run("check-tier"); err != nil || app.getView().SwitchStatus != "sync-catalog" || app.DesktopState().Statuses[0].Tier != "economy" {
		t.Fatalf("missing partial result: %v %+v", err, app.getView())
	}
	app.env.SyncGUIModels = func(string, string, string, *DesktopCatalogPayload) error { return errGUIInUse }
	if err := run("sync-catalog"); err != nil || app.getView().SwitchStatus != "sync-catalog" || !strings.Contains(app.getView().Notice, "退出") {
		t.Fatalf("running GUI must keep retry available: %v %+v", err, app.getView())
	}
	app.env.SyncGUIModels = func(string, string, string, *DesktopCatalogPayload) error { return nil }
	if err := run("sync-catalog"); err != nil || app.getView().SwitchStatus != "done" || app.DesktopState().Catalogs["claude"].ActiveModel != "claude-test" {
		t.Fatalf("recovery failed: %v %+v", err, app.getView())
	}
	if puts.Load() != 1 || checks.Load() != 2 || catalogs.Load() != 3 {
		t.Fatalf("unexpected requests: PUT %d check %d catalog %d", puts.Load(), checks.Load(), catalogs.Load())
	}
}
