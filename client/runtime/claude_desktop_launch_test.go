package clientruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func claudeLaunchFixture(t *testing.T) (*App, []string, *int) {
	t.Helper()
	alias := "claude-jieshang-6770742d362e332d6173747261"
	cat := DesktopCatalogPayload{
		Enabled: true, Tier: "balanced", DefaultModel: "gpt-6.3-astra", Agent: "claude",
		Models: []DesktopCatalogModel{{ID: "claude-sonnet"}, {ID: "gpt-6.3-astra", DesktopID: &alias}},
	}
	for i := 2; i < 37; i++ {
		cat.Models = append(cat.Models, DesktopCatalogModel{ID: fmt.Sprintf("claude-test-%d", i)})
	}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/install/catalog" || r.Method != http.MethodGet {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": cat})
	}))
	t.Cleanup(gw.Close)
	app, _ := testDesktopApp(t, gw)
	old := TestOrigin
	TestOrigin = gw.URL
	t.Cleanup(func() { TestOrigin = old })
	app.env.Configured = func(string, string) (string, bool) { return fakeKey, true }
	app.env.SyncGUIModels = nil
	app.env.guiRunning = func(string) bool { return false }
	launches := 0
	app.env.LaunchGUI = func(string, string, string) error { launches++; return nil }
	t.Cleanup(func() { app.setView(View{Screen: "home"}) })
	return app, desktopGUIFiles(), &launches
}

func putClaudeFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func requireClaudeFile(t *testing.T, path, expected string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != expected {
		t.Fatalf("unexpected change to %s: %v", filepath.Base(path), err)
	}
}

func TestClaudeDesktopSwitchConfirmationAndRestore(t *testing.T) {
	app, files, launches := claudeLaunchFixture(t)
	original := `{"mcpServers":{"keep":{"command":"test"}},"large":9223372036854775807}`
	remote := `{"entries":[{"id":"other","name":"keep"}],"hybridPointer":{"bootstrapUrl":"https://external.invalid/private"}}`
	putClaudeFixture(t, files[0], original)
	putClaudeFixture(t, files[3], remote)
	app.syncDesktopCatalog("claude", fakeKey)
	if c := app.DesktopState().Catalogs["claude"]; c == nil || !c.GUIModelPending || c.GUIModelSynced {
		t.Fatal("remote pointer looked synchronized")
	}
	open := DesktopRequest{Action: "launch-gui", Agent: "claude", Confirm: true}
	request := func() {
		t.Helper()
		if err := app.DesktopAction(open); err != nil {
			t.Fatal(err)
		}
	}
	request() // a bare Confirm flag is not permission
	v := app.getView()
	if v.Screen != "confirm" || v.guiSwitch == nil || *launches != 0 {
		t.Fatal("missing profile switch prompt")
	}
	b, _ := json.Marshal(v)
	if bytes.Contains(b, []byte("external.invalid")) || bytes.Contains(b, []byte(fakeKey)) || bytes.Contains(b, []byte("stamp")) {
		t.Fatal("private configuration exposed")
	}
	requireClaudeFile(t, files[0], original)
	requireClaudeFile(t, files[3], remote)
	if _, err := os.Stat(files[2]); !os.IsNotExist(err) {
		t.Fatal("wrote profile before confirmation")
	}
	if err := app.DesktopAction(DesktopRequest{Action: "home"}); err != nil {
		t.Fatal(err)
	}
	request()
	if *launches != 0 || app.getView().Screen != "confirm" {
		t.Fatal("cancelled approval survived")
	}
	remote = strings.Replace(remote, "private", "changed", 1)
	putClaudeFixture(t, files[3], remote)
	request()
	if *launches != 0 || app.getView().Screen != "confirm" {
		t.Fatal("approval reused after changes")
	}
	requireClaudeFile(t, files[3], remote)
	request()
	if *launches != 1 || app.getView().Screen != "home" {
		t.Fatal("confirmed launch did not run")
	}
	meta, err := readJSONObject(files[3])
	if err != nil || meta["appliedId"] != desktopProfileID || meta["hybridPointer"] != nil || len(meta["entries"].([]any)) != 2 {
		t.Fatal("selection or previous entry lost")
	}
	profile, err := readJSONObject(files[2])
	if err != nil || profile["inferenceCredentialKind"] != "static" || len(profile["inferenceModels"].([]any)) != 37 || firstGUIModel(profile) != "claude-jieshang-6770742d362e332d6173747261" {
		t.Fatal("wrong gateway credential or model menu")
	}
	b, err = os.ReadFile(files[0])
	if err != nil || !bytes.Contains(b, []byte("9223372036854775807")) || !bytes.Contains(b, []byte("mcpServers")) {
		t.Fatal("changed unrelated user settings")
	}
	if err = restoreDesktopGUI(); err != nil {
		t.Fatal(err)
	}
	requireClaudeFile(t, files[0], original)
	requireClaudeFile(t, files[3], remote)
	if _, err = os.Stat(files[2]); !os.IsNotExist(err) {
		t.Fatal("profile should have been removed")
	}
}

func TestClaudeDesktopRunningAndLegacyAuthentication(t *testing.T) {
	app, files, launches := claudeLaunchFixture(t)
	open := DesktopRequest{Action: "launch-gui", Agent: "claude"}
	if err := app.DesktopAction(open); err != nil {
		t.Fatal(err)
	}
	path := files[2]
	profile, _ := readJSONObject(path)
	delete(profile, "inferenceCredentialKind")
	profile["inferenceCredentialHelperWindows"] = "former-helper"
	profile["preserve"] = true
	old, _ := json.Marshal(profile)
	putClaudeFixture(t, path, string(old))
	app.env.guiRunning = func(string) bool { return true }
	if err := app.DesktopAction(open); !errors.Is(err, errGUIInUse) || *launches != 1 {
		t.Fatal("attempted a live rewrite", err)
	}
	requireClaudeFile(t, path, string(old))
	if offlineClaudeDesktopModel(app.origin, fakeKey) != "" {
		t.Fatal("conflicting authentication passed offline checks")
	}
	app.env.guiRunning = func(string) bool { return false }
	if err := app.DesktopAction(open); err != nil {
		t.Fatal(err)
	}
	profile, _ = readJSONObject(path)
	if profile["inferenceCredentialKind"] != "static" || profile["preserve"] != true || profile[guiKey] != fakeKey {
		t.Fatal("legacy authentication not repaired")
	}
	delete(profile, "inferenceCredentialHelperWindows")
	delete(profile, "inferenceCredentialKind")
	valid, _ := json.Marshal(profile)
	putClaudeFixture(t, path, string(valid))
	app.env.guiRunning = func(string) bool { return true }
	if err := app.DesktopAction(open); err != nil || *launches != 3 {
		t.Fatal("blocked live implicit static profile", err)
	}
	requireClaudeFile(t, path, string(valid))
	app.env.guiRunning = func(string) bool { return false }
	if err := app.DesktopAction(open); err != nil {
		t.Fatal(err)
	}
	requireClaudeFile(t, path, string(valid))
}

func TestClaudeDesktopGuardsBeforeWriting(t *testing.T) {
	app, files, launches := claudeLaunchFixture(t)
	open := DesktopRequest{Action: "launch-gui", Agent: "claude"}
	for _, tc := range []struct {
		idx  int
		data string
	}{
		{0, `{"deploymentMode":"1p"}`},
		{2, `{"inferenceProvider":"gateway","inferenceGatewayBaseUrl":"https://other.invalid","inferenceCredentialKind":"interactive"}`},
		{3, `{"appliedId":"12345678-1234-1234-1234-123456789012","entries":[]}`},
	} {
		putClaudeFixture(t, files[tc.idx], tc.data)
		if err := app.DesktopAction(open); err != nil || app.getView().guiSwitch == nil || *launches != 0 {
			t.Fatal("silently displaced foreign config", err)
		}
		requireClaudeFile(t, files[tc.idx], tc.data)
		if err := os.Remove(files[tc.idx]); err != nil {
			t.Fatal(err)
		}
	}
	putClaudeFixture(t, files[0], "null")
	if err := app.DesktopAction(open); !errors.Is(err, errGUIModels) || strings.Contains(err.Error(), files[0]) {
		t.Fatal("malformed config must be preserved without disclosing paths")
	}
	requireClaudeFile(t, files[0], "null")
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	app.env.guiRunning = func(string) bool {
		putClaudeFixture(t, files[3], `{"new":"edit"}`)
		return false
	}
	if err := app.DesktopAction(open); err == nil || *launches != 0 {
		t.Fatal("did not stop after concurrent edit")
	}
	requireClaudeFile(t, files[3], `{"new":"edit"}`)
	for _, f := range files[:3] {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatal("partial write not reverted")
		}
	}
}

func TestClaudeDesktopPickerWatchAndRetry(t *testing.T) {
	app, files, _ := claudeLaunchFixture(t)
	open := DesktopRequest{Action: "launch-gui", Agent: "claude"}
	if err := app.DesktopAction(open); err != nil {
		t.Fatal(err)
	}
	profile, _ := readJSONObject(files[2])
	sealed := "__sealed__:v1:c2VhbGVk"
	profile[guiKey] = sealed
	raw, _ := json.Marshal(profile)
	putClaudeFixture(t, files[2], string(raw))
	_, third := guiConfigDirs()
	log := filepath.Join(third, "logs", "main.log")
	putClaudeFixture(t, log, pickerStart+pickerOK)
	app.env.watchClaudePicker = true
	app.env.LaunchGUI = func(string, string, string) error {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.WriteString(pickerStart + pickerOK + "[custom-3p] Credentials read failed: private-value\n")
		return err
	}
	if err := app.DesktopAction(open); err != nil {
		t.Fatal(err)
	}
	if v := app.getView(); v.NoticeTone != "info" {
		t.Fatal("claimed immediate launch success")
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) && app.getView().NoticeTone == "info" {
		time.Sleep(20 * time.Millisecond)
	}
	if v := app.getView(); v.NoticeTone != "warning" || !strings.Contains(v.Notice, "凭据") || strings.Contains(v.Notice, "private-value") {
		t.Fatal("missing sanitized warning", v.Notice)
	}
	requireClaudeFile(t, files[2], string(raw))
	app.syncDesktopCatalog("claude", fakeKey)
	requireClaudeFile(t, files[2], string(raw))
	app.env.watchClaudePicker = false
	app.env.guiRunning = func(string) bool { return true }
	if err := app.DesktopAction(open); !errors.Is(err, errGUIInUse) {
		t.Fatal("refreshed credential while running", err)
	}
	requireClaudeFile(t, files[2], string(raw))
	app.env.guiRunning = func(string) bool { return false }
	if err := app.DesktopAction(open); err != nil {
		t.Fatal(err)
	}
	profile, _ = readJSONObject(files[2])
	if profile[guiKey] != fakeKey {
		t.Fatal("unreadable seal not replaced on clean online launch")
	}
}

func TestClaudePickerWatchIgnoresStaleResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "logs", "main.log")
		putClaudeFixture(t, path, pickerStart+pickerOK)
		app := newApp(Env{})
		start := func() *claudePickerWatch {
			w := &claudePickerWatch{stop: make(chan struct{}), cursor: captureClaudePickerLog(dir), expected: 37}
			app.beginClaudePickerWatch(w)
			return w
		}
		start()
		time.Sleep(16 * time.Second)
		if v := app.getView(); v.NoticeTone != "info" || !strings.Contains(v.Notice, "未收到") {
			t.Fatal("reused old session", v.Notice)
		}
		stale := start()
		app.setView(View{Screen: "confirm", Line: "keep"})
		app.finishClaudePickerWatch(stale, claudePickerResult{Kind: "empty"})
		if app.getView().Line != "keep" {
			t.Fatal("unexpected dialog replacement")
		}
		start()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString(pickerStart + pickerOK); err != nil {
			t.Fatal(err)
		}
		f.Close()
		time.Sleep(2 * time.Second)
		if v := app.getView(); v.NoticeTone != "success" || !strings.Contains(v.Notice, "37 款") {
			t.Fatal(v.Notice)
		}
		stale = start()
		app.invalidateConnectionData()
		app.finishClaudePickerWatch(stale, claudePickerResult{Kind: "loaded", Count: 37})
		if app.getView().NoticeTone == "success" {
			t.Fatal("published a previous connection's result")
		}
	})
	for _, got := range []claudePickerResult{{Kind: "loaded", Count: 2}, {Kind: "empty"}, {Kind: "other-source"}, {Kind: "config"}, {Kind: "rejected"}} {
		if tone, _ := claudePickerNotice(got, 37); tone != "warning" {
			t.Fatal("missing warning", got.Kind)
		}
	}
}

func TestClaudeDesktopLaterProfileSurvivesRestore(t *testing.T) {
	app, files, launches := claudeLaunchFixture(t)
	open := DesktopRequest{Action: "launch-gui", Agent: "claude"}
	if err := app.DesktopAction(open); err != nil {
		t.Fatal(err)
	}
	const other = "11111111-0000-0000-0000-000000000001"
	const remote = "https://external.invalid/bootstrap"
	putClaudeFixture(t, files[3], fmt.Sprintf(`{"entries":[{"id":%q,"name":"keep"},{"id":%q,"name":"接上AI"}],"appliedId":%q,"hybridPointer":{"bootstrapUrl":%q}}`, other, desktopProfileID, other, remote))
	putClaudeFixture(t, files[1], `{"deploymentMode":"3p","userSetting":"after"}`)
	if err := app.DesktopAction(open); err != nil || app.getView().guiSwitch == nil || *launches != 1 {
		t.Fatal("replaced later user selection", err)
	}
	open.Confirm = true
	if err := app.DesktopAction(open); err != nil || *launches != 2 {
		t.Fatal(err)
	}
	if err := restoreDesktopGUI(); err != nil {
		t.Fatal(err)
	}
	meta, err := readJSONObject(files[3])
	if err != nil || meta["appliedId"] != other || meta["hybridPointer"].(map[string]any)["bootstrapUrl"] != remote || len(meta["entries"].([]any)) != 1 {
		t.Fatal("lost subsequent selection")
	}
	v, err := readJSONObject(files[1])
	if err != nil || v["userSetting"] != "after" || v["deploymentMode"] != nil {
		t.Fatal("lost a later setting or left managed state")
	}
	if _, err := os.Stat(files[2]); !os.IsNotExist(err) {
		t.Fatal("kept a gateway credential")
	}
}
