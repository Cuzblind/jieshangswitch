package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

type ToolStatus struct {
	// From the latest live probe only. Do not export installation paths or
	// publisher details in the desktop state or persist them across boots.
	guiPackage           msixIdentity
	Workspace            *workspaceStatus `json:"workspace,omitempty"`
	Agent                string           `json:"agent"`
	CLIInstalled         bool             `json:"cliInstalled"`
	CLIProbeFailed       bool             `json:"cliProbeFailed,omitempty"` // Transient, never a negative installation receipt.
	GUIInstalled         bool             `json:"guiInstalled"`
	GUIRegistrationIssue bool             `json:"guiRegistrationIssue,omitempty"`
	GUIProbeFailed       bool             `json:"guiProbeFailed,omitempty"` // Transient. Never persist as a missing installation.
	CLIExternal          bool             `json:"cliExternal,omitempty"`
	GUIExternal          bool             `json:"guiExternal,omitempty"`
	CLIVersion           string           `json:"cliVersion,omitempty"`
	GUIVersion           string           `json:"guiVersion,omitempty"`
	RuntimeVersion       string           `json:"runtimeVersion,omitempty"`
	RuntimeAt            string           `json:"runtimeAt,omitempty"`
	LatestCLI            string           `json:"latestCli,omitempty"`
	LatestGUI            string           `json:"latestGui,omitempty"`
	GUIAvailable         bool             `json:"guiAvailable"`
	Note                 string           `json:"note,omitempty"`
	UpdateAvailable      bool             `json:"updateAvailable,omitempty"`
	Inspected            bool             `json:"inspected"`    // false until the first CLI probe finished
	GUIInspected         bool             `json:"guiInspected"` // false until the first desktop-app check finished
	CLIInstall           *ComponentStatus `json:"cliInstall,omitempty"`
	GUIInstall           *ComponentStatus `json:"guiInstall,omitempty"`
}

// Only callers already waiting on this probe share its result. Closing done
// publishes applied. A cancelled or invalidated probe lets a waiter take over.
type toolProbe struct {
	done    chan struct{}
	forced  bool
	applied bool
}

type toolManager struct {
	root, goos, arch   string
	origin             string
	download           *toolDownloader
	mu                 sync.Mutex
	latestMu           sync.Mutex
	runtimeMu          sync.Mutex
	workspaceMu        sync.Mutex
	inspectionMu       sync.Mutex
	nodeMu             sync.Mutex
	configOnce         sync.Once
	guiMu              sync.Mutex
	mirrorMu           sync.Mutex
	mirrorLoading      chan struct{}
	overrideOnce       sync.Once
	overrideDownload   *toolDownloader
	mirrorCache        *guiMirrorConfig
	mirrorCheckedAt    time.Time
	mirrorCacheTTL     time.Duration
	mirrorFailureTTL   time.Duration
	mirrorFetchTimeout time.Duration
	states             map[string]ToolStatus
	entries            map[string]toolEntry
	probed             map[string]time.Time
	guiProbed          map[string]time.Time
	guiProbing         map[string]*toolProbe
	probeGUI           func(context.Context, string) (guiInfo, error)
	probing            map[string]*toolProbe
	storeUnavailable   map[string]time.Time
	node               string
	isolate            bool                                     // Offline preparation never adopts the build machine's installs.
	probeCLI           func(agent string) (toolEntry, cliProbe) // tests replace the --version run
	npmRegistries      []string                                 // tests override [npmMirror, npmOfficial]
	nodeBases          []string                                 // tests override Node.js distribution mirrors
}
type toolEntry struct {
	Program string   `json:"program"`
	Args    []string `json:"args,omitempty"`
	Version string   `json:"version"`
}
type npmRelease struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dist    struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
	} `json:"dist"`
	Optional map[string]string `json:"optionalDependencies"`
}

func packageName(agent string) string {
	if agent == "claude" {
		return "@anthropic-ai/claude-code"
	}
	return "@openai/codex"
}
func toolRoot() string { return filepath.Join(homeDir(), ".jieshangai", "tools") }
func newToolManager() *toolManager {
	root := toolRoot()
	m := &toolManager{root: root, goos: runtime.GOOS, arch: runtime.GOARCH, states: map[string]ToolStatus{}, entries: map[string]toolEntry{}, storeUnavailable: map[string]time.Time{}, probed: map[string]time.Time{}, guiProbed: map[string]time.Time{}}
	m.download = &toolDownloader{client: newDownloadClient(), cache: filepath.Join(root, "cache"), allow: allowedDownloadURL, slots: make(chan struct{}, 3)}
	for _, a := range []string{"claude", "codex"} {
		m.states[a] = ToolStatus{Agent: a, GUIAvailable: runtime.GOOS == "windows" || runtime.GOOS == "darwin"}
		for _, kind := range []string{"cli", "gui"} {
			var c ComponentStatus
			if data, e := os.ReadFile(filepath.Join(root, a, kind+"-status.json")); e == nil && json.Unmarshal(data, &c) == nil {
				if c.Status == "running" {
					c.Status = "interrupted"
				}
				st := m.states[a]
				if kind == "cli" {
					st.CLIInstall = &c
				} else {
					st.GUIInstall = &c
				}
				m.states[a] = st
			}
		}
		if data, e := os.ReadFile(filepath.Join(root, a, "gui-store-unavailable-until")); e == nil {
			if until, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(string(data))); parseErr == nil && until.After(time.Now()) && time.Until(until) <= storeUnavailableWindow {
				m.storeUnavailable[a] = until
			}
		}
		var latest struct {
			CLI string `json:"cli"`
			GUI string `json:"gui"`
		}
		var last inspection
		if data, e := os.ReadFile(filepath.Join(root, a, "inspected.json")); e == nil && json.Unmarshal(data, &last) == nil && len(last.CLIVersion) <= 100 && len(last.GUIVersion) <= 100 {
			st := m.states[a]
			st.Inspected = last.CLIInspected == nil || *last.CLIInspected
			st.CLIInstalled, st.CLIVersion, st.CLIExternal = last.CLIInstalled, last.CLIVersion, last.CLIExternal
			st.GUIInstalled, st.GUIVersion, st.GUIExternal = last.GUIInstalled, last.GUIVersion, last.GUIExternal
			st.GUIRegistrationIssue = last.GUIRegistrationIssue
			st.GUIInspected = last.GUIInspected
			m.states[a] = st
			if st.GUIInspected && last.GUIAt != nil && freshToolProbe(*last.GUIAt) && !st.needsGUIRecheck() {
				m.guiProbed[a] = *last.GUIAt
			}
			if st.Inspected && last.CLIAt != nil && freshToolProbe(*last.CLIAt) {
				if !st.CLIInstalled {
					m.probed[a] = *last.CLIAt
				} else if entry, ok := m.readEntry(a); ok && entry.Version != "" && entry.Version == st.CLIVersion {
					if managedEntryPresence(entry) == cliFound {
						m.entries[a], m.probed[a] = entry, *last.CLIAt
					}
				}
			}
		}
		if data, e := os.ReadFile(filepath.Join(root, a, "latest.json")); e == nil && json.Unmarshal(data, &latest) == nil && len(latest.CLI) <= 100 && len(latest.GUI) <= 100 {
			st := m.states[a]
			st.LatestCLI, st.LatestGUI = latest.CLI, latest.GUI
			m.states[a] = st
		}
	}
	return m
}
func (m *toolManager) snapshot() []ToolStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ToolStatus{m.states["claude"], m.states["codex"]}
	for i := range out {
		s := &out[i]
		// Only advertise one-click updates for components we actually manage;
		// system-installed apps (/Applications) or external CLIs cannot be replaced in-place.
		s.UpdateAvailable = s.updatable("cli") || s.updatable("gui")
	}
	return out
}
func (m *toolManager) state(agent string) ToolStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.states[agent]
}
func (m *toolManager) put(s ToolStatus) { m.mu.Lock(); m.states[s.Agent] = s; m.mu.Unlock() }
func (m *toolManager) receipt(agent string) string {
	return filepath.Join(m.root, agent, "active.json")
}
func (m *toolManager) readEntry(agent string) (toolEntry, bool) {
	e, result := m.readCLIReceipt(agent)
	return e, result == cliFound
}
func (m *toolManager) readCLIReceipt(agent string) (toolEntry, cliProbe) {
	var e toolEntry
	b, err := os.ReadFile(m.receipt(agent))
	if err != nil && !os.IsNotExist(err) {
		return toolEntry{}, cliUnknown
	}
	// The external CLI lookup reuses the returned entry. Never pass a
	// partial receipt's program or arguments on to a different executable.
	if err != nil || json.Unmarshal(b, &e) != nil || !pathInside(m.root, e.Program) {
		return toolEntry{}, cliMissing
	}
	for _, a := range e.Args {
		if filepath.IsAbs(a) && !pathInside(m.root, a) {
			return toolEntry{}, cliMissing
		}
	}
	return e, cliFound
}
func pathInside(root, p string) bool {
	rel, e := filepath.Rel(root, p)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// A probe result, installed or not, is reused this long. Installs and updates
// call forgetCLIProbe so their result shows at once.
const toolProbeTTL = 30 * time.Second

func freshToolProbe(at time.Time) bool {
	return !at.IsZero() && !at.After(time.Now()) && time.Since(at) < toolProbeTTL
}

// A probe that timed out is retried this soon; it proves nothing either way.
const cliRetryAfter = 5 * time.Second

// A cold Node start on a slow VM with antivirus can take far longer than the
// old 4s; giving up early turned an installed CLI into "待安装".
const cliVersionTimeout = 20 * time.Second

var errCLIProbe = errors.New("暂时无法确认命令行版本。请稍后重新检查，无需重复安装。")

type cliProbe int

const (
	cliMissing cliProbe = iota
	cliFound
	cliUnknown // inconclusive: keep the last result
)

func (p cliProbe) String() string {
	return [...]string{"missing", "found", "unknown"}[p]
}

// A managed npm launch needs both Node and its package entry script.
// A read error is inconclusive and must not erase the last good version.
func managedEntryPresence(e toolEntry) cliProbe {
	for i, name := range append([]string{e.Program}, e.Args...) {
		if i > 0 && !filepath.IsAbs(name) {
			continue
		}
		file, err := os.Stat(name)
		if os.IsNotExist(err) || err == nil && !file.Mode().IsRegular() {
			return cliMissing
		}
		if err != nil {
			return cliUnknown
		}
	}
	return cliFound
}

// cliReady keeps the last result visible while a probe runs and lets
// concurrent callers share one `--version` run.
func (m *toolManager) cliReady(agent string) bool {
	return m.cliReadyContext(context.Background(), agent)
}

func (m *toolManager) cliReadyContext(ctx context.Context, agent string) bool {
	return m.inspectCLI(ctx, agent, false)
}

func (m *toolManager) inspectCLI(ctx context.Context, agent string, force bool) bool {
	m.mu.Lock()
	for {
		s := m.states[agent]
		if ctx.Err() != nil || !force && freshToolProbe(m.probed[agent]) {
			m.mu.Unlock()
			return s.CLIInstalled
		}
		wait, running := m.probing[agent]
		// A forced background verification must not hold up a launch.
		if running && !force && s.CLIInstalled && m.entries[agent].Program != "" {
			m.mu.Unlock()
			return true
		}
		if !running {
			break
		}
		m.mu.Unlock()
		select {
		case <-wait.done:
			// A receipt-only check cannot replace a requested --version.
			if wait.applied && (!force || wait.forced) {
				return m.state(agent).CLIInstalled
			}
			m.mu.Lock()
		case <-ctx.Done():
			return s.CLIInstalled
		}
	}
	if m.probing == nil {
		m.probing = make(map[string]*toolProbe)
	}
	probe := &toolProbe{done: make(chan struct{}), forced: force}
	m.probing[agent] = probe
	m.mu.Unlock()

	started := time.Now()
	var e toolEntry
	var result cliProbe
	if m.probeCLI != nil {
		e, result = m.probeCLI(agent)
	} else {
		e, result = m.readCLIVersion(ctx, agent, force)
	}
	elapsed := time.Since(started)

	m.mu.Lock()
	defer close(probe.done)
	s := m.states[agent]
	if m.probing[agent] != probe {
		m.mu.Unlock()
		return s.CLIInstalled
	}
	delete(m.probing, agent)
	if ctx.Err() != nil {
		m.mu.Unlock()
		return s.CLIInstalled
	}
	s.CLIProbeFailed = result == cliUnknown
	if result == cliUnknown {
		m.probed[agent] = time.Now().Add(cliRetryAfter - toolProbeTTL)
	} else {
		m.probed[agent] = time.Now()
		s.Inspected = true
		s.CLIInstalled = result == cliFound
		s.CLIVersion = ""
		s.CLIExternal = false
		delete(m.entries, agent)
		if s.CLIInstalled {
			m.entries[agent] = e
			s.CLIVersion = e.Version
			s.CLIExternal = filepath.IsAbs(e.Program) && !pathInside(m.root, e.Program)
		}
	}
	m.states[agent] = s
	probe.applied = true
	installed := s.CLIInstalled
	m.mu.Unlock()
	m.diagnostic(agent, "cli", "probe", "local", fmt.Sprintf("elapsed_ms=%d result=%s", elapsed.Milliseconds(), result), nil)
	if result != cliUnknown {
		m.saveInspection(agent, "cli")
	}
	return installed
}

type inspection struct {
	CLIAt                *time.Time `json:"cliAt,omitempty"`
	GUIAt                *time.Time `json:"guiAt,omitempty"`
	CLIInspected         *bool      `json:"cliInspected,omitempty"`
	CLIInstalled         bool       `json:"cliInstalled"`
	CLIVersion           string     `json:"cliVersion,omitempty"`
	CLIExternal          bool       `json:"cliExternal,omitempty"`
	GUIInstalled         bool       `json:"guiInstalled"`
	GUIRegistrationIssue bool       `json:"guiRegistrationIssue,omitempty"`
	GUIVersion           string     `json:"guiVersion,omitempty"`
	GUIExternal          bool       `json:"guiExternal,omitempty"`
	GUIInspected         bool       `json:"guiInspected"`
}

// saveInspection keeps the last finished probe so the next launch shows it at
// once and refreshes it in the background.
func (m *toolManager) saveInspection(agent, kind string) {
	m.inspectionMu.Lock()
	defer m.inspectionMu.Unlock()
	m.mu.Lock()
	s := m.states[agent]
	recovered := s.reconcileInstall(kind)
	if recovered != nil {
		m.states[agent] = s
	}
	cliAt, guiAt := m.probed[agent], m.guiProbed[agent]
	m.mu.Unlock()
	if recovered != nil {
		m.saveComponent(agent, kind, recovered)
	}
	data, _ := json.Marshal(inspection{
		CLIAt: &cliAt, GUIAt: &guiAt, CLIInspected: &s.Inspected,
		CLIInstalled: s.CLIInstalled, CLIVersion: s.CLIVersion, CLIExternal: s.CLIExternal,
		GUIInstalled: s.GUIInstalled, GUIVersion: s.GUIVersion, GUIExternal: s.GUIExternal, GUIInspected: s.GUIInspected,
		GUIRegistrationIssue: s.GUIRegistrationIssue,
	})
	_ = os.MkdirAll(filepath.Join(m.root, agent), 0700)
	_ = writePrivateFile(filepath.Join(m.root, agent, "inspected.json"), data)
}

// recordLatest keeps the newest versions seen and stores them, so the update
// button survives a restart. Empty values (source unreachable) keep the old ones.
func (m *toolManager) recordLatest(agent, cli, gui string) {
	m.latestMu.Lock()
	defer m.latestMu.Unlock()
	m.mu.Lock()
	s := m.states[agent]
	if newerVersion(cli, s.LatestCLI) {
		s.LatestCLI = cli
	}
	if newerVersion(gui, s.LatestGUI) {
		s.LatestGUI = gui
	}
	m.states[agent] = s
	data, _ := json.Marshal(map[string]string{"cli": s.LatestCLI, "gui": s.LatestGUI})
	m.mu.Unlock()
	_ = os.MkdirAll(filepath.Join(m.root, agent), 0700)
	_ = writePrivateFile(filepath.Join(m.root, agent, "latest.json"), data)
}

// forgetCLIProbe makes the next cliReady probe again.
func (m *toolManager) forgetCLIProbe(agent string) {
	m.mu.Lock()
	delete(m.probed, agent)
	delete(m.probing, agent)
	m.mu.Unlock()
}

func (m *toolManager) invalidateProbes(agent string) {
	m.forgetCLIProbe(agent)
	m.forgetGUIProbe(agent)
}

func (m *toolManager) forgetGUIProbe(agent string) {
	m.mu.Lock()
	delete(m.guiProbed, agent)
	delete(m.guiProbing, agent)
	m.mu.Unlock()
}

var cliVersionPattern = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+(?:\.[0-9]+)?`)

func (m *toolManager) readCLIVersion(ctx context.Context, agent string, force bool) (toolEntry, cliProbe) {
	e, receipt := m.readCLIReceipt(agent)
	if receipt == cliUnknown {
		return e, cliUnknown
	}
	ok := receipt == cliFound
	if ok {
		if result := managedEntryPresence(e); result != cliFound {
			return e, result
		}
		if !force && e.Version != "" {
			// Do not regress to an old installation receipt after a live
			// --version check of the same managed executable and arguments.
			m.mu.Lock()
			cached := m.entries[agent]
			unconfirmed := m.states[agent].CLIProbeFailed
			m.mu.Unlock()
			if cached.Program == e.Program && slices.Equal(cached.Args, e.Args) && cached.Version != "" {
				// Launch stays local and fast. Only a live check, a new
				// installation or a confirmed removal can settle this failure.
				if unconfirmed {
					return e, cliUnknown
				}
				e.Version = cached.Version
			}
			return e, cliFound
		}
	}
	if !ok && m.isolate {
		return e, cliMissing
	}
	if !ok {
		if p, err := exec.LookPath(agent); err == nil {
			e.Program = p
		} else {
			denied := false
			for _, d := range cliDirs() {
				for _, x := range []string{"", ".exe", ".cmd"} {
					p := filepath.Join(d, agent+x)
					if st, err := os.Stat(p); err == nil && !st.IsDir() {
						e.Program = p
						break
					} else if errors.Is(err, os.ErrPermission) {
						denied = true
					}
				}
				if e.Program != "" {
					break
				}
			}
			if e.Program == "" && denied {
				return e, cliUnknown
			}
		}
	}
	if e.Program == "" {
		return e, cliMissing
	}
	// A known executable can temporarily return an error or non-version text
	// while an external updater is replacing it. Do not remove its launch entry.
	m.mu.Lock()
	last, known := m.entries[agent]
	m.mu.Unlock()
	sameProgram := known && last.Program == e.Program && slices.Equal(last.Args, e.Args)
	ctx, cancel := context.WithTimeout(ctx, cliVersionTimeout)
	defer cancel()
	out, err := runToolCommand(ctx, e.Program, append(append([]string{}, e.Args...), "--version"), m.environment(), false)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, os.ErrPermission) || (force || sameProgram) && !errors.Is(err, os.ErrNotExist) {
			return e, cliUnknown
		}
		return e, cliMissing
	}
	v := cliVersionPattern.FindString(out)
	if v == "" {
		if force || sameProgram {
			return e, cliUnknown
		}
		return e, cliMissing
	}
	if len(v) > 100 {
		v = v[:100]
	}
	e.Version = v
	return e, cliFound
}
func (m *toolManager) npmRegistryList() []string {
	if len(m.npmRegistries) > 0 {
		return m.npmRegistries
	}
	return []string{npmMirror, npmOfficial}
}

func (m *toolManager) nodeMirrorBases() []string {
	if len(m.nodeBases) > 0 {
		return m.nodeBases
	}
	return []string{"https://npmmirror.com/mirrors/node/", "https://nodejs.org/dist/"}
}

func (m *toolManager) npmConfigPaths(registry string) (userConfig, globalConfig string) {
	globalConfig = filepath.Join(m.root, "npm-globalrc")
	regs := m.npmRegistryList()
	name := "npmrc-mirror"
	if len(regs) > 1 && registry != regs[0] {
		name = "npmrc-official"
	} else if registry == npmOfficial {
		name = "npmrc-official"
	}
	userConfig = filepath.Join(m.root, name)
	_ = os.MkdirAll(m.root, 0700)
	content := "registry=" + registry + "\n@openai:registry=" + registry + "\n@anthropic-ai:registry=" + registry + "\n"
	// The environment is also built for read-only version checks. Do not
	// rewrite an identical file while npm or a second assistant is reading it.
	if old, err := os.ReadFile(userConfig); err != nil || string(old) != content {
		_ = writePrivateFile(userConfig, []byte(content))
	}
	m.configOnce.Do(func() {
		_ = writePrivateFile(globalConfig, nil)
	})
	if _, err := os.Stat(globalConfig); err != nil {
		_ = writePrivateFile(globalConfig, nil)
	}
	return userConfig, globalConfig
}

func (m *toolManager) environment() []string {
	regs := m.npmRegistryList()
	return m.environmentForRegistry(regs[0])
}

func (m *toolManager) environmentForRegistry(registry string) []string {
	userConfig, globalConfig := m.npmConfigPaths(registry)
	env := []string{}
	for _, kv := range cmdEnv() {
		k, _, _ := strings.Cut(kv, "=")
		k = strings.ToUpper(k)
		if k == "PATH" || strings.HasPrefix(k, "ANTHROPIC_") || strings.HasPrefix(k, "OPENAI_") || strings.HasPrefix(k, "RELAY_") || strings.HasPrefix(k, "JIESHANGAI_") || strings.HasPrefix(k, "NPM_CONFIG_") || strings.Contains(k, "TOKEN") || strings.Contains(k, "SECRET") {
			continue
		}
		env = append(env, kv)
	}
	m.mu.Lock()
	node := m.node
	m.mu.Unlock()
	extra := filepath.Join(m.root, "bin")
	if node != "" {
		extra = filepath.Dir(node) + string(os.PathListSeparator) + extra
	}
	return append(env,
		"PATH="+extra+string(os.PathListSeparator)+augmentedPath(),
		"DISABLE_AUTOUPDATER=1",
		"npm_config_registry="+registry,
		"npm_config_cache="+filepath.Join(m.root, "npm-cache"),
		"npm_config_userconfig="+userConfig,
		"npm_config_globalconfig="+globalConfig,
		"npm_config_maxsockets=3",
		"npm_config_ignore_scripts=false",
		"npm_config_include=optional",
		"npm_config_allow_scripts=@anthropic-ai/claude-code",
	)
}
func (m *toolManager) latestFrom(ctx context.Context, agent, minimum string) (npmRelease, string, error) {
	return m.lookupNPMRelease(ctx, agent, minimum, false)
}

func (m *toolManager) lookupNPMRelease(ctx context.Context, agent, minimum string, check bool) (npmRelease, string, error) {
	var lastErr error
	var fallback npmRelease
	var source string
	for _, registry := range m.npmRegistryList() {
		var r npmRelease
		probeCtx := ctx
		var cancel context.CancelFunc
		if source != "" {
			probeCtx, cancel = context.WithTimeout(ctx, 4*time.Second)
		}
		err := m.download.metadata(probeCtx, registry+"/"+packageName(agent)+"/latest", &r)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return r, "", ctx.Err()
			}
			continue
		}
		if r.Name != packageName(agent) || !safeVersion(r.Version) || !m.download.allow(r.Dist.Tarball) {
			lastErr = errors.New("安装源返回了无效的软件信息")
			continue
		}
		if newerVersion(minimum, r.Version) {
			lastErr = errors.New("下载源未提供目标版本，已保留当前命令行")
			continue
		}
		// The local mirror may still be on today's installed version. Only
		// update checks try the next source; installs keep the fast path.
		if check && minimum != "" && !newerVersion(r.Version, minimum) {
			if source == "" {
				fallback, source = r, registry
			}
			continue
		}
		return r, registry, nil
	}
	if source != "" {
		return fallback, source, nil
	}
	return npmRelease{}, "", lastErr
}
func (m *toolManager) latest(ctx context.Context, agent string) (npmRelease, error) {
	r, _, err := m.lookupNPMRelease(ctx, agent, m.state(agent).CLIVersion, true)
	return r, err
}
func safeVersion(v string) bool {
	if len(v) == 0 || len(v) > 64 || v[0] < '0' || v[0] > '9' {
		return false
	}
	for _, c := range v {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.ContainsRune(".-+", c)) {
			return false
		}
	}
	return true
}

// A second assistant may wait behind a large download. Keep cancellation
// responsive while preserving one Node setup and one desktop deployment.
func waitForInstaller(ctx context.Context, lock *sync.Mutex, progress func(string), waiting string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if lock.TryLock() {
		return nil
	}
	if progress != nil {
		progress(waiting)
	}
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if lock.TryLock() {
				return nil
			}
		}
	}
}

func probeNode(ctx context.Context, path string) string {
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := runToolCommand(probe, path, []string{"--version"}, nil, false)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func (m *toolManager) ensureNode(ctx context.Context, progress func(string)) (string, error) {
	if err := waitForInstaller(ctx, &m.nodeMu, progress, "正在等待另一项命令行环境准备完成……"); err != nil {
		return "", err
	}
	defer m.nodeMu.Unlock()
	active := filepath.Join(m.root, "node", "active.json")
	var saved struct {
		Path string `json:"path"`
	}
	if b, e := os.ReadFile(active); e == nil && json.Unmarshal(b, &saved) == nil && pathInside(m.root, saved.Path) {
		if _, e = os.Stat(saved.Path); e == nil {
			if strings.HasPrefix(probeNode(ctx, saved.Path), "v24.") {
				m.mu.Lock()
				m.node = saved.Path
				m.mu.Unlock()
				return saved.Path, nil
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
		}
	}
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[m.arch]
	osname := map[string]string{"windows": "win", "darwin": "darwin", "linux": "linux"}[m.goos]
	if arch == "" || osname == "" {
		return "", errInstallDependency
	}
	format := "tar.gz"
	if m.goos == "windows" {
		format = "zip"
	}
	program := "bin/node"
	if m.goos == "windows" {
		program = "node.exe"
	}
	progress("正在准备私有 Node.js，无需安装系统环境……")
	nodeBases := m.nodeMirrorBases()
	var lastErr error
	// Each source owns its full pipeline (index.json -> SHASUMS256.txt -> archive -> SHA-256 -> extract -> probe).
	// If the primary mirror fails at any stage, fall back cleanly to the official Node.js source unless the user cancelled.
	for idx, candidate := range nodeBases {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if idx > 0 {
			progress("国内镜像暂不可用，正在从 Node.js 官方源继续下载")
		}
		var releases []struct {
			Version string `json:"version"`
			LTS     any    `json:"lts"`
		}
		if err := m.download.metadata(ctx, candidate+"index.json", &releases); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			lastErr = err
			continue
		}
		v := ""
		for _, r := range releases {
			if strings.HasPrefix(r.Version, "v24.") {
				v = r.Version
				break
			}
		}
		if v == "" || !safeVersion(strings.TrimPrefix(v, "v")) {
			lastErr = errInstallDependency
			continue
		}
		name := "node-" + v + "-" + osname + "-" + arch + "." + format
		base := candidate + v + "/"
		// Checksums accompany each Node distribution source and are verified against that source's archive.
		checks, err := m.download.text(ctx, base+"SHASUMS256.txt", 128<<10)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			lastErr = err
			continue
		}
		sha := ""
		for _, l := range strings.Split(string(checks), "\n") {
			f := strings.Fields(l)
			if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
				sha = f[0]
			}
		}
		if len(sha) != 64 {
			lastErr = errors.New("没有找到运行环境校验信息")
			continue
		}
		file, err := m.download.file(ctx, base+name, sha, progress)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if localTransferFailure(err) {
				return "", err
			}
			lastErr = err
			continue
		}
		dest := filepath.Join(m.root, "node", v)
		if err = os.MkdirAll(filepath.Join(m.root, "node"), 0700); err != nil {
			return "", err
		}
		stage, err := os.MkdirTemp(filepath.Join(m.root, "node"), "stage-")
		if err != nil {
			return "", err
		}
		if err = extractToolArchive(file, stage, format); err != nil {
			_ = os.RemoveAll(stage)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			lastErr = err
			continue
		}
		inside := "node-" + v + "-" + osname + "-" + arch
		// Never move or overwrite an existing runtime. Old launchers, including
		// the other assistant's, may still reference its absolute path.
		if _, e := os.Lstat(dest); e == nil {
			dest += "-" + randHex(8)
		} else if !os.IsNotExist(e) {
			_ = os.RemoveAll(stage)
			return "", e
		}
		if err = os.Rename(filepath.Join(stage, inside), dest); err != nil {
			_ = os.RemoveAll(stage)
			lastErr = err
			continue
		}
		_ = os.RemoveAll(stage)
		node := filepath.Join(dest, filepath.FromSlash(program))
		if probeNode(ctx, node) != v || ctx.Err() != nil {
			_ = os.RemoveAll(dest)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			lastErr = errInstallDependency
			continue
		}
		b, _ := json.Marshal(map[string]string{"path": node})
		if err = writePrivateFile(active, b); err != nil {
			_ = os.RemoveAll(dest)
			return "", err
		}
		m.mu.Lock()
		m.node = node
		m.mu.Unlock()
		return node, nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", errInstallDependency
}

const cliPathNotice = "未能设置终端路径，可从接上AI打开命令行。"

// Only after a managed CLI has been verified. The app launches it using
// its receipt, even if the user cannot change the shell's global PATH.
func (m *toolManager) configureCLIPath(agent string, progress func(string)) {
	if m.isolate || m.state(agent).CLIExternal {
		return
	}
	progress("正在设置命令行全局 PATH……")
	if err := ensurePersistentToolPath(); err != nil {
		m.diagnostic(agent, "cli", "path", "local", "", err)
		progress(cliPathNotice)
	}
}

func (m *toolManager) installCLI(ctx context.Context, agent string, update bool, progress func(string)) error {
	// The user may have installed or removed the CLI elsewhere since the last probe.
	m.forgetCLIProbe(agent)
	ready := !update && m.cliReadyContext(ctx, agent)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// A cached launch entry is still useful to the user. It cannot certify
	// a successful installation or authorize a persistent PATH change.
	if m.state(agent).CLIProbeFailed {
		return installFailure("probe", "probe", "local", errCLIProbe.Error(), errCLIProbe)
	}
	if ready {
		m.configureCLIPath(agent, progress)
		progress("命令行版本已安装，正在检查桌面版……")
		return nil
	}
	if !update && !m.isolate {
		if imported, err := m.importOfflineCLI(ctx, agent, progress); imported || err != nil {
			if imported && err == nil {
				m.configureCLIPath(agent, progress)
			}
			return err
		}
	}
	minimum := ""
	if update {
		state := m.state(agent)
		minimum = state.LatestCLI
		if intent := state.CLIInstall; intent != nil && intent.Status == "running" && intent.TargetVersion != "" {
			minimum = intent.TargetVersion
		}
	}
	release, registry, err := m.latestFrom(ctx, agent, minimum)
	if err != nil {
		return err
	}
	if update && !newerVersion(release.Version, m.state(agent).CLIVersion) {
		return errors.New("下载源未提供目标版本，已保留当前命令行")
	}
	if update {
		if _, owned := m.readEntry(agent); !owned {
			return errors.New("这个命令行由其他安装器管理，请使用原渠道更新")
		}
	}
	if err = os.MkdirAll(filepath.Join(m.root, "node"), 0700); err != nil {
		return err
	}
	node, err := m.ensureNode(ctx, progress)
	if err != nil {
		return err
	}
	npm := filepath.Join(filepath.Dir(node), "node_modules", "npm", "bin", "npm-cli.js")
	if m.goos != "windows" {
		npm = filepath.Join(filepath.Dir(node), "..", "lib", "node_modules", "npm", "bin", "npm-cli.js")
	}
	base := filepath.Join(m.root, agent)
	if err = os.MkdirAll(base, 0700); err != nil {
		return err
	}
	var stage string
	allRegs := m.npmRegistryList()
	primaryReg := allRegs[0]
	registries := []string{registry}
	if registry == primaryReg && len(allRegs) > 1 {
		registries = append(registries, allRegs[1:]...)
	}
	for idx, reg := range registries {
		// An interrupted npm install can leave apparently complete modules
		// behind. Never let fallback inherit that prefix.
		stage, err = os.MkdirTemp(base, "install-")
		if err != nil {
			return storageFailure("npm", err)
		}
		defer os.RemoveAll(stage)
		isPrimary := reg == primaryReg && reg != npmOfficial
		usedSource := "official"
		if idx > 0 {
			progress("国内镜像未能完成安装，切换官方 npm 源重试……")
		} else if isPrimary {
			progress("正在从国内镜像安装 " + agentName(agent) + " 命令行版本……")
		} else {
			progress("正在从官方 npm 源安装 " + agentName(agent) + " 命令行版本……")
		}
		if isPrimary {
			usedSource = "npmmirror"
		}
		env := m.environmentForRegistry(reg)
		args := []string{npm, "install", "--global", "--prefix", stage, "--registry", reg, "--ignore-scripts=false", "--include=optional", "--no-audit", "--no-fund", "--fetch-retries=1", "--fetch-retry-mintimeout=1000", "--fetch-timeout=30000", packageName(agent) + "@" + release.Version}
		out, commandErr := runToolCommand(ctx, node, args, env, true)
		m.diagnostic(agent, "cli", "npm", usedSource, out, commandErr)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if commandErr != nil {
			if errors.Is(commandErr, os.ErrPermission) {
				return storageFailure("npm", commandErr)
			}
			err = processFailure("npm", usedSource, out, commandErr)
		} else {
			err = m.verifyStagedCLI(ctx, stage, node, agent, usedSource, release.Version)
		}
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retryNPMSource(err) || idx == len(registries)-1 {
			return err
		}
	}
	if update && !m.isolate && running(agent) {
		return errors.New("命令行正在运行，请保存任务并关闭后重试更新")
	}
	dest, err := os.MkdirTemp(base, release.Version+"-")
	if err != nil {
		return err
	}
	if err = os.Remove(dest); err != nil {
		return err
	}
	if err = os.Rename(stage, dest); err != nil {
		return err
	}
	entry, err := npmEntry(dest, node, agent, m.goos)
	if err != nil {
		return err
	}
	entry.Version = release.Version
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err = m.activateCLI(agent, entry); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.probing, agent) // an inspection started during installation predates this receipt
	m.entries[agent] = entry
	s := m.states[agent]
	s.CLIInstalled = true
	s.CLIProbeFailed = false
	s.CLIExternal = false
	s.CLIVersion = release.Version
	s.Inspected = true
	m.states[agent] = s
	if m.probed == nil {
		m.probed = map[string]time.Time{}
	}
	m.probed[agent] = time.Now()
	m.mu.Unlock()
	m.saveInspection(agent, "cli")
	// Updates replace the shim in place.
	if !update {
		m.configureCLIPath(agent, progress)
	}
	return nil
}

func retryNPMSource(err error) bool {
	var failure *InstallFailure
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.Code {
	case "network", "dns", "tls", "npm", "incomplete":
		return true
	}
	return false
}

func (m *toolManager) verifyStagedCLI(ctx context.Context, stage, node, agent, source, expected string) error {
	entry, err := npmEntry(stage, node, agent, m.goos)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return storageFailure("verify", err)
		}
		if os.IsNotExist(err) {
			return installFailure("incomplete", "verify", source, "命令行安装包缺少入口文件，已保留当前安装。", err)
		}
		return err
	}
	return m.verifyCLIEntry(ctx, entry, agent, source, expected)
}

func (m *toolManager) verifyCLIEntry(ctx context.Context, entry toolEntry, agent, source, expected string) error {
	probe, cancel := context.WithTimeout(ctx, cliVersionTimeout)
	defer cancel()
	out, err := runToolCommand(probe, entry.Program, append(append([]string{}, entry.Args...), "--version"), m.environment(), false)
	m.diagnostic(agent, "cli", "verify", source, out, err)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return storageFailure("verify", err)
		}
		// npm can exit successfully while optional platform binaries were
		// skipped by a mirror. A clean prefix from the other registry can fix it.
		lower := strings.ToLower(out)
		if os.IsNotExist(err) || strings.Contains(lower, "missing optional dependency") || strings.Contains(lower, "module_not_found") {
			return installFailure("incomplete", "verify", source, "命令行安装包缺少当前系统需要的组件，已保留当前安装。", err)
		}
		return processFailure("verify", source, out, err)
	}
	if cliVersionPattern.FindString(out) != expected {
		return errors.New("命令行版本校验失败，已保留当前安装")
	}
	return nil
}

func npmEntry(prefix, node, agent, goos string) (toolEntry, error) {
	root := filepath.Join(prefix, "node_modules", filepath.FromSlash(packageName(agent)))
	if goos != "windows" {
		root = filepath.Join(prefix, "lib", "node_modules", filepath.FromSlash(packageName(agent)))
	}
	b, e := os.ReadFile(filepath.Join(root, "package.json"))
	if e != nil {
		return toolEntry{}, e
	}
	var pkg struct {
		Bin json.RawMessage `json:"bin"`
	}
	if e = json.Unmarshal(b, &pkg); e != nil {
		return toolEntry{}, e
	}
	var bin string
	if json.Unmarshal(pkg.Bin, &bin) != nil {
		var bins map[string]string
		if e = json.Unmarshal(pkg.Bin, &bins); e != nil {
			return toolEntry{}, e
		}
		bin = bins[agent]
	}
	p, e := archivePath(root, bin)
	if e != nil || bin == "" {
		return toolEntry{}, errors.New("无效的命令行入口")
	}
	if strings.HasSuffix(p, ".js") {
		return toolEntry{Program: node, Args: []string{p}}, nil
	}
	return toolEntry{Program: p}, nil
}

// Do not publish a new in-memory version unless both the launch shim and
// its receipt are ready. A locked shim must leave the old launcher intact.
func (m *toolManager) activateCLI(agent string, entry toolEntry) error {
	m.mu.Lock()
	node := m.node
	m.mu.Unlock()
	return m.activateCLIWithNode(agent, entry, node)
}
func (m *toolManager) activateCLIWithNode(agent string, entry toolEntry, node string) error {
	path := m.receipt(agent)
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	next, _ := json.Marshal(entry)
	if err = writePrivateFile(path, next); err != nil {
		return err
	}
	if err = m.writeLauncher(agent, entry, node); err != nil {
		if old == nil {
			return errors.Join(err, os.Remove(path))
		}
		return errors.Join(err, writePrivateFile(path, old))
	}
	return nil
}

// A batch file is decoded in the console code page. Keep the profile path
// out of its text, including spaces, Unicode and literal percent signs.
func (m *toolManager) windowsLauncher(e toolEntry, node string) (string, error) {
	relative := func(p string) (string, error) {
		rel, err := filepath.Rel(m.root, p)
		if err != nil || !filepath.IsLocal(rel) || strings.ContainsAny(rel, "%\"\r\n") {
			return "", errors.New("无效的命令行入口")
		}
		return `%~dp0..\` + strings.ReplaceAll(rel, "/", `\`), nil
	}
	line := "@echo off\r\nsetlocal DisableDelayedExpansion\r\n"
	if node != "" {
		dir, err := relative(filepath.Dir(node))
		if err != nil {
			return "", err
		}
		line += `set "PATH=` + dir + `;%PATH%"` + "\r\n"
	}
	for i, path := range append([]string{e.Program}, e.Args...) {
		rel, err := relative(path)
		if err != nil {
			return "", err
		}
		if i != 0 {
			line += " "
		}
		line += `"` + rel + `"`
	}
	return line + " %*\r\n", nil
}

func (m *toolManager) writeLauncher(agent string, e toolEntry, node string) error {
	d := filepath.Join(m.root, "bin")
	if err := os.MkdirAll(d, 0700); err != nil {
		return err
	}
	var line string
	name := agent
	if m.goos == "windows" {
		name += ".cmd"
		var err error
		line, err = m.windowsLauncher(e, node)
		if err != nil {
			return err
		}
	} else {
		quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
		line = "#!/bin/sh\nexec " + quote(e.Program)
		if node != "" {
			line = "#!/bin/sh\nexport PATH=" + quote(filepath.Dir(node)) + ":\"$PATH\"\nexec " + quote(e.Program)
		}
		for _, a := range e.Args {
			line += " " + quote(a)
		}
		line += " \"$@\"\n"
	}
	tmp, err := os.CreateTemp(d, ".launcher-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.WriteString(line)
	if err = errors.Join(writeErr, tmp.Chmod(0700), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(d, name))
}

// metadata text has the same fixed host/redirect policy as binary transfers.
func (d *toolDownloader) text(ctx context.Context, raw string, limit int64) ([]byte, error) {
	if !d.allow(raw) {
		return nil, errors.New("download source rejected")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, raw, nil)
	res, e := d.client.Do(r)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, transferFailure("metadata", raw, 0, e)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, transferFailure("metadata", raw, res.StatusCode, nil)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return data, err
}
