package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errGUIStartItemMissing = errors.New("Windows 找不到桌面启动项（code 2）")
var errGUIProbe = errors.New("暂时无法确认桌面版的安装和运行状态。请稍后重新检查，无需重复安装。")

type guiInfo struct {
	External      bool   `json:"-"`
	PackageName   string `json:"packageName,omitempty"`
	Publisher     string `json:"publisher,omitempty"`
	PackageStatus string `json:"packageStatus,omitempty"`
	Path          string `json:"path"`
	Version       string `json:"version"`
	Family        string `json:"family"`
	AppID         string `json:"appId"` // manifest Application Id; with Family it forms the shell-activation target
}

func (g guiInfo) registrationIssue() bool {
	return g.PackageStatus != "" && !strings.EqualFold(g.PackageStatus, "Ok")
}

type guiRelease struct{ URL, FallbackURL, SHA256, SHA1, Version, Format string }
type caskRelease struct {
	Version    string `json:"version"`
	URL        string `json:"url"`
	SHA256     string `json:"sha256"`
	Variations map[string]struct {
		URL     string `json:"url"`
		SHA256  string `json:"sha256"`
		Version string `json:"version"`
	} `json:"variations"`
}

const storeUnavailableWindow = 5 * time.Minute

func guiPlatformKey(goos, arch, agent string) (string, string, error) {
	osToken := map[string]string{"windows": "win", "darwin": "mac"}[goos]
	archToken := map[string]string{"amd64": "x64", "arm64": "arm64"}[arch]
	if goos == "darwin" && arch == "amd64" {
		archToken = "intel"
	}
	format := "dmg"
	if goos == "windows" {
		format = "msix"
	}
	if osToken == "" || archToken == "" || !validAgent(agent) {
		return "", "", errInstallDependency
	}
	// Claude macOS archive on agentsmirror is a single Universal DMG at /latest/mac.
	if agent == "claude" && goos == "darwin" {
		return "mac", format, nil
	}
	return osToken + "-" + archToken, format, nil
}

type guiMirrorConfig struct {
	Primary  map[string]map[string]string
	Fallback map[string]map[string]string
}

func parseGUIMirrorConfig(r io.Reader) *guiMirrorConfig {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&raw); err != nil || len(raw) == 0 {
		return nil
	}
	cfg := &guiMirrorConfig{
		Primary:  map[string]map[string]string{},
		Fallback: map[string]map[string]string{},
	}
	for k, v := range raw {
		if k == "fallback" {
			var fb map[string]map[string]string
			if json.Unmarshal(v, &fb) == nil {
				cfg.Fallback = fb
			}
			continue
		}
		var agentMap map[string]string
		if json.Unmarshal(v, &agentMap) == nil && len(agentMap) > 0 {
			cfg.Primary[k] = agentMap
		}
	}
	if len(cfg.Primary) == 0 && len(cfg.Fallback) == 0 {
		return nil
	}
	return cfg
}

const (
	guiMirrorFetchTimeout = 6 * time.Second
	guiMirrorSuccessTTL   = 5 * time.Minute
	guiMirrorFailureTTL   = 3 * time.Second
)

// loadGUIMirrorConfig fetches the optional operator-maintained JSON file at
// <origin>/client-dist/gui-mirrors.json (6s timeout; 5m cache for 200/404, short
// 3s cache for transient network/5xx errors, never cached on context cancellation).
// Top-level agent maps act as primary acceleration mirrors (e.g. Cloudflare R2 / COS / OSS),
// while the optional "fallback" object provides a zero-cost backup behind platform CDNs
// (such as Microsoft's China CDN on Windows). OS signature verification stays mandatory.
func (m *toolManager) loadGUIMirrorConfig(ctx context.Context) *guiMirrorConfig {
	origin := strings.TrimRight(strings.TrimSpace(m.origin), "/")
	if origin == "" {
		return nil
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		m.mirrorMu.Lock()
		ttl := m.mirrorCacheTTL
		if ttl <= 0 {
			ttl = guiMirrorSuccessTTL
		}
		if !m.mirrorCheckedAt.IsZero() && time.Since(m.mirrorCheckedAt) < ttl {
			cfg := m.mirrorCache
			m.mirrorMu.Unlock()
			return cfg
		}
		if wait := m.mirrorLoading; wait != nil {
			m.mirrorMu.Unlock()
			select {
			case <-wait:
				// The owner may have canceled; recheck before taking over.
				continue
			case <-ctx.Done():
				return nil
			}
		}
		m.mirrorLoading = make(chan struct{})
		break
	}
	defer func() {
		m.mirrorMu.Lock()
		close(m.mirrorLoading)
		m.mirrorLoading = nil
		m.mirrorMu.Unlock()
	}()
	fetchTimeout := m.mirrorFetchTimeout
	if fetchTimeout <= 0 {
		fetchTimeout = guiMirrorFetchTimeout
	}
	failureTTL := m.mirrorFailureTTL
	if failureTTL <= 0 {
		failureTTL = guiMirrorFailureTTL
	}
	m.mirrorMu.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, origin+"/client-dist/gui-mirrors.json", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "JieshangAI-Installer/0.2")
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 systemAwareProxy,
			ResponseHeaderTimeout: fetchTimeout,
			TLSHandshakeTimeout:   fetchTimeout,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	var cfg *guiMirrorConfig
	cacheTTL := failureTTL
	if err == nil {
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK:
			cfg = parseGUIMirrorConfig(resp.Body)
			if cfg != nil {
				cacheTTL = guiMirrorSuccessTTL
			}
		case http.StatusNotFound:
			cacheTTL = guiMirrorSuccessTTL
		}
	}
	if ctx.Err() == nil {
		m.mirrorMu.Lock()
		m.mirrorCache = cfg
		m.mirrorCheckedAt = time.Now()
		m.mirrorCacheTTL = cacheTTL
		m.mirrorMu.Unlock()
	}
	return cfg
}

func (m *toolManager) overrideGUIRelease(ctx context.Context, agent string) (guiRelease, bool) {
	key, format, err := guiPlatformKey(m.goos, m.arch, agent)
	if err != nil {
		return guiRelease{}, false
	}
	cfg := m.loadGUIMirrorConfig(ctx)
	if cfg == nil {
		return guiRelease{}, false
	}
	return pickOverrideRelease(cfg.Primary, agent, key, format)
}

func (m *toolManager) fallbackOverrideGUIRelease(ctx context.Context, agent string) (guiRelease, bool) {
	key, format, err := guiPlatformKey(m.goos, m.arch, agent)
	if err != nil {
		return guiRelease{}, false
	}
	cfg := m.loadGUIMirrorConfig(ctx)
	if cfg == nil {
		return guiRelease{}, false
	}
	return pickOverrideRelease(cfg.Fallback, agent, key, format)
}

func pickOverrideRelease(cfg map[string]map[string]string, agent, key, format string) (guiRelease, bool) {
	if cfg == nil {
		return guiRelease{}, false
	}
	agentMap := cfg[agent]
	if agentMap == nil {
		return guiRelease{}, false
	}
	raw := strings.TrimSpace(agentMap[key])
	if raw == "" && strings.HasPrefix(key, "mac-") {
		raw = strings.TrimSpace(agentMap["mac"])
	}
	if !allowedOverrideMirrorURL(raw) {
		return guiRelease{}, false
	}
	if u, err := url.Parse(raw); err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".zip") {
		format = "zip"
	}
	return guiRelease{URL: raw, Format: format}, true
}

func isZIPFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	n, err := io.ReadFull(f, magic[:])
	return err == nil && n == 4 && magic[0] == 'P' && magic[1] == 'K' && (magic[2] == 3 || magic[2] == 5 || magic[2] == 7) && (magic[3] == 4 || magic[3] == 6 || magic[3] == 8)
}

func (m *toolManager) overrideDownloader() *toolDownloader {
	m.overrideOnce.Do(func() {
		m.overrideDownload = &toolDownloader{
			client: newDownloadClientWithAllow(allowedOverrideMirrorURL),
			cache:  m.download.cache,
			allow:  allowedOverrideMirrorURL,
			slots:  m.download.slots,
		}
	})
	return m.overrideDownload
}

// winget 1.9.x accepts --name for source list. The --source option belongs to
// install/search and makes source probing fail before the Store is queried.
func wingetStoreProbeArgs() []string {
	return []string{"source", "list", "--name", "msstore"}
}

// A failed Store probe is remembered briefly so a retry can move to the
// official package path instead of making the user wait through the same
// unavailable source again. The marker expires automatically.
func (m *toolManager) storeUnavailableFor(agent string) bool {
	m.mu.Lock()
	until := m.storeUnavailable[agent]
	m.mu.Unlock()
	return until.After(time.Now())
}

// Cache only a missing client/source or a timed-out probe. A package failure
// (including disk, permissions, registration and cancellation) is local.
func (m *toolManager) recordStoreResult(agent, code string, success bool) {
	if success {
		m.clearStoreUnavailable(agent)
	} else if code == "unavailable" || code == "source-unavailable" {
		m.markStoreUnavailable(agent)
	}
}

func (m *toolManager) markStoreUnavailable(string) {
	until := time.Now().Add(storeUnavailableWindow)
	for _, agent := range []string{"claude", "codex"} {
		m.mu.Lock()
		if m.storeUnavailable == nil {
			m.storeUnavailable = map[string]time.Time{}
		}
		m.storeUnavailable[agent] = until
		m.mu.Unlock()
		_ = os.MkdirAll(filepath.Join(m.root, agent), 0700)
		_ = writePrivateFile(filepath.Join(m.root, agent, "gui-store-unavailable-until"), []byte(until.UTC().Format(time.RFC3339)))
	}
}

func (m *toolManager) clearStoreUnavailable(string) {
	for _, agent := range []string{"claude", "codex"} {
		m.mu.Lock()
		delete(m.storeUnavailable, agent)
		m.mu.Unlock()
		_ = os.Remove(filepath.Join(m.root, agent, "gui-store-unavailable-until"))
	}
}

// Space for the download plus the unpacked app, checked before a long transfer
// instead of failing at deployment. Sizes follow the 2026-11 packages.
func checkGUIDisk(agent, dir string, free func(string) (int64, error)) error {
	need := int64(3 << 29)
	if agent == "codex" {
		need = 3 << 30
	}
	available, err := free(dir)
	if err != nil || available >= need {
		return nil
	}
	return processFailure("verify", "local", "0x80070070", errors.New("not enough disk space"))
}

func guiAppNames(agent string) []string {
	if agent == "codex" {
		return []string{"ChatGPT.app", "Codex.app"}
	}
	return []string{"Claude.app"}
}

func findGUIApp(dir, agent string) string {
	for _, name := range guiAppNames(agent) {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && st.IsDir() {
			return name
		}
	}
	return ""
}

func (m *toolManager) cask(ctx context.Context, agent string) (guiRelease, error) {
	token := "claude"
	if agent == "codex" {
		token = "chatgpt"
	}
	var c caskRelease
	var err error
	for _, base := range []string{"https://mirrors.tuna.tsinghua.edu.cn/homebrew-bottles/api/cask/", "https://formulae.brew.sh/api/cask/"} {
		err = m.download.metadata(ctx, base+token+".json", &c)
		if err == nil {
			break
		}
	}
	if err != nil {
		return guiRelease{}, err
	}
	// API defaults to Apple Silicon. Intel variants have unprefixed OS keys.
	if m.arch == "amd64" {
		for _, key := range []string{"tahoe", "sequoia", "sonoma", "ventura"} {
			if v, ok := c.Variations[key]; ok {
				c.URL = v.URL
				c.SHA256 = v.SHA256
				if v.Version != "" {
					c.Version = v.Version
				}
				break
			}
		}
	}
	if !allowedDownloadURL(c.URL) || c.Version == "" {
		return guiRelease{}, errors.New("没有找到适合这台电脑的官方桌面版")
	}
	if m.arch == "amd64" && strings.Contains(c.URL, "arm64") {
		return guiRelease{}, errors.New("官方清单暂未提供 Intel 桌面版")
	}
	sha := c.SHA256
	if sha == "no_check" {
		sha = ""
	}
	if sha != "" && len(sha) != 64 {
		return guiRelease{}, errors.New("无效的桌面版校验信息")
	}
	format := "dmg"
	if strings.Contains(c.URL, ".zip") {
		format = "zip"
	}
	return guiRelease{URL: c.URL, SHA256: sha, Version: strings.Split(c.Version, ",")[0], Format: format}, nil
}
func newerVersion(a, b string) bool {
	clean := func(v string) []int {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if fields := strings.Fields(v); len(fields) > 0 {
			v = fields[0]
		}
		parts := strings.Split(v, ".")
		out := make([]int, 4)
		for i := 0; i < len(parts) && i < 4; i++ {
			out[i], _ = strconv.Atoi(parts[i])
		}
		return out
	}
	if a == "" {
		return false
	}
	if b == "" {
		return true
	}
	x, y := clean(a), clean(b)
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

// The desktop-app check starts PowerShell, which a slow VM needs well over
// the old 6s for; a failed check keeps the last result.
const guiProbeTimeout = 30 * time.Second

func (m *toolManager) refreshGUI(ctx context.Context, agent string) {
	m.mu.Lock()
	for {
		// Repair in Windows Settings can finish within the normal 30s TTL.
		// Do not reuse a pre-repair result for a new check. Concurrent callers
		// still share the in-flight probe.
		at := m.guiProbed[agent]
		s := m.states[agent]
		// The installer owns the preflight and final checks. Don't publish
		// an intermediate registry state while a deployment is in progress.
		if ctx.Err() != nil || s.GUIInstall != nil && s.GUIInstall.Status == "running" ||
			freshToolProbe(at) && (m.goos != "windows" || !s.needsGUIRecheck() || time.Since(at) < 5*time.Second) {
			m.mu.Unlock()
			return
		}
		wait := m.guiProbing[agent]
		if wait == nil {
			break
		}
		m.mu.Unlock()
		select {
		case <-wait.done:
			// An inconclusive lookup is still the result for this group.
			// Do not retry once per waiter or cache the failure for a later click.
			if wait.applied {
				return
			}
			m.mu.Lock()
		case <-ctx.Done():
			return
		}
	}
	if m.guiProbing == nil {
		m.guiProbing = make(map[string]*toolProbe)
	}
	probe := &toolProbe{done: make(chan struct{})}
	m.guiProbing[agent] = probe
	installed := m.states[agent].GUIInstalled
	m.mu.Unlock()
	defer close(probe.done)

	started := time.Now()
	info, err := m.probeDesktop(ctx, agent, installed)
	m.mu.Lock()
	if m.guiProbing[agent] != probe {
		m.mu.Unlock()
		return
	}
	delete(m.guiProbing, agent)
	if err == nil && ctx.Err() == nil {
		m.recordGUILocked(agent, info)
		probe.applied = true
	} else if !errors.Is(ctx.Err(), context.Canceled) {
		m.markGUIProbeFailedLocked(agent)
		probe.applied = true
	}
	m.mu.Unlock()
	m.diagnostic(agent, "gui", "probe", "local", fmt.Sprintf("elapsed_ms=%d", time.Since(started).Milliseconds()), err)
	if err == nil && ctx.Err() == nil {
		m.saveInspection(agent, "gui")
		if agent == "claude" && m.goos == "windows" && info.Path != "" {
			_ = m.checkWorkspace(ctx, false, false)
		}
	}
}

func isManagedGUIPath(goos, p string) bool {
	if p == "" {
		return false
	}
	if goos == "darwin" {
		return pathInside(homeDir(), p)
	}
	return true
}

func (m *toolManager) recordGUI(agent string, info guiInfo) {
	m.mu.Lock()
	delete(m.guiProbing, agent)
	m.recordGUILocked(agent, info)
	m.mu.Unlock()
	m.saveInspection(agent, "gui")
}

func (m *toolManager) markGUIProbeFailedLocked(agent string) {
	s := m.states[agent]
	s.GUIProbeFailed = true
	m.states[agent] = s
	delete(m.guiProbed, agent)
}

func (m *toolManager) recordGUILocked(agent string, info guiInfo) {
	if m.guiProbed == nil {
		m.guiProbed = make(map[string]time.Time)
	}
	m.guiProbed[agent] = time.Now()
	s := m.states[agent]
	if info.Path == "" || info.Version != s.GUIVersion {
		s.RuntimeVersion, s.RuntimeAt = "", ""
	}
	s.GUIInstalled = info.Path != ""
	s.guiPackage = msixIdentity{Name: info.PackageName, Publisher: info.Publisher}
	s.GUIProbeFailed = false
	s.GUIRegistrationIssue = info.registrationIssue()
	s.GUIExternal = s.GUIInstalled && (info.External || !isManagedGUIPath(m.goos, info.Path))
	s.GUIVersion = info.Version
	s.GUIInspected = true
	if s.GUIInstalled {
		s.Note = ""
	}
	m.states[agent] = s
}

// inspect probes both assistants at once; each probe spawns processes that
// take seconds, and running them in turn doubled the wait before cards settled.
func (m *toolManager) inspect() {
	m.inspectContext(context.Background())
}

func (m *toolManager) inspectContext(ctx context.Context) {
	var wg sync.WaitGroup
	for _, agent := range []string{"claude", "codex"} {
		wg.Go(func() { m.cliReadyContext(ctx, agent) })
		wg.Go(func() {
			probeCtx, cancel := context.WithTimeout(ctx, guiProbeTimeout)
			defer cancel()
			m.refreshGUI(probeCtx, agent)
		})
	}
	wg.Wait()
	m.inspectRuntime(ctx)
}

func isToolUpdate(component string) bool {
	return component == "update" || component == "update-cli" || component == "update-gui"
}

func (s ToolStatus) updatable(kind string) bool {
	if kind == "cli" {
		return s.CLIInstalled && !s.CLIExternal && !s.CLIProbeFailed && s.CLIVersion != "" && newerVersion(s.LatestCLI, s.CLIVersion)
	}
	return kind == "gui" && s.GUIInstalled && !s.GUIExternal && !s.GUIProbeFailed && !s.GUIRegistrationIssue &&
		s.GUIVersion != "" && newerVersion(s.LatestGUI, s.GUIVersion)
}

func (m *toolManager) install(ctx context.Context, agent, component string, progress func(string)) error {
	if !validAgent(agent) {
		return errors.New("unsupported application")
	}
	update := isToolUpdate(component)
	if !update {
		m.invalidateProbes(agent)
	}
	// Pin the same target for the installer, the stored operation, and the
	// verification. A background update check may discover a newer release.
	st := m.state(agent)
	run := func(kind, prefix string) error {
		target := ""
		if update {
			if !st.updatable(kind) {
				return nil
			}
			target = st.LatestGUI
			if kind == "cli" {
				target = st.LatestCLI
			}
		}
		m.beginComponent(agent, kind, target)
		report := func(line string) {
			m.component(agent, kind, "running", line, nil)
			if progress != nil {
				progress(prefix + line)
			}
		}
		var err error
		if kind == "cli" {
			err = m.installCLI(ctx, agent, update, report)
		} else {
			err = m.installGUI(ctx, agent, target, report)
		}
		m.componentError(agent, kind, err)
		return err
	}
	switch component {
	case "cli":
		return run("cli", "")
	case "gui":
		return run("gui", "桌面版 · ")
	}
	var wg sync.WaitGroup
	var cliErr, guiErr error
	if component != "update-gui" {
		wg.Go(func() { cliErr = run("cli", "CLI · ") })
	}
	if component != "update-cli" {
		wg.Go(func() { guiErr = run("gui", "桌面版 · ") })
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var failures []string
	if cliErr != nil {
		failures = append(failures, "CLI")
	}
	if guiErr != nil {
		failures = append(failures, "桌面版")
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s没有完成：%w", strings.Join(failures, "、"), errors.Join(cliErr, guiErr))
	}
	return nil
}

func (m *toolManager) checkUpdates(ctx context.Context) error {
	// Each installed component gets its own budget. A slow Store or npm
	// mirror must not prevent the other three results from appearing.
	var wg sync.WaitGroup
	var failures [4]error
	for i, agent := range []string{"claude", "codex"} {
		wg.Go(func() {
			installed := m.inspectCLI(ctx, agent, true)
			if m.state(agent).CLIProbeFailed {
				failures[2*i] = errCLIProbe
				return
			}
			if !installed {
				return
			}
			r, err := m.latest(ctx, agent)
			failures[2*i] = err
			if err == nil {
				m.recordLatest(agent, r.Version, "")
			}
		})
		wg.Go(func() {
			m.mu.Lock()
			delete(m.guiProbed, agent)
			m.mu.Unlock()
			local, cancel := context.WithTimeout(ctx, guiProbeTimeout)
			m.refreshGUI(local, agent)
			cancel()
			s := m.state(agent)
			if s.GUIProbeFailed {
				failures[2*i+1] = errGUIProbe
				return
			}
			if !s.GUIInstalled {
				return
			}
			version, err := m.latestGUIVersion(ctx, agent)
			failures[2*i+1] = err
			if err == nil {
				m.recordLatest(agent, "", version)
			}
		})
	}
	wg.Wait()
	m.inspectRuntime(ctx)
	return errors.Join(failures[:]...)
}

func (m *toolManager) cliLaunchEntry(agent string) (toolEntry, bool) {
	m.mu.Lock()
	e, ok := m.entries[agent]
	m.mu.Unlock()
	if ok {
		if !pathInside(m.root, e.Program) || managedEntryPresence(e) != cliMissing {
			return e, true
		}
		// The entry disappeared inside the probe TTL. Read the current
		// receipt before handing a stale path to an external terminal.
		m.forgetCLIProbe(agent)
	}
	if !m.cliReady(agent) {
		return toolEntry{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok = m.entries[agent]
	return e, ok
}

func (m *toolManager) launchCLI(agent, secret string) error {
	e, ok := m.cliLaunchEntry(agent)
	if !ok {
		return errors.New("助手启动检查失败")
	}
	return launchToolTerminal(agent, e, secret, m.environment())
}

func (m *toolManager) launchGUI(agent, secret, origin string) error {
	ctx, cancel := context.WithTimeout(context.Background(), guiLookupTimeout(m.goos, agent, 10*time.Second))
	defer cancel()
	m.mu.Lock()
	before, at := m.states[agent], m.guiProbed[agent]
	m.mu.Unlock()
	info, e := m.probeDesktop(ctx, agent, before.GUIInstalled)
	// A launch can overlap a background check or an external update.
	// Publish only if the installation and last inspection are unchanged.
	m.mu.Lock()
	current, tracked := m.states[agent]
	deploying := current.GUIInstall != nil && current.GUIInstall.Status == "running"
	unchanged := !deploying && current.GUIInstall == before.GUIInstall && m.guiProbed[agent] == at
	failed := e != nil || ctx.Err() != nil
	if tracked && unchanged {
		if failed {
			m.markGUIProbeFailedLocked(agent)
		} else {
			delete(m.guiProbing, agent)
			m.recordGUILocked(agent, info)
		}
	}
	m.mu.Unlock()
	if failed || deploying || !unchanged && (current.GUIInstalled != (info.Path != "") || current.GUIVersion != info.Version) {
		return errGUIProbe
	}
	if tracked && unchanged {
		m.saveInspection(agent, "gui")
	}
	if info.Path == "" {
		return errors.New("请先安装桌面版")
	}
	// DesktopAction has already applied and checked the selected menu. A
	// second write here used to re-select profiles without a catalog.
	if !validAgent(agent) || secret == "" || (origin != ProductionOrigin && origin != TestOrigin) {
		return errors.New("请先接上这个助手")
	}
	env := m.environment()
	if agent == "codex" {
		env = append(env, "JIESHANGAI_CODEX_KEY="+secret)
	}
	err := startGUI(info, agent, env)
	if err != nil {
		m.diagnostic(agent, "gui", "launch", "local", fmt.Sprintf("version=%s family=%s appId=%s", info.Version, info.Family, info.AppID), err)
	}
	return err
}

type darwinGUIPrepared struct {
	AppPath string
	AppName string
	Version string
	Cleanup func()
}

type darwinGUICandidate struct {
	Source     string
	DiagSource string
	StartNote  string
	Resolve    func(ctx context.Context) (file string, rel guiRelease, ok bool, err error)
	Download   func(ctx context.Context, rel guiRelease) (string, error)
	Prepare    func(ctx context.Context, file string, rel guiRelease) (darwinGUIPrepared, error)
}

// selectDarwinGUICandidate walks macOS package sources in priority order
// (offline → primary mirror → fallback mirror → official Cask). During updates,
// a stale mirror package whose bundle version is below targetVersion is cleaned
// up and skipped so the updater falls back to the official vendor release instead
// of aborting until the next mirror sync.
func selectDarwinGUICandidate(
	ctx context.Context,
	targetVersion string,
	candidates []darwinGUICandidate,
	progress func(string),
	diag func(stage, source string, err error),
) (darwinGUIPrepared, string, error) {
	var lastErr error
	sawStaleVersion := false

	for i, c := range candidates {
		if ctx.Err() != nil {
			return darwinGUIPrepared{}, "", ctx.Err()
		}
		file, rel, ok, resolveErr := c.Resolve(ctx)
		if resolveErr != nil {
			if ctx.Err() != nil {
				return darwinGUIPrepared{}, "", ctx.Err()
			}
			if diag != nil {
				diag("metadata", c.DiagSource, resolveErr)
			}
			lastErr = resolveErr
			continue
		}
		if !ok {
			continue
		}
		if targetVersion != "" && strings.TrimSpace(rel.Version) != "" && !versionMeetsTarget(rel.Version, targetVersion) {
			err := fmt.Errorf("安装包版本 %s 低于目标版本 %s，已保留当前已安装版本", strings.TrimSpace(rel.Version), targetVersion)
			sawStaleVersion = true
			if diag != nil {
				diag("version-skip", c.DiagSource, err)
			}
			lastErr = err
			if i+1 < len(candidates) && progress != nil {
				progress("当前安装源版本较旧，正在切换下一安装源获取最新版……")
			}
			continue
		}
		if file == "" && c.Download != nil {
			if c.StartNote != "" && progress != nil {
				progress(c.StartNote)
			}
			dlFile, dlErr := c.Download(ctx, rel)
			if dlErr != nil {
				if ctx.Err() != nil {
					return darwinGUIPrepared{}, "", ctx.Err()
				}
				if diag != nil {
					diag("download", c.DiagSource, dlErr)
				}
				if localTransferFailure(dlErr) {
					return darwinGUIPrepared{}, "", dlErr
				}
				lastErr = dlErr
				continue
			}
			file = dlFile
		}
		prepared, prepErr := c.Prepare(ctx, file, rel)
		if prepErr != nil {
			if ctx.Err() != nil {
				return darwinGUIPrepared{}, "", ctx.Err()
			}
			if diag != nil {
				diag("verify", c.DiagSource, prepErr)
			}
			lastErr = prepErr
			continue
		}
		if targetVersion != "" && strings.TrimSpace(prepared.Version) != "" && !versionMeetsTarget(prepared.Version, targetVersion) {
			if prepared.Cleanup != nil {
				prepared.Cleanup()
			}
			err := fmt.Errorf("安装包版本 %s 低于目标版本 %s，已保留当前已安装版本", strings.TrimSpace(prepared.Version), targetVersion)
			sawStaleVersion = true
			if diag != nil {
				diag("version-skip", c.DiagSource, err)
			}
			lastErr = err
			if i+1 < len(candidates) && progress != nil {
				progress("当前镜像版本较旧，正在改从官方源获取最新版……")
			}
			continue
		}
		return prepared, c.Source, nil
	}

	if ctx.Err() != nil {
		return darwinGUIPrepared{}, "", ctx.Err()
	}
	if targetVersion != "" && sawStaleVersion {
		return darwinGUIPrepared{}, "", fmt.Errorf("可用安装源暂未提供目标版本 %s，已保留当前已安装版本", targetVersion)
	}
	if lastErr != nil {
		return darwinGUIPrepared{}, "", lastErr
	}
	return darwinGUIPrepared{}, "", errors.New("没有找到可用的官方桌面安装包")
}

func (m *toolManager) verifyGUIInstallState(agent string, update bool, targetVersion string) error {
	st := m.state(agent)
	if st.GUIRegistrationIssue {
		return errGUIRegistration
	}
	if !st.GUIInstalled {
		return errors.New("桌面版安装后未通过检测")
	}
	if update && targetVersion != "" && !versionMeetsTarget(st.GUIVersion, targetVersion) {
		got := st.GUIVersion
		if got == "" {
			got = "未知版本"
		}
		return fmt.Errorf("桌面版更新后实际版本为 %s，未达到目标版本 %s，已保留当前安装", got, targetVersion)
	}
	return nil
}

func (m *toolManager) installGUI(ctx context.Context, agent, targetVersion string, progress func(string)) (result error) {
	update := targetVersion != ""
	if err := waitForInstaller(ctx, &m.guiMu, progress, "正在等待另一项桌面版安装完成……"); err != nil {
		return err
	}
	defer m.guiMu.Unlock() // Windows deployments and application replacement are serialized.
	if m.goos == "windows" {
		defer func() {
			if result == nil {
				m.forgetMSIXRetry(agent)
			}
		}()
	}
	m.forgetGUIProbe(agent)
	info, e := m.probeDesktop(ctx, agent, update || m.state(agent).GUIInstalled)
	if e != nil {
		return e
	}
	if info.Path != "" || update {
		m.recordGUI(agent, info)
	}
	if info.registrationIssue() {
		return errGUIRegistration
	}
	if update {
		if info.Path == "" {
			return errGUIProbe
		}
		if info.Version == "" || info.External || !isManagedGUIPath(m.goos, info.Path) {
			return errors.New("无法确认桌面版的安装来源，已保留当前安装")
		}
		if !newerVersion(targetVersion, info.Version) {
			return m.verifyGUIInstallState(agent, true, targetVersion)
		}
	}
	if info.Path != "" && !update {
		m.workspaceHintAfterInstall(agent, progress)
		return nil
	}
	if err := checkGUIDisk(agent, homeDir(), freeDiskBytes); err != nil {
		return err
	}
	if err := m.installGUIPlatform(ctx, agent, update, targetVersion, progress); err != nil {
		if m.goos == "windows" && ctx.Err() == nil {
			return m.checkAppxResult(ctx, agent, targetVersion, err)
		}
		return err
	}
	m.forgetGUIProbe(agent)
	// Post-installation verification must come from a fresh successful
	// inspection, not from the preflight's cached version on probe timeout.
	deployed, err := m.probeDesktop(ctx, agent, true)
	if err != nil {
		return err
	}
	m.recordGUI(agent, deployed)
	if err := m.verifyGUIInstallState(agent, update, targetVersion); err != nil {
		return err
	}
	if agent == "claude" && m.goos == "windows" {
		_ = m.checkWorkspace(ctx, false, false)
	}
	if !update {
		m.workspaceHintAfterInstall(agent, progress)
	}
	return nil
}

// During a Store update or rollback, a registered app can disappear briefly.
// Confirm an unexpected empty result once within the original time budget.
// Never repeat the deployment itself, or treat a query error as an uninstall.
func (m *toolManager) probeDesktop(ctx context.Context, agent string, confirmMissing bool) (guiInfo, error) {
	probe := m.probeGUI
	if probe == nil {
		probe = inspectGUI
	}
	local, cancel := context.WithTimeout(ctx, guiProbeTimeout)
	defer cancel()
	info, err := probe(local, agent)
	if err == nil && info.Path == "" && confirmMissing && m.goos == "windows" {
		select {
		case <-local.Done():
		case <-time.After(500 * time.Millisecond):
			info, err = probe(local, agent)
		}
	}
	if ctx.Err() != nil {
		return guiInfo{}, ctx.Err()
	}
	if err != nil || local.Err() != nil {
		return guiInfo{}, errGUIProbe
	}
	return info, nil
}
func guiLookupTimeout(goos, agent string, fallback time.Duration) time.Duration {
	// Windows Appx discovery can take longer than five seconds on cold start.
	if goos == "windows" && validAgent(agent) {
		return guiProbeTimeout
	}
	return fallback
}

func (e *Env) guiProcessState(agent string) (bool, error) {
	if e.guiRunning != nil {
		return e.guiRunning(agent), nil
	}
	return inspectGUIProcess(e.GOOS, agent)
}

func inspectGUIProcess(goos, agent string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), guiLookupTimeout(goos, agent, 5*time.Second))
	defer cancel()
	info, err := inspectGUI(ctx, agent)
	if err != nil || ctx.Err() != nil {
		return false, errGUIProbe
	}
	return info.Path != "" && guiIsRunning(info), nil
}

// Keep writes and updates conservative when process inspection failed.
func (e *Env) guiBusy(agent string) bool {
	running, err := e.guiProcessState(agent)
	return running || err != nil
}
func (m *toolManager) managedCLIPath(agent string) string { return filepath.Join(m.root, "bin", agent) }
