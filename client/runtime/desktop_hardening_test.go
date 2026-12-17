package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func writeHardeningFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopEngineRestoreErrorKeepsGUIOnboardingAndPreferences(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture exercises the POSIX engine manifest")
	}
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	testDesktopApp(t, gw)
	env, err := DesktopEnv()
	if err != nil {
		t.Fatal(err)
	}
	cat := &DesktopCatalogPayload{Enabled: true, DefaultModel: "claude-sonnet", Models: []DesktopCatalogModel{{ID: "claude-sonnet"}}}
	if err := configureDesktopGUIWithCatalog("claude", env.Origin, fakeKey, cat, nil); err != nil {
		t.Fatal(err)
	}
	writeHardeningFixture(t, claudeJSONPath(), "{}\n")
	if err := ensureClaudeOnboarding(); err != nil {
		t.Fatal(err)
	}
	prefs := modelPrefs{ClaudeDesktopModel: "claude-sonnet", CodexModel: "user-choice"}
	if err := saveModelPrefs(prefs); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, path := range []string{guiBackupPath(), desktopGUIFiles()[2], claudeJSONPath(), claudeOnboardingBackupPath()} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = string(data)
	}
	writeHardeningFixture(t, filepath.Join(paths().Dir(), "backup-manifest.tsv"), "invalid manifest\n")
	app := NewDesktop(env, "test")
	if _, err := app.restoreConnections(); err == nil {
		t.Fatal("engine restore accepted an invalid manifest")
	}
	for path, content := range files {
		assertRuntimeFile(t, path, content)
	}
	if got := loadModelPrefs(); !reflect.DeepEqual(got, prefs) {
		t.Fatalf("engine failure removed preferences: %+v", got)
	}
}

func TestDesktopRestorePreferenceClearRequiresConnectionRemoval(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	configured := true
	app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, configured && agent == "claude" }
	app.env.Restore = func(bool) (bool, error) { return true, nil }
	prefs := modelPrefs{ClaudeDesktopModel: "keep"}
	if err := saveModelPrefs(prefs); err != nil {
		t.Fatal(err)
	}
	if _, err := app.restoreConnections(); err == nil || !reflect.DeepEqual(loadModelPrefs(), prefs) {
		t.Fatalf("incomplete restore lost preferences: %v", err)
	}
	configured = false
	if _, err := app.restoreConnections(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(modelPrefsPath()); !os.IsNotExist(err) {
		t.Fatalf("successful restore kept preferences: %v", err)
	}
}

func TestDesktopRestoreContinuesAfterMCPCleanupFailure(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	if err := app.env.Write("claude", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	app.desktopRefresh()
	if !app.DesktopState().Statuses[0].Configured {
		t.Fatal("fixture has no connected assistant")
	}
	writeHardeningFixture(t, mcpStore("claude"), "invalid registry")
	addon, err := SaveMCP("codex", MCPServer{Name: "restore-test", Type: "stdio", Command: "example"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SetMCPEnabled("codex", addon[0].ID, true); err != nil {
		t.Fatal(err)
	}
	claudeDir, _ := skillAgentDir("claude")
	codexDir, _ := skillAgentDir("codex")
	writeSkill(t, filepath.Join(claudeDir, "restore-skill"), "---\nname: Restore test\n---\nTest.")
	if _, err := ImportSkill("claude", "restore-skill"); err != nil {
		t.Fatal(err)
	}
	list, err := SetSkillEnabled("codex", "restore-skill", true)
	if err != nil {
		t.Fatal(err)
	}
	cacheSkills("codex", list)
	if err := app.DesktopAction(DesktopRequest{Action: "restore"}); err != nil {
		t.Fatal(err)
	}
	err = app.DesktopAction(DesktopRequest{Action: "restore-confirm", Confirm: true})
	if err == nil || !strings.Contains(err.Error(), "MCP") {
		t.Fatalf("partial restore did not report the MCP failure: %v", err)
	}
	state := app.DesktopState()
	skill, exists := skillByDir(state.Skills["codex"], "restore-skill")
	if state.View.Screen != "home" || state.Statuses[0].Configured || !exists || skill.Enabled {
		t.Fatalf("partial restore failed to refresh state: %+v / %+v", state.Statuses, state.Skills["codex"])
	}
	if _, err := os.Stat(filepath.Join(codexDir, "restore-skill")); !os.IsNotExist(err) {
		t.Fatalf("Claude MCP failure skipped skill cleanup: %v", err)
	}
	if servers := state.MCP["codex"]; len(servers) != 1 || servers[0].Enabled {
		t.Fatalf("Claude MCP failure skipped Codex MCP cleanup: %+v", servers)
	}
	writeHardeningFixture(t, skillIndexPath(), "invalid skill registry")
	err = app.restoreAll()
	if err == nil || !strings.Contains(err.Error(), "MCP") || !strings.Contains(err.Error(), "Skills") {
		t.Fatalf("uninstall restore did not combine both cleanup failures: %v", err)
	}
}

func TestDesktopOfflineLaunchRequiresLastConfirmedTier(t *testing.T) {
	var onlineCatalog atomic.Bool
	onlineCatalog.Store(true)
	var balanceTier atomic.Value
	balanceTier.Store("balanced")
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/install/catalog":
			if !onlineCatalog.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":true,"tier":"balanced","default_model":"claude-sonnet","models":[{"id":"claude-sonnet"}]}}`)
		case "/api/install/balance":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"tier": balanceTier.Load(), "balance_cny": "12"}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	oldOrigin := TestOrigin
	TestOrigin = gw.URL
	t.Cleanup(func() { TestOrigin = oldOrigin })
	app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "claude" }
	app.env.SyncGUIModels = func(agent, origin, secret string, gui *DesktopCatalogPayload) error {
		return configureDesktopGUIWithCatalog(agent, origin, secret, gui, nil)
	}
	var launches int
	app.env.LaunchGUI = func(string, string, string) error { launches++; return nil }
	if err := app.loadDesktopCatalog("claude", fakeKey, true); err != nil {
		t.Fatal(err)
	}
	if prefs := loadModelPrefs(); prefs.ClaudeSyncedTier != "balanced" {
		t.Fatalf("fixture failed to sync original tier: %+v", prefs)
	}
	cachePath := catalogCachePath(gw.URL, "claude", fakeKey)
	if err := os.Remove(cachePath); err != nil {
		t.Fatal(err)
	}
	balanceTier.Store("stable")
	onlineCatalog.Store(false)
	app.desktopRefresh()
	if entry := readCatalogCache(gw.URL, "claude", fakeKey); entry.Catalog != nil || entry.Tier != "stable" {
		t.Fatalf("new tier not persisted without a cached catalog: %+v", entry)
	}
	restarted := NewDesktop(app.env, "test")
	launch := DesktopRequest{Agent: "claude", Action: "launch-gui"}
	if err := restarted.DesktopAction(launch); err == nil || launches != 0 {
		t.Fatalf("offline launch opened the superseded tier: err=%v launches=%d", err, launches)
	}
	balanceTier.Store("balanced")
	restarted.desktopRefresh()
	restarted = NewDesktop(app.env, "test")
	if err := restarted.DesktopAction(launch); err != nil || launches != 1 {
		t.Fatalf("offline launch with matching confirmed and synced tiers: err=%v launches=%d", err, launches)
	}
}

func TestDesktopConnectWaitsForColdGUIInspection(t *testing.T) {
	for _, alreadyInstalled := range []bool{false, true} {
		name := "missing"
		if alreadyInstalled {
			name = "installed"
		}
		t.Run(name, func(t *testing.T) {
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":true,"models":[]}}`)
			}))
			defer gw.Close()
			app, _ := testDesktopApp(t, gw)
			app.env.Configured = func(agent, _ string) (string, bool) { return fakeKey, agent == "claude" }
			var inspected atomic.Bool
			app.env.ToolSnapshot = func() []ToolStatus {
				return []ToolStatus{{Agent: "claude", GUIAvailable: true, GUIInspected: inspected.Load(), GUIInstalled: inspected.Load() && alreadyInstalled}}
			}
			waiting, probeFinished := make(chan struct{}), make(chan struct{})
			var probeOnce sync.Once
			resume := func() { probeOnce.Do(func() { close(probeFinished) }) }
			defer resume()
			app.env.inspectGUIContext = func(ctx context.Context, agent string) {
				if _, bounded := ctx.Deadline(); !bounded || agent != "claude" {
					t.Errorf("GUI inspection was unbounded or targeted %q", agent)
				}
				close(waiting)
				select {
				case <-probeFinished:
				case <-ctx.Done():
				}
			}
			var installs atomic.Int32
			app.env.InstallDesktop = func(_ context.Context, agent, component string, _ func(string)) error {
				if agent != "claude" || component != "gui" {
					t.Errorf("unexpected install %s/%s", agent, component)
				}
				installs.Add(1)
				return errors.New("fixture stops the installer")
			}
			app.setView(View{Screen: "success", Agent: "claude"})
			done := make(chan struct{})
			go func() { app.finishDesktopConnection("claude", false); close(done) }()
			waitDesktopRead(t, waiting)
			inspected.Store(true)
			resume()
			waitDesktopRead(t, done)
			app.installMu.Lock()
			op := app.installations["claude"]
			app.installMu.Unlock()
			if alreadyInstalled {
				if op != nil || installs.Load() != 0 {
					t.Fatal("cold start reinstalled an existing GUI")
				}
				return
			}
			if op == nil {
				t.Fatal("cold start skipped a missing GUI")
			}
			waitDesktopRead(t, op.done)
			if installs.Load() != 1 {
				t.Fatal("expected one background GUI installation")
			}
		})
	}
}
