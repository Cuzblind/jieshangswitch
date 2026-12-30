package clientruntime

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDesktopSealedCredentialPreservesLiveMenuAndOfflineAccess(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	testDesktopApp(t, gw) // isolated config directories
	const origin = ProductionOrigin
	gui := &DesktopCatalogPayload{Enabled: true, DefaultModel: "claude-sonnet", Models: []DesktopCatalogModel{{ID: "claude-sonnet"}, {ID: "claude-haiku"}}}
	syncMenu := func(key string, running bool) error {
		return configureDesktopGUIWithCatalog("claude", origin, key, gui, func(string) bool { return running })
	}
	if err := syncMenu(fakeKey, false); err != nil {
		t.Fatal(err)
	}
	path := desktopGUIFiles()[2]
	edit := func(field string, value any) {
		t.Helper()
		profile, err := readJSONObject(path)
		if err != nil {
			t.Fatal(err)
		}
		profile[field] = value
		raw, err := json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const sealed = "__sealed__:v1:c2VhbGVk"
	edit(guiKey, sealed)
	if !desktopMenuSynced(origin, fakeKey, gui) || desktopGUIEdited() || offlineClaudeDesktopModel(origin, fakeKey) != gui.DefaultModel {
		t.Fatal("sealing alone invalidated the managed menu")
	}
	if desktopMenuSynced(origin, "different-account", gui) || offlineClaudeDesktopModel(origin, "different-account") != "" {
		t.Fatal("sealed profile attributed to a different connection")
	}
	edit("userSetting", true)
	if err := syncMenu(fakeKey, true); err != nil {
		t.Fatal(err)
	}
	if !desktopGUIEdited() || offlineClaudeDesktopModel(origin, fakeKey) != gui.DefaultModel {
		t.Fatal("user setting should remain an edit without blocking offline use")
	}
	edit(guiKey, "__sealed__:v1:b3RoZXI=")
	if desktopMenuSynced(origin, fakeKey, gui) || offlineClaudeDesktopModel(origin, fakeKey) != "" || !errors.Is(syncMenu(fakeKey, true), errGUIInUse) {
		t.Fatal("changed seal passed the saved connection receipt")
	}
	edit(guiKey, sealed)
	gui.DefaultModel = "claude-haiku"
	if desktopMenuSynced(origin, fakeKey, gui) || !errors.Is(syncMenu(fakeKey, true), errGUIInUse) {
		t.Fatal("a real menu change was reported as applied")
	}
	if err := syncMenu(fakeKey, false); err != nil {
		t.Fatal(err)
	}
	profile, err := readJSONObject(path)
	if err != nil || profile[guiKey] != sealed || installedClaudeDesktopModel(origin, fakeKey) != gui.DefaultModel {
		t.Fatal("updating the menu replaced the seal or lost the selection")
	}
	if !desktopGUIEdited() {
		t.Fatal("changing models erased the user's edit warning")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreDesktopGUI(); err != nil {
		t.Fatal(err)
	}
	copies, err := filepath.Glob(filepath.Join(paths().Dir(), filepath.Base(path)+".recovery.*"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("recovery copies: %v, %v", copies, err)
	}
	assertRuntimeFile(t, copies[0], string(raw))
}

func TestDesktopTierRejectionAndAmbiguousResultSurviveRestart(t *testing.T) {
	var putStatus atomic.Int32
	var offline atomic.Bool
	putStatus.Store(http.StatusForbidden)
	cat := DesktopCatalogPayload{Tier: "balanced", Enabled: true, DefaultModel: "claude-sonnet", Models: []DesktopCatalogModel{{ID: "claude-sonnet"}, {ID: "claude-haiku"}}}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/install/tier" {
			w.WriteHeader(int(putStatus.Load()))
			_, _ = w.Write([]byte(`{"success":false,"message":"tier locked"}`))
			return
		}
		if offline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": cat})
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	oldOrigin := TestOrigin
	TestOrigin = gw.URL
	t.Cleanup(func() { TestOrigin = oldOrigin })
	app.env.Configured = func(string, string) (string, bool) { return fakeKey, true }
	app.env.SyncGUIModels = func(agent, origin, secret string, gui *DesktopCatalogPayload) error {
		return configureDesktopGUIWithCatalog(agent, origin, secret, gui, nil)
	}
	launches := 0
	app.env.LaunchGUI = func(string, string, string) error { launches++; return nil }
	gui := claudeDesktopCatalog(&cat, "claude-haiku")
	if err := app.env.SyncGUIModels("claude", gw.URL, fakeKey, &gui); err != nil {
		t.Fatal(err)
	}
	legacy := modelPrefs{ClaudeDesktopModel: "claude-haiku", ClaudeSyncedTier: "balanced", CodexModel: "keep"}
	if err := saveModelPrefs(legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := app.switchTier("claude", "stable"); err == nil || errors.Is(err, errTierUnconfirmed) {
		t.Fatal("expected rejection")
	}
	if !reflect.DeepEqual(loadModelPrefs(), legacy) {
		t.Fatal("rejected switch changed saved preferences")
	}
	launch := DesktopRequest{Agent: "claude", Action: "launch-gui"}
	offline.Store(true)
	if err := app.DesktopAction(launch); err != nil || launches != 1 {
		t.Fatal("rejected switch broke offline startup", err)
	}
	offline.Store(false)
	putStatus.Store(http.StatusBadGateway)
	if _, err := app.switchTier("claude", "stable"); !errors.Is(err, errTierUnconfirmed) {
		t.Fatal(err)
	}
	p := loadModelPrefs()
	if !p.ClaudeTierUnconfirmed || p.ClaudeDesktopByTier["balanced"] != "claude-haiku" || p.CodexModel != "keep" {
		t.Fatal("ambiguous switch lost the original tier")
	}
	app = NewDesktop(app.env, "test")
	offline.Store(true)
	if err := app.DesktopAction(launch); err == nil || launches != 1 {
		t.Fatal("opened stale desktop after uncertain switch")
	}
	offline.Store(false)
	if err := app.DesktopAction(launch); err != nil || launches != 2 || loadModelPrefs().ClaudeTierUnconfirmed {
		t.Fatal("could not recover after reconnect", err)
	}
}

func TestDesktopConfirmationBelongsToActiveConnection(t *testing.T) {
	const opus = "claude-opus"
	longID := strings.Repeat("m", 255)
	alias := "claude-jieshang-fixture"
	cat := DesktopCatalogPayload{Enabled: true, Tier: "balanced", DefaultModel: opus, Models: []DesktopCatalogModel{{ID: opus}, {ID: longID, DesktopID: &alias}}}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": cat})
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	secret := "fixture-account-a"
	app.env.Configured = func(string, string) (string, bool) { return secret, true }
	launches := 0
	app.env.LaunchGUI = func(string, string, string) error { launches++; return nil }
	open := func(confirm bool) {
		t.Helper()
		if err := app.DesktopAction(DesktopRequest{Agent: "claude", Action: "launch-gui", Confirm: confirm}); err != nil {
			t.Fatal(err)
		}
	}
	open(false)
	open(true)
	if launches != 1 {
		t.Fatal("first account could not confirm")
	}
	if err := app.DesktopAction(DesktopRequest{Agent: "claude", Action: "select-model", Mode: "desktop", Tier: cat.Tier, Model: longID}); err != nil {
		t.Fatal(err)
	}
	if got := loadModelPrefs().ClaudeDesktopByTier[cat.Tier]; got != longID {
		t.Fatal("255-byte preference lost")
	}
	secret = "fixture-account-b"
	open(false)
	if launches != 1 || app.getView().Screen != "confirm" || app.DesktopState().Catalogs["claude"].DesktopModel != opus {
		t.Fatal("second account inherited a model or approval")
	}
	secret = "fixture-account-c"
	open(true) // An outstanding confirmation for B arrived after replacing the connection.
	if launches != 1 || app.getView().Screen != "confirm" {
		t.Fatal("accepted the previous connection's open dialog")
	}
	open(true)
	if launches != 2 {
		t.Fatal("new confirmation failed")
	}
	app = NewDesktop(app.env, "test")
	open(false)
	if launches != 3 {
		t.Fatal("same connection lost its confirmation after restart")
	}
}
