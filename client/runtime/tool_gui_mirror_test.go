package clientruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestThirdPartyAgentsMirrorRemovedAndPlatformKeysValid(t *testing.T) {
	cases := []struct {
		goos, arch, agent, wantKey, wantFmt string
	}{
		{"darwin", "arm64", "claude", "mac", "dmg"},
		{"darwin", "amd64", "claude", "mac", "dmg"},
		{"windows", "amd64", "claude", "win-x64", "msix"},
		{"windows", "arm64", "claude", "win-arm64", "msix"},
		{"darwin", "arm64", "codex", "mac-arm64", "dmg"},
		{"darwin", "amd64", "codex", "mac-intel", "dmg"},
		{"windows", "amd64", "codex", "win-x64", "msix"},
		{"windows", "arm64", "codex", "win-arm64", "msix"},
	}
	for _, tc := range cases {
		key, format, err := guiPlatformKey(tc.goos, tc.arch, tc.agent)
		if err != nil {
			t.Fatalf("%+v: unexpected err %v", tc, err)
		}
		if key != tc.wantKey || format != tc.wantFmt {
			t.Fatalf("%+v: got (%q, %q), want (%q, %q)", tc, key, format, tc.wantKey, tc.wantFmt)
		}
	}

	for _, tc := range []struct{ goos, arch, agent string }{
		{"linux", "amd64", "claude"},
		{"windows", "amd64", "gemini"},
	} {
		if _, _, err := guiPlatformKey(tc.goos, tc.arch, tc.agent); err == nil {
			t.Fatalf("unsupported mirror target accepted: %+v", tc)
		}
	}

	// Third-party charity mirror domains must never be hardcoded or allowlisted.
	for _, blocked := range []string{
		"https://claudeapp.agentsmirror.com/latest/mac",
		"https://codexapp.agentsmirror.com/latest/win-x64",
		"https://codexapp-r2.agentsmirror.com/latest/mac-arm64",
		"https://claudeapp-r2.agentsmirror.com/latest/mac",
		"https://fgws3-ocloud.ihep.ac.cn/20830-codex/latest/win-x64",
		"https://agentsmirror.com/latest/mac",
	} {
		if allowedDownloadURL(blocked) {
			t.Fatalf("third-party charity mirror must be rejected: %s", blocked)
		}
	}
	if !allowedDownloadURL("https://registry.npmjs.org/@anthropic-ai/claude-code/latest") {
		t.Fatal("official npm registry fallback must be allowed")
	}
}

func TestOverrideGUIMirrorsJSONAndFallback(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/client-dist/gui-mirrors.json" {
			http.NotFound(w, r)
			return
		}
		hits++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"claude": map[string]string{
				"mac":     "https://dl.jieshangai.com/gui/claude/mac.zip",
				"win-x64": "http://insecure.example.com/claude.msix",
			},
			"codex": map[string]string{
				"mac-arm64": "https://dl.jieshangai.com/gui/codex/mac-arm64.zip",
			},
			"fallback": map[string]map[string]string{
				"claude": {
					"win-x64": "https://dl.jieshangai.com/gui/claude/win-x64.msix",
				},
				"codex": {
					"win-x64": "https://dl.jieshangai.com/gui/codex/win-x64.msix",
				},
			},
		})
	}))
	defer srv.Close()

	m := &toolManager{root: t.TempDir(), goos: "darwin", arch: "arm64", origin: srv.URL}
	rel, ok := m.overrideGUIRelease(context.Background(), "claude")
	if !ok || rel.URL != "https://dl.jieshangai.com/gui/claude/mac.zip" || rel.Format != "zip" {
		t.Fatalf("unexpected override result: ok=%v rel=%+v", ok, rel)
	}
	// Second call hits 5m cache without another network request.
	if _, ok := m.overrideGUIRelease(context.Background(), "claude"); !ok || hits != 1 {
		t.Fatalf("expected cached mirror config (hits=%d)", hits)
	}

	// Non-HTTPS URL in primary must be rejected; fallback HTTPS URL must still work and reuse cache.
	mWin := &toolManager{root: t.TempDir(), goos: "windows", arch: "amd64", origin: srv.URL}
	if _, ok := mWin.overrideGUIRelease(context.Background(), "claude"); ok {
		t.Fatal("expected http:// override URL to be rejected")
	}
	if rel, ok := mWin.fallbackOverrideGUIRelease(context.Background(), "claude"); !ok || rel.URL != "https://dl.jieshangai.com/gui/claude/win-x64.msix" {
		t.Fatalf("expected claude win-x64 fallback mirror, got ok=%v rel=%+v", ok, rel)
	}
	if rel, ok := mWin.fallbackOverrideGUIRelease(context.Background(), "codex"); !ok || rel.URL != "https://dl.jieshangai.com/gui/codex/win-x64.msix" {
		t.Fatalf("expected codex win-x64 fallback mirror, got ok=%v rel=%+v", ok, rel)
	}

	// Missing 404 file silently falls back without error.
	emptySrv := httptest.NewServer(http.NotFoundHandler())
	defer emptySrv.Close()
	m404 := &toolManager{root: t.TempDir(), goos: "darwin", arch: "arm64", origin: emptySrv.URL}
	if _, ok := m404.overrideGUIRelease(context.Background(), "claude"); ok {
		t.Fatal("expected 404 mirror config to return ok=false")
	}
}

func TestLoadGUIMirrorConfigRecoversAfterTransientFailureAndCancel(t *testing.T) {
	var hits atomic.Int32
	var failMode atomic.Int32 // 1 = 503 error, 0 = 200 OK
	failMode.Store(1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/client-dist/gui-mirrors.json" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if failMode.Load() == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"claude": map[string]string{
				"mac": "https://dl.jieshangai.com/gui/claude/mac.zip",
			},
		})
	}))
	defer srv.Close()

	m := &toolManager{
		root:             t.TempDir(),
		goos:             "darwin",
		arch:             "arm64",
		origin:           srv.URL,
		mirrorFailureTTL: 25 * time.Millisecond,
	}

	// 1. Cancelled context must never poison the cache.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := m.overrideGUIRelease(canceledCtx, "claude"); ok {
		t.Fatal("expected canceled fetch to return ok=false")
	}

	// 2. Transient 503 returns nil and deduplicates immediate consecutive lookup,
	//    but recovers quickly instead of caching nil for 5 minutes.
	if _, ok := m.overrideGUIRelease(context.Background(), "claude"); ok {
		t.Fatal("expected 503 to return ok=false")
	}
	hitsAfterFail := hits.Load()
	if _, ok := m.fallbackOverrideGUIRelease(context.Background(), "claude"); ok {
		t.Fatal("expected cached transient failure during same attempt")
	}
	if hits.Load() != hitsAfterFail {
		t.Fatalf("expected short failure TTL to deduplicate immediate retry: hits %d -> %d", hitsAfterFail, hits.Load())
	}

	failMode.Store(0)
	m.mirrorMu.Lock()
	m.mirrorCheckedAt = time.Now().Add(-time.Hour)
	m.mirrorMu.Unlock()

	rel, ok := m.overrideGUIRelease(context.Background(), "claude")
	if !ok || rel.URL != "https://dl.jieshangai.com/gui/claude/mac.zip" {
		t.Fatalf("expected mirror config to recover after transient failure, got ok=%v rel=%+v", ok, rel)
	}
}

func TestUpdateAvailableSkipsExternalUnmanagedInstalls(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	m := newToolManager()
	m.goos = "darwin"
	m.put(ToolStatus{
		Agent:        "claude",
		CLIInstalled: true,
		CLIExternal:  true,
		CLIVersion:   "2.0.0",
		LatestCLI:    "2.1.0",
		GUIInstalled: true,
		GUIExternal:  true,
		GUIVersion:   "4.0.0",
		LatestGUI:    "7.0.0",
	})
	m.put(ToolStatus{
		Agent:        "codex",
		CLIInstalled: true,
		CLIExternal:  false,
		CLIVersion:   "0.160.0",
		LatestCLI:    "0.172.0",
		GUIInstalled: true,
		GUIExternal:  true,
		GUIVersion:   "26.1.0",
		LatestGUI:    "26.2.0",
	})
	snap := m.snapshot()
	if snap[0].UpdateAvailable {
		t.Fatalf("unmanaged claude must not advertise one-click update: %+v", snap[0])
	}
	if !snap[1].UpdateAvailable {
		t.Fatalf("managed codex CLI must advertise one-click update: %+v", snap[1])
	}
	if isManagedGUIPath("darwin", "/Applications/Claude.app") {
		t.Fatal("/Applications/Claude.app must not be treated as managed")
	}
	if !isManagedGUIPath("darwin", filepath.Join(home, "Applications", "Claude.app")) {
		t.Fatal("~/Applications/Claude.app must be treated as managed")
	}
}

func TestToolDownloadReportsPercentageProgress(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 256<<10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	d := &toolDownloader{
		client: srv.Client(),
		cache:  t.TempDir(),
		allow:  func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") },
	}
	var lines []string
	if _, err := d.file(context.Background(), srv.URL+"/pkg.dmg", "", func(s string) {
		lines = append(lines, s)
	}); err != nil {
		t.Fatal(err)
	}
	foundPct := false
	for _, line := range lines {
		if strings.Contains(line, "%）") && strings.Contains(line, "MB/s") {
			foundPct = true
			break
		}
	}
	if !foundPct {
		t.Fatalf("expected percentage + speed progress line, got %v", lines)
	}
}

func TestConnectKeepsExistingCLIAndInstallsGUIOnlyOnRequest(t *testing.T) {
	g := &fakeGW{models: 200}
	base := g.handler()
	var probes atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			probes.Add(1)
		}
		if r.URL.Path == "/api/install/catalog" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"enabled":false,"models":[]}}`))
			return
		}
		if r.URL.Path == "/api/install/tier" && r.Method == http.MethodPut {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"tier": "economy",
					"tiers": []map[string]any{
						{"name": "economy", "label": "省钱"},
						{"name": "balanced", "label": "均衡", "recommended": true},
					},
				},
			})
			return
		}
		base.ServeHTTP(w, r)
	}))
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)

	var mu sync.Mutex
	installedComponent := ""
	installDone := make(chan struct{})
	a.env.ToolSnapshot = func() []ToolStatus {
		return []ToolStatus{
			{Agent: "claude", CLIInstalled: true, GUIAvailable: true, GUIInspected: true, GUIInstalled: false},
		}
	}
	a.env.InstallDesktop = func(ctx context.Context, agent, component string, progress func(string)) error {
		mu.Lock()
		installedComponent = agent + ":" + component
		mu.Unlock()
		close(installDone)
		return nil
	}

	if err := a.DesktopAction(DesktopRequest{Action: "connect-ticket", Agent: "claude", Ticket: "goodticket123"}); err != nil {
		t.Fatal(err)
	}
	a.installMu.Lock()
	automatic := a.installations["claude"]
	a.installMu.Unlock()
	if automatic != nil || strings.Contains(a.getView().Notice, "安装官方桌面版") {
		t.Fatal("connecting an existing CLI implicitly installed a desktop")
	}
	if err := a.DesktopAction(DesktopRequest{Action: "install-suite", Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	waitDesktopRead(t, installDone)
	a.installMu.Lock()
	op := a.installations["claude"]
	a.installMu.Unlock()
	waitDesktopRead(t, op.done)
	if got := probes.Load(); got != 1 {
		t.Fatalf("new connection ran %d model probes, want 1", got)
	}
	mu.Lock()
	gotComp := installedComponent
	mu.Unlock()
	if gotComp != "claude:gui" {
		t.Fatalf("expected targeted install of claude:gui, got %q", gotComp)
	}
	if op.state.Component != "sync-pending" {
		t.Fatal("empty catalog reported ready")
	}

	// Include restart guidance without probing the desktop process for the notice.
	if err := a.DesktopAction(DesktopRequest{Action: "switch-tier", Agent: "claude", Tier: "economy"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.getView().Notice, "请退出并重新从接上AI打开") {
		t.Fatalf("expected running-GUI restart reminder on tier switch, got %q", a.getView().Notice)
	}
}

func TestAuditWaveAFixes(t *testing.T) {
	// #5: pick-work-dir, set-work-dir, open-pricing must succeed without Agent
	g := &fakeGW{models: 200}
	gw := httptest.NewServer(g.handler())
	defer gw.Close()
	a, home := testDesktopApp(t, gw)
	workDir := filepath.Join(home, "docs")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var openedURL string
	a.env.Open = func(target string) error {
		openedURL = target
		return nil
	}
	if err := a.DesktopAction(DesktopRequest{Action: "set-work-dir", WorkDir: workDir}); err != nil {
		t.Fatalf("set-work-dir without agent failed: %v", err)
	}
	if got := a.DesktopState().WorkDir; got != workDir {
		t.Fatalf("WorkDir = %q, want %q", got, workDir)
	}
	if err := a.DesktopAction(DesktopRequest{Action: "open-pricing"}); err != nil {
		t.Fatalf("open-pricing without agent failed: %v", err)
	}
	if !strings.HasSuffix(openedURL, "/models") {
		t.Fatalf("open-pricing opened %q, want /models", openedURL)
	}

	// #3: team workspace recharge opens /team instead of personal /account
	a.mu.Lock()
	a.workspace = &WorkspaceInfo{Kind: "team", Label: "机密内部科研团队", TeamID: 7}
	a.mu.Unlock()
	if err := a.DesktopAction(DesktopRequest{Action: "recharge"}); err != nil {
		t.Fatalf("team recharge failed: %v", err)
	}
	if !strings.HasSuffix(openedURL, "/team") {
		t.Fatalf("team recharge opened %q, want /team", openedURL)
	}

	// #22: sanitized support report must never leak internal team name
	if rep := a.supportReport(); strings.Contains(rep, "机密内部科研团队") || !strings.Contains(rep, "团队工作区") {
		t.Fatalf("supportReport leaked team name or missed workspace type: %s", rep)
	}

	// #19: ZIP URL with query params + ZIP magic byte detection
	rel, ok := pickOverrideRelease(map[string]map[string]string{
		"claude": {"mac": "https://cdn.example.com/Claude.zip?token=abc&sig=123"},
	}, "claude", "mac", "dmg")
	if !ok || rel.Format != "zip" {
		t.Fatalf("expected zip format for signed URL, got ok=%v rel=%+v", ok, rel)
	}
	zipFile := filepath.Join(home, "archive.bin")
	_ = os.WriteFile(zipFile, []byte{'P', 'K', 0x03, 0x04, 0x00, 0x00}, 0o600)
	if !isZIPFile(zipFile) {
		t.Fatal("isZIPFile failed to identify PK header")
	}

	// #21: onboarding backup & restore reverts false back to false and preserves user keys
	claudeJSON := filepath.Join(home, ".claude.json")
	_ = os.WriteFile(claudeJSON, []byte(`{"hasCompletedOnboarding":false,"mcpServers":{"keep":{"command":"x"}}}`), 0o600)
	if err := ensureClaudeOnboarding(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(claudeJSON)
	if !strings.Contains(string(raw), `"hasCompletedOnboarding": true`) {
		t.Fatalf("onboarding not set: %s", raw)
	}
	if err := restoreClaudeOnboarding(); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(claudeJSON)
	if !strings.Contains(string(raw), `"hasCompletedOnboarding": false`) || !strings.Contains(string(raw), `"keep"`) {
		t.Fatalf("onboarding restore failed: %s", raw)
	}
}

func TestWalletSwitchClearsUsageAndRejectsLateStaleResponse(t *testing.T) {
	personalKey := "sk-PERSONAL0123456789abcdef"
	teamKey := "sk-TEAMKEY0123456789abcdef"
	usageStarted := make(chan struct{})
	usageRelease := make(chan struct{})
	var personalRevoked bool
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/api/install/balance":
			mu.Lock()
			revoked := personalRevoked
			mu.Unlock()
			if auth == personalKey && revoked {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"success":false,"stopped":true}`))
				return
			}
			if auth == personalKey {
				_, _ = w.Write([]byte(`{"success":true,"data":{"balance_cny":10,"workspace":{"kind":"personal","label":"个人工作区"},"today":{"cost_cny":"1.00","requests":1,"tokens":100}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"balance_cny":99,"workspace":{"kind":"team","label":"团队A","team_id":9},"today":{"cost_cny":"0.00","requests":0,"tokens":0}}}`))
		case "/api/install/usage":
			if auth == personalKey {
				select {
				case <-usageStarted:
				default:
					close(usageStarted)
				}
				<-usageRelease
				_, _ = w.Write([]byte(`{"success":true,"data":{"range":"24h","cost_cny":"1.00","requests":1,"tokens":100,"heatmap":[],"logs":[]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"range":"24h","cost_cny":"0.00","requests":0,"tokens":0,"heatmap":[],"logs":[]}}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	release := sync.OnceFunc(func() { close(usageRelease) })
	defer release()
	a, _ := testDesktopApp(t, srv)
	if err := a.env.Write("claude", srv.URL, personalKey); err != nil {
		t.Fatal(err)
	}
	if err := a.env.Write("codex", srv.URL, teamKey); err != nil {
		t.Fatal(err)
	}
	a.desktopRefresh()
	if st := a.DesktopState(); st.Workspace == nil || st.Workspace.Kind != "personal" {
		t.Fatalf("expected personal workspace first, got %+v", st.Workspace)
	}

	// Start in-flight usage fetch for personal wallet, then revoke personal & switch to team wallet.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = a.fetchUsage("24h")
	}()
	waitDesktopRead(t, usageStarted)
	mu.Lock()
	personalRevoked = true
	mu.Unlock()
	a.desktopRefresh()
	release()
	waitDesktopRead(t, done)

	st := a.DesktopState()
	if st.Workspace == nil || st.Workspace.Kind != "team" {
		t.Fatalf("expected team workspace after personal revoked, got %+v", st.Workspace)
	}
	if st.Usage != nil {
		t.Fatalf("stale personal usage leaked onto team workspace: %+v", st.Usage)
	}
}

func TestOpenWebAndCodexSwitchAccount(t *testing.T) {
	g := &fakeGW{models: 200}
	gw := httptest.NewServer(g.handler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	var openedURL string
	a.env.Open = func(target string) error {
		openedURL = target
		return nil
	}

	// open-web for personal workspace -> /account
	if err := a.DesktopAction(DesktopRequest{Action: "open-web"}); err != nil {
		t.Fatalf("open-web personal failed: %v", err)
	}
	if !strings.HasSuffix(openedURL, "/account") {
		t.Fatalf("open-web personal opened %q, want /account", openedURL)
	}

	// open-web for team workspace -> /team
	a.mu.Lock()
	a.workspace = &WorkspaceInfo{Kind: "team", Label: "测试团队", TeamID: 5}
	a.mu.Unlock()
	if err := a.DesktopAction(DesktopRequest{Action: "open-web"}); err != nil {
		t.Fatalf("open-web team failed: %v", err)
	}
	if !strings.HasSuffix(openedURL, "/team") {
		t.Fatalf("open-web team opened %q, want /team", openedURL)
	}

	// switch-account when only Codex is connected -> agent=codex
	_ = a.env.Write("codex", gw.URL, "sk-CODEXONLY0123456789abcdef")
	if err := a.DesktopAction(DesktopRequest{Action: "switch-account"}); err != nil {
		t.Fatalf("switch-account failed: %v", err)
	}
	if !strings.Contains(openedURL, "agent=codex") || !strings.Contains(openedURL, "continue=1") {
		t.Fatalf("switch-account for codex-only opened %q, want agent=codex&continue=1", openedURL)
	}
}

func TestConcurrentMirrorIndexReadersShareOneRequest(t *testing.T) {
	var hits atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = w.Write([]byte(`{"claude":{"mac":"https://dl.jieshangai.com/gui/claude/mac.zip"}}`))
	}))
	defer srv.Close()
	m := &toolManager{goos: "darwin", arch: "arm64", origin: srv.URL}
	simultaneousChecks(t, started, release, func(ctx context.Context) {
		if m.loadGUIMirrorConfig(ctx) == nil {
			t.Error("reader missed shared result")
		}
	})
	if n := hits.Load(); n != 1 {
		t.Fatalf("fetched mirror index %d times", n)
	}
}
func TestCanceledMirrorLookupDoesNotBlockOtherReaders(t *testing.T) {
	started := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"claude":{"mac":"https://dl.jieshangai.com/gui/claude/mac.zip"}}`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := &toolManager{origin: srv.URL}
	done := make(chan struct{})
	go func() { defer close(done); m.loadGUIMirrorConfig(ctx) }()
	waitDesktopRead(t, started)
	canceled, stop := context.WithCancel(t.Context())
	stop()
	if m.loadGUIMirrorConfig(canceled) != nil {
		t.Fatal("canceled waiter used result")
	}
	cancel()
	waitDesktopRead(t, done)
	if m.loadGUIMirrorConfig(t.Context()) == nil || hits.Load() != 2 {
		t.Fatal("canceled reader poisoned cache")
	}
}
