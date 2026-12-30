package clientruntime

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jieshangai/client/core"
)

// Exercise the request ordering against real Claude settings and backups in the
// test home. The installer itself is covered by the native engine tests.
func testClaudeReadApp(t *testing.T, gw *httptest.Server) *App {
	t.Helper()
	a, home := testDesktopApp(t, gw)
	p := core.Paths{Root: home}
	a.env.Write = func(agent, origin, secret string) error {
		if agent != "claude" {
			return fmt.Errorf("unexpected agent in Claude read test: %s", agent)
		}
		return p.WriteClaude(core.ClaudeOpts{Origin: origin, Secret: secret})
	}
	a.env.Restore = func(confirm bool) (bool, error) {
		result, err := p.Restore(core.RestoreOpts{Confirm: confirm})
		return result.UsedBackup, err
	}
	return a
}

func waitDesktopRead(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("desktop read stalled")
	}
}

func TestDesktopAdmittedReadsRejectDelayedStarts(t *testing.T) {
	for _, action := range []string{"usage-load", "catalog-load"} {
		for _, change := range []string{"newer-read", "reconnect"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				var calls atomic.Int32
				gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					n := calls.Add(1)
					if action == "usage-load" {
						_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
							"range": r.URL.Query().Get("range"), "cost_cny": "1.00", "requests": n,
						}})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
							"enabled": true, "version": n, "models": []map[string]any{{"id": "test-model"}},
						}})
					}
				}))
				defer gw.Close()
				a := testClaudeReadApp(t, gw)
				if err := a.env.Write("claude", gw.URL, fakeKey); err != nil {
					t.Fatal(err)
				}
				a.walletAgent = "claude"
				// Admit the old request, but do not start its worker until after
				// the newer request finishes or the local connection changes.
				old := a.reserveDesktopRequest(DesktopRequest{Action: action, Agent: "claude", Range: "24h"})
				if change == "newer-read" {
					newer := a.reserveDesktopRequest(DesktopRequest{Action: action, Agent: "claude", Range: "7d"})
					if err := a.DesktopAction(newer); err != nil {
						t.Fatal(err)
					}
				} else if err := a.writeConnection("claude", "sk-replacement"); err != nil {
					t.Fatal(err)
				}
				if err := a.DesktopAction(old); err != nil {
					t.Fatal(err)
				}
				state := a.DesktopState()
				if change == "reconnect" {
					if calls.Load() != 0 || state.Usage != nil || len(state.Catalogs) != 0 {
						t.Fatal("a delayed old read used the replacement connection")
					}
				} else if action == "usage-load" {
					if state.Usage == nil || state.Usage.Range != "7d" || state.Usage.Requests != 1 {
						t.Fatalf("delayed old range replaced the admitted newer range: %+v", state.Usage)
					}
				} else if state.Catalogs["claude"] == nil || state.Catalogs["claude"].Version != 1 {
					t.Fatalf("delayed old read replaced the admitted newer catalog: %+v", state.Catalogs)
				}
			})
		}
	}
}

// Exercise the queue-bypassing public actions with real HTTP requests. The first
// response deliberately finishes last, after a new read, write, or restore.
func TestDesktopRemoteReadsRejectLateResponses(t *testing.T) {
	for _, action := range []string{"usage-load", "catalog-load"} {
		for _, change := range []string{"newer-read", "reconnect", "tier-switch", "restore", "restore-error-response"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				started, release := make(chan struct{}), make(chan struct{})
				var releaseOnce sync.Once
				unblock := func() { releaseOnce.Do(func() { close(release) }) }
				var calls atomic.Int32
				gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/install/tier" {
						_, _ = w.Write([]byte(`{"success":true,"data":{"tier":"stable"}}`))
						return
					}
					n := calls.Add(1)
					if n == 1 {
						close(started)
						<-release
						if change == "restore-error-response" {
							w.WriteHeader(http.StatusUnauthorized)
							return
						}
					}
					if action == "usage-load" {
						_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
							"range": r.URL.Query().Get("range"), "cost_cny": "1.00", "requests": n,
						}})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
							"enabled": true, "version": n, "models": []map[string]any{{"id": "test-model"}},
						}})
					}
				}))
				defer gw.Close()
				defer unblock()
				a := testClaudeReadApp(t, gw)
				if err := a.env.Write("claude", gw.URL, fakeKey); err != nil {
					t.Fatal(err)
				}
				a.walletAgent = "claude"
				finished := make(chan struct{})
				var lateErr error
				go func() {
					lateErr = a.DesktopAction(DesktopRequest{Action: action, Agent: "claude", Range: "24h"})
					close(finished)
				}()
				waitDesktopRead(t, started)
				switch change {
				case "newer-read":
					if err := a.DesktopAction(DesktopRequest{Action: action, Agent: "claude", Range: "7d"}); err != nil {
						t.Fatal(err)
					}
				case "reconnect":
					if err := a.writeConnection("claude", "sk-replacement"); err != nil {
						t.Fatal(err)
					}
				case "tier-switch":
					if _, err := a.switchTier("claude", "stable"); err != nil {
						t.Fatal(err)
					}
				default:
					if _, err := a.restoreConnections(); err != nil {
						t.Fatal(err)
					}
				}
				unblock()
				waitDesktopRead(t, finished)
				if lateErr != nil {
					t.Fatalf("stale failure escaped into the new connection: %v", lateErr)
				}
				state := a.DesktopState()
				if change == "newer-read" {
					if action == "usage-load" && (state.Usage == nil || state.Usage.Range != "7d" || state.Usage.Requests != 2) {
						t.Fatalf("old usage replaced the requested range: %+v", state.Usage)
					}
					if action == "catalog-load" && (state.Catalogs["claude"] == nil || state.Catalogs["claude"].Version != 2) {
						t.Fatalf("old catalog replaced the new one: %+v", state.Catalogs)
					}
				} else if state.Usage != nil || len(state.Catalogs) != 0 {
					t.Fatalf("old connection data returned after %s", change)
				}
			})
		}
	}
}

func TestDesktopNativeCatalogCannotUndoRestore(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte(`{"success":true,"data":{"enabled":true,"version":1,"models":[{"id":"test-model"}]}}`))
	}))
	defer gw.Close()
	defer unblock()
	a, _ := testDesktopApp(t, gw)
	if err := a.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { a.syncDesktopCatalog("codex", fakeKey); close(done) }()
	waitDesktopRead(t, started)
	if _, err := a.restoreConnections(); err != nil {
		t.Fatal(err)
	}
	unblock()
	waitDesktopRead(t, done)
	if _, ok := a.env.Configured("codex", gw.URL); ok {
		t.Fatal("late native catalog sync reconnected Codex after restore")
	}
}

func TestDesktopNativeCatalogUsesOvertakingPanelResult(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model := "new-model"
		if calls.Add(1) == 1 {
			close(started)
			<-release
			model = "old-model"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
			"enabled": true, "models": []map[string]any{{"id": model}},
		}})
	}))
	defer gw.Close()
	defer unblock()
	a, _ := testDesktopApp(t, gw)
	if err := a.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { a.syncDesktopCatalog("codex", fakeKey); close(done) }()
	waitDesktopRead(t, started)
	if err := a.DesktopAction(DesktopRequest{Action: "catalog-load", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	unblock()
	waitDesktopRead(t, done)
	raw, err := os.ReadFile(paths().CodexCatalog())
	if err != nil || !strings.Contains(string(raw), "new-model") || strings.Contains(string(raw), "old-model") {
		t.Fatalf("native menu lost or overwritten by overtaken sync: %s (%v)", raw, err)
	}
}

func TestDesktopNativeCatalogUsesOvertakingEmptyAuthorization(t *testing.T) {
	for _, action := range []string{"test-chat", "refresh"} {
		t.Run(action, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			var reads atomic.Int32
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/install/catalog":
					switch reads.Add(1) {
					case 1:
						_, _ = io.WriteString(w, cacheCatalog)
					case 2:
						close(started)
						<-release
						_, _ = io.WriteString(w, cacheCatalog)
					default:
						_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":true,"tier":"balanced","models":[]}}`)
					}
				case "/api/install/balance":
					_, _ = io.WriteString(w, `{"success":true,"data":{"tier":"balanced","balance_cny":"12","account_label":"m***@example.com"}}`)
				case "/v1/models":
					_, _ = io.WriteString(w, `{"data":[{"id":"test-model"}]}`)
				case "/v1/responses":
					t.Error("empty authorization allowed an inference request")
					w.WriteHeader(http.StatusForbidden)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer gw.Close()
			defer unblock()
			app, _ := testDesktopApp(t, gw)
			if err := app.env.Write("codex", gw.URL, fakeKey); err != nil {
				t.Fatal(err)
			}
			if err := app.loadDesktopCatalog("codex", fakeKey, true); err != nil {
				t.Fatal(err)
			}
			app.refreshStatus(true)
			snapshot := app.DesktopState()
			approval := snapshot.Statuses[1].TestProof
			if approval == "" {
				t.Fatal("no confirmation for original catalog")
			}
			done := make(chan error, 1)
			go func() { done <- app.loadDesktopCatalog("codex", fakeKey, true) }()
			waitDesktopRead(t, started)
			req := DesktopRequest{Action: action, Agent: "codex"}
			if action == "test-chat" {
				req.Confirm, req.Approval = true, approval
			}
			err := app.DesktopAction(req)
			if action == "test-chat" && (err == nil || !strings.Contains(err.Error(), "暂无授权模型")) ||
				action == "refresh" && err != nil {
				t.Fatalf("%s with empty authorization: %v", action, err)
			}
			unblock()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			cat := app.DesktopState().Catalogs["codex"]
			if cat == nil || !cat.Enabled || cat.Models == nil || len(cat.Models) != 0 {
				t.Fatalf("empty authorization replaced by stale payload: %+v", cat)
			}
			entry := readCatalogCache(gw.URL, "codex", fakeKey)
			if entry.Catalog == nil || len(entry.Catalog.Models) != 0 {
				t.Fatalf("empty authorization lost from disk: %+v", entry)
			}
			config, err := os.ReadFile(paths().CodexConfig())
			if err != nil || strings.Contains(string(config), "model_catalog_json") {
				t.Fatalf("Codex still points at the removed models: %s (%v)", config, err)
			}
		})
	}
}

func TestDesktopRefreshEvictsCatalogWhenConfiguredCredentialChanges(t *testing.T) {
	const otherKey = "sk-other-account"
	var secret atomic.Value
	secret.Store(fakeKey)
	var oldReads atomic.Int32
	var otherAuthorized atomic.Bool
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/install/catalog":
			if r.Header.Get("Authorization") == "Bearer "+fakeKey {
				if oldReads.Add(1) == 2 {
					close(started)
					<-release
				}
				_, _ = io.WriteString(w, cacheCatalog)
			} else if otherAuthorized.Load() {
				_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":true,"tier":"stable","models":[{"id":"gpt-other"}]}}`)
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		case "/api/install/balance":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"test-model"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gw.Close()
	defer unblock()
	app, _ := testDesktopApp(t, gw)
	app.env.Configured = func(agent, _ string) (string, bool) {
		return secret.Load().(string), agent == "codex"
	}
	if err := app.loadDesktopCatalog("codex", "", false); err != nil {
		t.Fatal(err)
	}
	late := make(chan struct{})
	go func() { _ = app.loadDesktopCatalog("codex", "", false); close(late) }()
	waitDesktopRead(t, started)
	secret.Store(otherKey)
	if err := app.DesktopAction(DesktopRequest{Action: "refresh"}); err != nil {
		t.Fatal(err)
	}
	if cat := app.DesktopState().Catalogs["codex"]; cat != nil {
		t.Fatalf("refresh left previous credential's catalog in state: %+v", cat)
	}
	otherAuthorized.Store(true)
	if err := app.loadDesktopCatalog("codex", "", false); err != nil {
		t.Fatal(err)
	}
	unblock()
	waitDesktopRead(t, late)
	cat := app.DesktopState().Catalogs["codex"]
	if cat == nil || len(cat.Models) != 1 || cat.Models[0].ID != "gpt-other" {
		t.Fatalf("late response changed the replacement credential's catalog: %+v", cat)
	}
}

func TestDesktopModelSelectionSupersedesPendingCatalogRead(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model := "new-model"
		if calls.Add(1) == 1 {
			close(started)
			<-release
			model = "old-model"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
			"enabled": true, "models": []map[string]string{{"id": model}},
		}})
	}))
	defer gw.Close()
	var unblock sync.Once
	resume := func() { unblock.Do(func() { close(release) }) }
	defer resume()
	a, _ := testDesktopApp(t, gw)
	if err := a.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.DesktopAction(DesktopRequest{Action: "catalog-load", Agent: "codex"}) }()
	waitDesktopRead(t, started)
	if err := a.DesktopAction(DesktopRequest{Action: "select-model", Agent: "codex", Model: "new-model"}); err != nil {
		t.Fatal(err)
	}
	resume()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if cat := a.DesktopState().Catalogs["codex"]; cat == nil || cat.ActiveModel != "new-model" {
		t.Fatalf("late catalog replaced the confirmed selection: %+v", cat)
	}
}
