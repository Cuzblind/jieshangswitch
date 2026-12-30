package clientruntime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const cacheCatalog = `{"success":true,"data":{"enabled":true,"version":7,"tier":"balanced","models":[{"id":"gpt-cached"}]}}`

func TestCatalogPermissionIsIndependentOfBalanceOrder(t *testing.T) {
	for _, action := range []string{"disable", "deny", "restore", "outage"} {
		for _, early := range []bool{true, false} {
			order := "balance-first"
			if early {
				order = "catalog-first"
			}
			t.Run(action+"/"+order, func(t *testing.T) {
				gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/install/balance" {
						io.WriteString(w, `{"success":true,"data":{"balance_cny":"8","tier":"balanced"}}`)
						return
					}
					if r.URL.Path != "/api/install/catalog" {
						t.Errorf("unexpected %s", r.URL.Path)
						return
					}
					switch action {
					case "deny":
						w.WriteHeader(http.StatusForbidden)
					case "disable":
						io.WriteString(w, `{"success":true,"data":{"enabled":false}}`)
					case "outage":
						w.WriteHeader(http.StatusServiceUnavailable)
					default:
						io.WriteString(w, cacheCatalog)
					}
				}))
				defer gw.Close()
				app, _ := testDesktopApp(t, gw)
				app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
				app.env.FindCLI = func(string) bool { return true }
				if action == "restore" {
					writeCatalogCache(gw.URL, "codex", fakeKey, catalogCacheEntry{Withdrawn: true})
				}
				load := func() {
					_, _ = app.loadDesktopCatalogContext(context.Background(), app.reserveDesktopRead("codex", false), fakeKey, false, 1)
				}
				if early {
					load()
				}
				app.refreshStatus(true)
				if !early {
					load()
				}
				denied := action == "disable" || action == "deny"
				got := app.DesktopState().Statuses[1]
				err := app.checkLocalLaunch("codex", fakeKey, true)
				if got.Agent != "codex" || (got.State == "withdrawn") != denied || !denied && got.State != "ok" || (err != nil) != denied {
					t.Fatalf("card %s, launch %v; denied=%v", got.State, err, denied)
				}
			})
		}
	}
}

func TestOfflineCatalogHydratesBeforeGatewayCompletes(t *testing.T) {
	var offline atomic.Bool
	started, release := make(chan struct{}), make(chan struct{})
	var once, startedOnce sync.Once
	resume := func() { once.Do(func() { close(release) }) }
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/install/catalog" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if offline.Load() {
			startedOnce.Do(func() { close(started) })
			<-release
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, cacheCatalog)
	}))
	defer func() { resume(); gw.Close() }()
	app, _ := testDesktopApp(t, gw)
	app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
	if err := app.loadDesktopCatalog("codex", fakeKey, false); err != nil {
		t.Fatal(err)
	}
	path := catalogCachePath(gw.URL, "codex", fakeKey)
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte(fakeKey)) || !bytes.Contains(raw, []byte("gpt-cached")) {
		t.Fatalf("missing or unsafe cache: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("catalog cache permissions are not private: %v %v", info, err)
		}
	}
	offline.Store(true)
	restarted := NewDesktop(app.env, "test")
	p := startRuntimePipe(t, restarted)
	first := p.receive(t, "")
	if cat := first.State.Catalogs["codex"]; cat == nil || cat.Version != 7 || cat.Tier != "balanced" || len(cat.Models) != 1 {
		t.Fatalf("cache missing from the initial state: %+v", first.State.Catalogs)
	}
	waitDesktopRead(t, started)
	resume()
	p.send(t, `{"id":"offline","action":"catalog-load","agent":"codex"}`)
	if r := p.receive(t, "offline"); r.Error != "" || r.State.Catalogs["codex"] == nil {
		t.Fatalf("transient 503 lost the cached models: %+v", r)
	}
}

func TestCatalogCacheScopesByOriginAgentCredentialAndTier(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	const origin = "https://example.invalid"
	put := func(tier, model string) {
		writeCatalogCache(origin, "codex", fakeKey, catalogCacheEntry{Tier: tier, Catalog: &DesktopCatalogPayload{
			Tier: tier, Enabled: true, Models: []DesktopCatalogModel{{ID: model}},
		}})
	}
	put("economy", "cheap-model")
	put("stable", "stable-model")
	for _, scope := range [][3]string{
		{origin, "claude", fakeKey}, {origin, "codex", "another-credential"}, {"https://other.invalid", "codex", fakeKey},
	} {
		if readCatalogCache(scope[0], scope[1], scope[2]).Catalog != nil {
			t.Fatalf("catalog crossed a credential scope: origin=%s agent=%s", scope[0], scope[1])
		}
	}
	writeCatalogCache(origin, "codex", fakeKey, catalogCacheEntry{})
	if readCatalogCache(origin, "codex", fakeKey).Catalog != nil {
		t.Fatal("unknown tier loaded a catalog")
	}
	writeCatalogCache(origin, "codex", fakeKey, catalogCacheEntry{Tier: "economy"})
	entry := readCatalogCache(origin, "codex", fakeKey)
	if entry.Tier != "economy" || entry.Catalog == nil || entry.Catalog.Models[0].ID != "cheap-model" {
		t.Fatalf("wrong tier catalog: %+v", entry)
	}
}

func TestCatalogWithdrawalClearsCurrentAndPersistentModels(t *testing.T) {
	for _, denied := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(denied), func(t *testing.T) {
			var response atomic.Int32
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch response.Load() {
				case 0:
					_, _ = io.WriteString(w, cacheCatalog)
				case 1:
					w.WriteHeader(denied)
					_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":false,"tier":"balanced","models":[{"id":"revoked-model"}]}}`)
				default:
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			defer gw.Close()
			app, _ := testDesktopApp(t, gw)
			app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
			if err := app.loadDesktopCatalog("codex", fakeKey, false); err != nil {
				t.Fatal(err)
			}
			response.Store(1)
			err := app.loadDesktopCatalog("codex", fakeKey, false)
			if (denied == http.StatusOK && err != nil) || (denied != http.StatusOK && !errors.Is(err, errExpired)) {
				t.Fatalf("withdrawal result: %v", err)
			}
			if cat := app.DesktopState().Catalogs["codex"]; cat != nil && (cat.Enabled || len(cat.Models) > 0) {
				t.Fatalf("revoked models remain in state: %+v", cat)
			}
			if cache := readCatalogCache(gw.URL, "codex", fakeKey); !cache.Withdrawn || cache.Catalog != nil {
				t.Fatalf("withdrawal was not persisted: %+v", cache)
			}
			restarted := NewDesktop(app.env, "test")
			restarted.hydrateOfflineCatalogs()
			response.Store(2)
			r := restarted.reserveDesktopRead("codex", false)
			if _, err := restarted.loadDesktopCatalogContext(context.Background(), r, fakeKey, false, 1); err == nil ||
				restarted.DesktopState().Catalogs["codex"] != nil {
				t.Fatalf("withdrawn models resurrected during outage: %v", err)
			}
		})
	}
}

func TestCatalogWithdrawalFencesInFlightSuccess(t *testing.T) {
	denialStarted, deny := make(chan struct{}), make(chan struct{})
	successStarted, succeed := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 2:
			close(denialStarted)
			<-deny
			w.WriteHeader(http.StatusForbidden)
			return
		case 3:
			close(successStarted)
			<-succeed
		}
		_, _ = io.WriteString(w, cacheCatalog)
	}))
	var denyOnce, succeedOnce sync.Once
	defer func() {
		denyOnce.Do(func() { close(deny) })
		succeedOnce.Do(func() { close(succeed) })
		gw.Close()
	}()
	app, _ := testDesktopApp(t, gw)
	app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
	if err := app.loadDesktopCatalog("codex", fakeKey, false); err != nil {
		t.Fatal(err)
	}
	denied, late := make(chan error, 1), make(chan error, 1)
	go func() { denied <- app.loadDesktopCatalog("codex", fakeKey, false) }()
	waitDesktopRead(t, denialStarted)
	go func() { late <- app.loadDesktopCatalog("codex", fakeKey, false) }()
	waitDesktopRead(t, successStarted)
	denyOnce.Do(func() { close(deny) })
	if err := <-denied; !errors.Is(err, errExpired) {
		t.Fatalf("withdrawal returned %v", err)
	}
	succeedOnce.Do(func() { close(succeed) })
	<-late
	entry := readCatalogCache(gw.URL, "codex", fakeKey)
	if !entry.Withdrawn || entry.Catalog != nil || app.DesktopState().Catalogs["codex"] != nil {
		t.Fatal("in-flight success resurrected withdrawn models")
	}
	if err := app.loadDesktopCatalog("codex", fakeKey, false); err != nil {
		t.Fatal(err)
	}
	if entry = readCatalogCache(gw.URL, "codex", fakeKey); entry.Withdrawn || entry.Catalog == nil {
		t.Fatal("a fresh successful authorization did not restore the cache")
	}
}

// The cache must never put a disabled catalog's remaining model properties on
// the wire when the server sends stale fields alongside enabled:false.
func TestCatalogDisabledPayloadIgnoresStaleModelProperties(t *testing.T) {
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":false,"default_model":"old-model","models":[{"id":"old-model"}]}}`)
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	cat, err := app.fetchDesktopCatalog("codex", fakeKey)
	if err != nil || cat == nil || cat.Enabled || strings.Contains(cat.DefaultModel, "old-model") || len(cat.Models) != 0 {
		t.Fatalf("invalid disabled catalog: %+v %v", cat, err)
	}
}

func TestStartupCatalogDoesNotOutliveConfirmedCredentialRevocation(t *testing.T) {
	var revoked atomic.Bool
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !revoked.Load() && r.URL.Path == "/api/install/catalog" {
			_, _ = io.WriteString(w, cacheCatalog)
			return
		}
		if r.URL.Path == "/v1/models" {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
	if err := app.loadDesktopCatalog("codex", fakeKey, false); err != nil {
		t.Fatal(err)
	}
	revoked.Store(true)
	restarted := NewDesktop(app.env, "test")
	restarted.hydrateOfflineCatalogs()
	if err := restarted.DesktopAction(DesktopRequest{Action: "refresh"}); err != nil {
		t.Fatal(err)
	}
	if readCatalogCache(gw.URL, "codex", fakeKey).Catalog != nil || restarted.DesktopState().Catalogs["codex"] != nil {
		t.Fatal("credential denial left models eligible for offline hydration")
	}
}

func TestBalanceTierObservationInvalidatesPreviousCachedTier(t *testing.T) {
	var moved atomic.Bool
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/install/catalog":
			if moved.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			} else {
				_, _ = io.WriteString(w, cacheCatalog)
			}
		case "/api/install/balance":
			_, _ = io.WriteString(w, `{"success":true,"data":{"tier":"stable","balance_cny":"12"}}`)
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"test-model"}]}`)
		default:
			_, _ = io.WriteString(w, `{"success":true}`)
		}
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
	if err := app.loadDesktopCatalog("codex", fakeKey, false); err != nil {
		t.Fatal(err)
	}
	moved.Store(true)
	restarted := NewDesktop(app.env, "test")
	restarted.hydrateOfflineCatalogs()
	if err := restarted.DesktopAction(DesktopRequest{Action: "refresh"}); err != nil {
		t.Fatal(err)
	}
	entry := readCatalogCache(gw.URL, "codex", fakeKey)
	if entry.Tier != "stable" || entry.Catalog != nil || restarted.DesktopState().Catalogs["codex"] != nil {
		t.Fatalf("the previous tier remained eligible after a confirmed route change: %+v", entry)
	}
}

func TestIncompleteCatalogDoesNotConfirmWithdrawal(t *testing.T) {
	var incomplete atomic.Bool
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if incomplete.Load() {
			_, _ = io.WriteString(w, `{"success":true,"data":{"tier":"balanced"}}`)
		} else {
			_, _ = io.WriteString(w, cacheCatalog)
		}
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "codex" }
	if err := app.loadDesktopCatalog("codex", fakeKey, false); err != nil {
		t.Fatal(err)
	}
	incomplete.Store(true)
	if err := app.loadDesktopCatalog("codex", fakeKey, false); !errors.Is(err, errOther) {
		t.Fatalf("malformed catalog was treated as a confirmed response: %v", err)
	}
	if entry := readCatalogCache(gw.URL, "codex", fakeKey); entry.Withdrawn || entry.Catalog == nil {
		t.Fatal("an incomplete payload evicted the authorized catalog")
	}
}
