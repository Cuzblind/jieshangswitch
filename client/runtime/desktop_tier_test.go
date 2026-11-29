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
	var tierPuts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/install/balance":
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
	if after.View.Notice == "" {
		t.Fatalf("expected success notice after switch-tier")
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
