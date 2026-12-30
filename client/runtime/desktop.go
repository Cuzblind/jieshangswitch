package clientruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// TestOrigin is set at link time by explicitly labelled test builds only.
// Neither the browser, deep links nor environment variables can set an origin.
var TestOrigin string

const desktopRestartHint = " 若桌面版已打开，请退出并重新从接上AI打开。"

const ProductionOrigin = "https://jieshangai.com"

type DesktopRequest struct {
	read     desktopRead // private admission metadata; never accepted from JSON
	ID       string      `json:"id"`
	Action   string      `json:"action"`
	Agent    string      `json:"agent,omitempty"`
	Ticket   string      `json:"ticket,omitempty"`
	Confirm  bool        `json:"confirm,omitempty"`
	Approval string      `json:"approval,omitempty"`
	// Prompt management fields. PromptID also carries the MCP ID.
	PromptID string `json:"promptId,omitempty"`
	Name     string `json:"name,omitempty"`
	Content  string `json:"content,omitempty"`
	// MCP management: create/edit carries the whole server, the rest only its ID.
	MCP *MCPServer `json:"mcp,omitempty"`
	// SkillDir names a skill folder; it can be longer than an ID.
	SkillDir string `json:"skillDir,omitempty"`
	// SkillZip is filled by the native file picker for skill-import-zip only.
	SkillZip string `json:"skillZip,omitempty"`
	// Tier names the target routing line (economy / balanced / stable) for switch-tier.
	Tier string `json:"tier,omitempty"`
	// Model and Mode carry user model selection for select-model ("native" | "cn" or explicit model ID).
	Model string `json:"model,omitempty"`
	// Update modes select a component, an official guide, or a local runtime refresh.
	Mode string `json:"mode,omitempty"`
	// Range selects the usage time window (24h / 7d / 30d / 90d) for usage-load.
	Range string `json:"range,omitempty"`
	// WorkDir sets the CLI launch working directory for pick-work-dir / set-work-dir.
	WorkDir string `json:"workDir,omitempty"`
}

type DesktopState struct {
	View              View                              `json:"view"`
	Statuses          []AgentStatus                     `json:"statuses"`
	Balance           *Balance                          `json:"balance,omitempty"`
	AccountLabel      string                            `json:"accountLabel,omitempty"`
	Workspace         *WorkspaceInfo                    `json:"workspace,omitempty"`
	WorkDir           string                            `json:"workDir,omitempty"`
	RecentDirs        []string                          `json:"recentDirs,omitempty"`
	Today             *TodayUsageSummary                `json:"today,omitempty"`
	Usage             *UsageSnapshot                    `json:"usage,omitempty"`
	ConnectionEpoch   uint64                            `json:"connectionEpoch"`
	WalletEpoch       uint64                            `json:"walletEpoch"`
	Catalogs          map[string]*DesktopCatalogPayload `json:"catalogs,omitempty"`
	Version           string                            `json:"version"`
	OS                string                            `json:"os"`
	Authorized        bool                              `json:"authorized"`
	Support           bool                              `json:"support"`
	QQ                string                            `json:"qq,omitempty"`
	Email             string                            `json:"email,omitempty"`
	Report            string                            `json:"report,omitempty"`
	GatewayChecks     []GatewayCheck                    `json:"gatewayChecks,omitempty"`
	Tools             []ToolStatus                      `json:"tools,omitempty"`
	InstallTasks      []InstallTask                     `json:"installTasks,omitempty"`
	ToolUpdates       UpdateCheckState                  `json:"toolUpdates"`
	Prompts           map[string][]Prompt               `json:"prompts,omitempty"`
	MCP               map[string][]MCPServer            `json:"mcp,omitempty"`
	MCPUnavailable    bool                              `json:"mcpUnavailable,omitempty"`
	SkillsUnavailable bool                              `json:"skillsUnavailable,omitempty"`
	Skills            map[string][]Skill                `json:"skills,omitempty"`
	SkillCatalog      *RemoteSkillsCatalog              `json:"skillCatalog,omitempty"`
}

type desktopReply struct {
	MCPDetail *MCPServer    `json:"mcpDetail,omitempty"`
	ID        string        `json:"id,omitempty"`
	State     *DesktopState `json:"state,omitempty"`
	Error     string        `json:"error,omitempty"`
}

func DesktopEnv() (Env, error) {
	origin := ProductionOrigin
	if TestOrigin != "" {
		u, err := url.Parse(TestOrigin)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "http" && u.Scheme != "https") {
			return Env{}, errors.New("invalid test build origin")
		}
		origin = strings.TrimSuffix(TestOrigin, "/")
	}
	e := baseEnv()
	e.Origin, e.Web = origin, origin
	tools := newToolManager()
	tools.origin = origin
	e.FindCLI, e.FindCLIContext = tools.cliReady, tools.cliReadyContext
	e.InspectToolsContext, e.InvalidateTools = tools.inspectContext, tools.invalidateProbes
	e.inspectGUIContext = tools.refreshGUI
	e.registration = tools.checkRegistration
	e.InstallDesktop = tools.install
	e.InstallCLI = func(agent string) error { return tools.installCLI(context.Background(), agent, false, func(string) {}) }
	e.ToolSnapshot, e.InspectTools, e.CheckToolUpdates = tools.snapshot, tools.inspect, tools.checkUpdates
	e.inspectRuntime = tools.inspectRuntime
	e.WorkspaceCheck = tools.checkWorkspace
	e.InstallDiagnostics = tools.diagnostics
	e.Launch, e.LaunchGUI = tools.launchCLI, tools.launchGUI
	e.watchClaudePicker = e.GOOS == "windows"
	e.codexLaunchModel = paths().CodexLaunchModel
	e.Edited = func() bool { return editedSinceWrite() || desktopGUIEdited() }
	e.Restore = func(confirm bool) (bool, error) {
		if _, err := readGUIBackups(); err != nil {
			return false, err
		}
		if _, _, err := onboardingRestoreState(); err != nil {
			return false, err
		}
		used, err := engineRestore(confirm)
		if err != nil {
			return used, err
		}
		err = removePersistentToolPath()
		if err := restoreDesktopGUI(); err != nil {
			return false, err
		}
		if err := restoreClaudeOnboarding(); err != nil {
			return false, err
		}
		return used, err
	}
	e.HTTP = &http.Client{Timeout: 8 * time.Second, Transport: newGatewayTransport(), CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme+"://"+req.URL.Host != origin {
			return errors.New("redirect rejected")
		}
		return nil
	}}
	// Only this compiled address may reach the shared writer.
	e.Write = func(agent, target, secret string) error {
		if !validAgent(agent) || target != origin {
			return errors.New("connection rejected")
		}
		return engineWrite(agent, target, secret)
	}
	return e, nil
}

// RestoreForUninstall runs when the user asks the uninstaller to also put their
// assistants back. It keeps the desktop authorization logic out of the way: the
// connection is local state, and revoking it online stays in the account page.
func RestoreForUninstall() error {
	env, err := DesktopEnv()
	if err != nil {
		return err
	}
	return NewDesktop(env, "").restoreAll()
}

func (a *App) restoreAll() error {
	if _, err := a.restoreConnections(); err != nil {
		return err
	}
	return clearDesktopAddons()
}

func clearDesktopAddons() error {
	mcpErr, skillErr := clearMCP(), clearSkills()
	if mcpErr != nil {
		mcpErr = fmt.Errorf("没能移除接上AI添加的 MCP 服务：%w", mcpErr)
	}
	if skillErr != nil {
		skillErr = fmt.Errorf("没能停用接上AI添加的 Skills：%w", skillErr)
	}
	return errors.Join(mcpErr, skillErr)
}

func NewDesktop(env Env, appVersion string) *App {
	a := newApp(env)
	a.desktop = true
	a.appVersion = appVersion
	return a
}

// desktopProgress captures the fields that may change without a direct action
// reply. The work-directory snapshot schedules a refresh when its cache expires.
type desktopProgress struct {
	view                                         View
	statuses                                     []AgentStatus
	balance                                      *Balance
	accountLabel                                 string
	workspace                                    *WorkspaceInfo
	today                                        *TodayUsageSummary
	usage                                        *UsageSnapshot
	catalogs                                     [2]*DesktopCatalogPayload
	skillCatalog                                 *RemoteSkillsCatalog
	walletEpoch, connectionEpoch, healthRevision uint64
	tools                                        []ToolStatus
	tasks                                        []InstallTask
	updates                                      UpdateCheckState
	email                                        string
	workDir                                      string
	recentDirs                                   []string
}

func (a *App) desktopProgress() desktopProgress {
	a.mu.Lock()
	p := desktopProgress{
		view: a.view, statuses: append([]AgentStatus(nil), a.statuses...), balance: a.balance,
		accountLabel: a.accountLabel, workspace: a.workspace, today: a.today, usage: a.usage,
		catalogs:     [2]*DesktopCatalogPayload{a.publishedCatalogLocked("claude"), a.publishedCatalogLocked("codex")},
		skillCatalog: a.skillCatalog, walletEpoch: a.walletEpoch, connectionEpoch: a.connectionEpoch,
		healthRevision: a.gatewayHealthRevision,
	}
	// Keep the balance and local check as the base facts. Apply permission
	// to a copy so either response can arrive last, including a recovery.
	for i := range p.statuses {
		st := &p.statuses[i]
		if st.Configured && (st.State == "ok" || st.State == "offline" || st.State == "checking") && a.catalogWithdrawnLocked(st.Agent) {
			markWithdrawn(st)
		}
		st.TestProof = a.chatProofLocked(*st)
	}
	a.mu.Unlock()
	if a.env.ToolSnapshot != nil {
		p.tools = a.env.ToolSnapshot()
	}
	p.tasks, p.updates, p.email = a.installTaskSnapshot(), a.updateSnapshot(), supportEmail()
	p.workDir, p.recentDirs = workDirSnapshot()
	return p
}

func (a *App) DesktopState() DesktopState {
	return a.desktopState(a.desktopProgress())
}

func (a *App) desktopState(p desktopProgress) DesktopState {
	var catalogs map[string]*DesktopCatalogPayload
	if p.catalogs[0] != nil || p.catalogs[1] != nil {
		catalogs = make(map[string]*DesktopCatalogPayload, 2)
		for i, agent := range []string{"claude", "codex"} {
			if p.catalogs[i] != nil {
				catalogs[agent] = p.catalogs[i]
			}
		}
	}
	return DesktopState{
		View: p.view, Statuses: p.statuses, Balance: p.balance,
		AccountLabel: p.accountLabel, Workspace: p.workspace, WorkDir: p.workDir, RecentDirs: p.recentDirs, Today: p.today,
		Usage: p.usage, WalletEpoch: p.walletEpoch, ConnectionEpoch: p.connectionEpoch, Catalogs: catalogs,
		Version: a.appVersion, OS: a.env.OSLabel, Authorized: a.hasClientAuth(), Support: hasSupport(),
		QQ: supportQQ(), Email: p.email, Report: a.supportReport(), GatewayChecks: a.gatewayChecks(), Tools: p.tools, InstallTasks: p.tasks,
		ToolUpdates: p.updates, Prompts: promptSnapshot(), MCP: mcpSnapshot(), Skills: skillSnapshot(), SkillCatalog: p.skillCatalog,
	}
}

func (a *App) desktopOpusConfirmation(tier, scope string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.view.Screen == "confirm" && a.view.Action == "launch-gui" && a.view.Data["tier"] == tier && a.view.Data["scope"] == scope {
		return a.view.Note
	}
	return ""
}

func (a *App) refreshDesktopBalance() error {
	a.mu.Lock()
	agent, epoch := a.walletAgent, a.walletEpoch
	a.mu.Unlock()
	getSecret := func() string {
		if agent == "" {
			return a.clientAuth()
		}
		secret, _ := a.env.Configured(agent, a.origin)
		return secret
	}
	secret := getSecret()
	if secret == "" {
		return errors.New("请先连接账户")
	}
	balance, meta, _, status := a.checkDesktopBalance(agent, secret, gatewayReadAttempts)
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	current := getSecret()
	a.mu.Lock()
	defer a.mu.Unlock()
	if current != secret || epoch != a.walletEpoch || agent != a.walletAgent {
		return nil
	}
	if status != connOK || balance == nil || meta == nil {
		return errors.New("刷新失败，仍显示上次余额")
	}
	key := walletIdentityKey(agent, meta)
	if a.walletKey != "" && a.walletKey != key {
		return errors.New("工作区已变更，请全部刷新")
	}
	a.balance = balance
	for i := range a.statuses {
		if a.statuses[i].Agent == agent {
			a.statuses[i].BalanceText = balance.Text
		}
	}
	a.today = meta.today
	return nil
}
func (a *App) desktopRefresh() {
	a.inspectDesktopTools(context.Background())
	a.refreshStatus(true)
}

// The generic models endpoint alone cannot confirm the account or this
// assistant's permissions. Recheck the catalog without writing native menus.
func (a *App) manualDesktopCheck(agent string) {
	a.setView(working(agent, "正在检查连接……"))
	secret := a.secretFor(agent)
	if err := a.checkConnection(agent, secret); err != nil {
		a.fail(agent, err, "connection-test-failed", "")
		a.desktopRefresh()
		return
	}
	if a.env.OfficialLogin(agent) {
		a.setView(errorView("conflict", agent))
		a.desktopRefresh()
		return
	}
	read := a.reserveDesktopRead(agent, false)
	var catalogErr error
	var checks sync.WaitGroup
	checks.Go(func() { _, catalogErr = a.loadDesktopCatalogContext(context.Background(), read, secret, false, 1) })
	a.desktopRefresh()
	checks.Wait()
	a.mu.Lock()
	state := ""
	for _, st := range a.statuses {
		if st.Agent == agent {
			state = st.State
			break
		}
	}
	withdrawn := a.catalogWithdrawnLocked(agent)
	cat := a.publishedCatalogLocked(agent)
	a.mu.Unlock()
	v := View{Screen: "home", Agent: agent, NoticeTone: "warning"}
	switch {
	case secret == "" || secret != a.secretFor(agent):
		v.Notice = "助手配置已经变化，请重新检查连接。"
	case state == "expired" || state == "disabled" || state == "stopped" || withdrawn || errors.Is(catalogErr, errExpired):
		v.Notice = "连接或模型权限暂不可用，请核对账户和线路后重新检查。"
	case state != "ok":
		v.Notice = "暂时无法确认账户状态，已保留本机配置。"
	case cat != nil && len(cat.Models) == 0:
		v.Notice = "当前线路暂无可用模型，请检查线路与模型权限。"
	case cat != nil && cat.NeedsReplacement:
		v.Notice = "当前模型暂不可用，请到「模型与价格」中更换模型。"
	case catalogErr != nil && !errors.Is(catalogErr, errOther):
		v.Notice = "服务已响应，暂时无法确认当前模型权限。已保留原配置。"
	default:
		v.NoticeTone = ""
		v.Notice = "连接检查通过。"
		if agent == "claude" {
			v.Notice = "模型目录连接检查通过，桌面版加载情况请在打开后查看。"
		}
		if cat == nil {
			v.Notice = "网关连接检查通过，模型列表暂未更新。"
			v.NoticeTone = "info"
		}
	}
	a.setView(v)
}

// Cache only the remote check, bound to the credential it tested. Local facts,
// login conflicts and card actions are always derived again during refresh.
type desktopConnectionCheck struct {
	secret  string
	err     error
	started time.Time
}

func (a *App) applyDesktopCheck(st *AgentStatus, secret string) {
	// A timeout is inconclusive. Never let it mask a real authorization
	// rejection or a conflicting login from the other check.
	if st.State != "ok" && st.State != "offline" {
		return
	}
	withdrawn := readCatalogCache(a.origin, st.Agent, secret).Withdrawn
	a.mu.Lock()
	if withdrawn {
		a.rememberWithdrawalLocked(st.Agent, secret)
	}
	checked := a.desktopChecks[st.Agent]
	a.mu.Unlock()
	switch {
	case a.env.OfficialLogin(st.Agent):
		st.State, st.Badge, st.Button, st.Action = "conflict", "需要修复登录", "一键修好", "fix"
	case checked.secret == secret && errors.Is(checked.err, errExpired):
		st.State, st.Badge, st.Button, st.Action = "expired", "需要重新接上", "重新接上", "connect"
	case st.State == "offline" || checked.secret == secret && checked.err != nil:
		st.State, st.Badge, st.Button, st.Action = "offline", "连接待确认", "重新检查", "check"
		st.Note = "本机配置已保留，可以直接打开。发送消息仍需连通网关。"
	}
}

// New connections and repairs share model setup and recovery. Merely passing
// the credentials check is not proof that the native menu was written.
func (a *App) finishDesktopConnection(agent string, autoOpen bool) {
	if a.getView().Screen != "success" {
		a.refreshStatus(true)
		return
	}
	a.mu.Lock()
	session := a.current
	a.mu.Unlock()
	secret, configured := a.env.Configured(agent, a.origin)
	if !configured || secret == "" || session.secret != "" && (session.secret != secret || session.agent != agent) {
		a.progress(session.ticket, -1, "failed", "AUTH_INVALID")
		a.setView(errorView("reauth", agent))
		a.refreshStatus(true)
		return
	}
	a.setView(working(agent, "正在配置 "+agentName(agent)+" 的可用模型……"))
	// Reserve the catalog read first. Account and GUI checks can then overlap
	// its GET. A balance denial invalidates this exact read under connectionMu.
	read := a.reserveDesktopRead(agent, false)
	var shouldInstall bool
	var checks sync.WaitGroup
	checks.Go(func() { a.refreshStatus(true) })
	checks.Go(func() { shouldInstall = !session.keepExistingTools && a.shouldAutoInstallGUI(agent) })
	fallback, catalogErr := a.loadReservedDesktopCatalogWithNotice(read, secret, true)
	checks.Wait()
	a.mu.Lock()
	denied := errors.Is(catalogErr, errExpired)
	running := false
	for i := range a.statuses {
		st := &a.statuses[i]
		if st.Agent == agent {
			running = st.Running
			if denied && (st.State == "ok" || st.State == "withdrawn") {
				// A balance response alone cannot overturn a catalog denial.
				st.State, st.Badge, st.Button, st.Action = "expired", "需要重新接上", "重新接上", "connect"
				st.Note = ""
			}
			denied = denied || st.State == "disabled" || st.State == "expired" || st.State == "stopped"
		}
	}
	denied = denied || a.catalogWithdrawnLocked(agent)
	cat := a.publishedCatalogLocked(agent)
	a.mu.Unlock()

	v := View{Screen: "home", Agent: agent}
	name := agentName(agent)
	problem := "MODEL_UNAVAILABLE"
	switch {
	case denied:
		problem = "AUTH_INVALID"
		v.Notice = name + " 的连接已失效或已停用，请检查账户后重新接上。"
	case guiSyncIncomplete(catalogErr):
		problem = "CLIENT_NOT_RELOADED"
		v.Notice = name + " 命令行已接上。" + guiSyncError(catalogErr).Error()
	case catalogErr != nil:
		v.Notice = name + " 已经接上，模型配置尚未同步。请稍后重试或重新选择模型。"
	case cat == nil || !cat.Enabled || len(cat.Models) == 0:
		v.Notice = name + " 已经接上，当前线路暂无可用模型，请检查线路与模型权限。"
	case cat.NeedsReplacement || !catalogContainsModel(cat, cat.ActiveModel):
		v.Notice = name + " 已经接上，请在「模型与价格」中选择一个模型。"
	default:
		problem = ""
		v.Notice = name + " 已经接上，可以打开使用了。"
	}
	var flow *claudeImport
	if autoOpen && !denied && (shouldInstall || a.hasDesktopApp(agent)) {
		var conflict *guiSwitchRequest
		switch {
		case errors.As(catalogErr, &conflict) && cat != nil && cat.DesktopModel != "" && !shouldInstall:
			// Ask before touching a foreign profile. The launch handler rechecks
			// this exact challenge and the menu on approval.
			a.setView(claudeSwitchView(conflict, &claudeImport{ticket: session.ticket, scope: desktopCredentialScope(a.origin, secret)}))
			return
		case problem == "" && cat.GUIModelSynced && cat.DesktopModel != "":
			flow = &claudeImport{ticket: session.ticket, scope: desktopCredentialScope(a.origin, secret)}
		case problem == "":
			problem = "MODEL_UNAVAILABLE"
			v.Notice = "Claude 已连接，请先选择可用的桌面模型。"
		}
	}
	if !denied && shouldInstall {
		err := a.startDesktopInstallForConnection(agent, "gui", flow)
		if err != nil && flow != nil {
			a.setView(View{Screen: "home", Agent: agent, NoticeTone: "warning", Notice: "桌面版安装尚未完成，请在安装完成后打开 Claude。"})
			a.progress(session.ticket, -1, "failed", "CLIENT_NOT_RELOADED")
			return
		}
		if err == nil {
			if flow != nil {
				a.installMu.Lock()
				flow.installed = a.installations[agent].done
				a.installMu.Unlock()
				v.claudeImport = flow
			}
			if problem == "" {
				v.Notice = name + " 已接通，正在后台为你安装官方桌面版……"
			} else {
				v.Notice += "正在后台安装官方桌面版。"
			}
			v.NoticeTone = "info"
		}
	}
	if flow != nil {
		if flow.installed == nil {
			a.openImportedClaude(flow)
			return
		}
		a.progress(session.ticket, 4, "running", "")
	} else if problem == "" {
		a.progress(session.ticket, 5, "done", "")
	} else {
		a.progress(session.ticket, -1, "failed", problem)
		v.NoticeTone = "info"
		if autoOpen {
			v.NoticeTone = "warning"
		}
	}
	if !denied && fallback != "" {
		v.Notice += fallback
	}
	if running {
		v.Note = "助手还在运行。请先保存任务并关闭它，再打开以使用新的设置。"
	}
	a.setView(v)
}

func claudeSwitchView(conflict *guiSwitchRequest, flow *claudeImport) View {
	return View{
		Screen: "confirm", Agent: "claude", Action: "launch-gui", guiSwitch: conflict, claudeImport: flow,
		Line:   "Claude 桌面版正在使用其他配置，要切换到接上AI 吗？",
		Extra:  "会先备份原配置。切换后，新会话将使用接上AI 的模型和额度。可在「设置」中使用「全部恢复设置」还原。",
		Button: "备份并切换", Second: "先不", Second2: "home",
	}
}

// Manual opens and import use the same account, desktop menu, consent and price checks.
func (a *App) launchDesktop(r DesktopRequest, flow *claudeImport) error {
	secret, ok := a.env.Configured(r.Agent, a.origin)
	if !ok {
		return errors.New("请先接上这个助手")
	}
	if flow != nil && desktopCredentialScope(a.origin, secret) != flow.scope {
		return errors.New("接入账号已变更，请重新确认桌面模型")
	}
	if err := a.checkLocalLaunch(r.Agent, secret, true); err != nil {
		return err
	}
	if a.env.LaunchGUI == nil {
		return errors.New("这个版本暂不支持桌面版启动")
	}
	var watch *claudePickerWatch
	if r.Agent == "claude" {
		a.mu.Lock()
		if pending := a.view.claudeImport; flow == nil && pending != nil && pending.installed != nil {
			a.mu.Unlock()
			return errors.New("正在安装 Claude 桌面版，安装完成后将继续打开。")
		}
		if w := a.pickerWatch; flow == nil && w != nil && w.imported != nil &&
			w.epoch == a.catalogEpoch["claude"] && w.imported.scope == desktopCredentialScope(a.origin, secret) {
			// An immediate second click must not discard the import's log cursor.
			a.mu.Unlock()
			return nil
		}
		a.cancelPickerLocked()
		read := a.reserveDesktopReadLocked(r.Agent, false)
		read.gui.failedSeal = a.failedSeal
		if v := a.view; r.Confirm && v.Screen == "confirm" && v.Agent == r.Agent && v.Action == r.Action {
			read.gui.approved = v.guiSwitch
		}
		a.mu.Unlock()
		// A verified, unchanged managed menu needs neither a catalog GET nor a rewrite.
		prefs := loadConnectionModelPrefs(r.Agent, a.origin, secret)
		local := read.gui.failedSeal == "" && !prefs.ClaudeGUIPending && !prefs.ClaudeTierUnconfirmed &&
			prefs.ClaudeSyncedTier != "" && offlineClaudeDesktopModel(a.origin, secret) != ""
		var err error
		if !local {
			err = a.loadReservedDesktopCatalog(read, secret, true)
		}
		a.connectionMu.Lock()
		defer a.connectionMu.Unlock()
		if a.configuredDesktopSecret(r.Agent) != secret {
			return errors.New("接入账号已变更，请重新确认桌面模型")
		}
		var conflict *guiSwitchRequest
		if errors.As(err, &conflict) {
			a.setView(claudeSwitchView(conflict, flow))
			return nil
		}
		// Opening an existing, synchronized setup still works offline.
		prefs = loadConnectionModelPrefs(r.Agent, a.origin, secret)
		if err != nil && !(errors.Is(err, errNetwork) && !prefs.ClaudeGUIPending && !prefs.ClaudeTierUnconfirmed) {
			return fmt.Errorf("桌面模型同步失败：%w", err)
		}
		a.mu.Lock()
		catalog := a.publishedCatalogLocked("claude")
		currentTier := a.desktopTierLocked(r.Agent)
		a.mu.Unlock()
		if local || err != nil {
			entry := readCatalogCache(a.origin, r.Agent, secret)
			confirmedTier := entry.Tier
			if confirmedTier == "" && currentTier != "" {
				confirmedTier = currentTier
			} else if confirmedTier == "" && prefs.scopeChanged {
				// Older profiles recorded the tier with the synchronized menu.
				confirmedTier = prefs.ClaudeSyncedTier
			}
			cached := offlineClaudeDesktopModel(a.origin, secret)
			if cached == "" || confirmedTier == "" || prefs.ClaudeSyncedTier != confirmedTier || entry.Withdrawn {
				return errors.New("无法确认桌面模型，请联网刷新后再打开")
			}
			if entry.Catalog != nil && entry.Tier == confirmedTier {
				catalog = entry.Catalog
				a.decorateCatalog(r.Agent, secret, catalog)
			}
			if catalog != nil {
				gui := claudeDesktopCatalog(catalog, prefs.ClaudeDesktopByTier[catalog.Tier])
				if catalog.Tier != prefs.ClaudeSyncedTier || !desktopMenuSynced(a.origin, secret, &gui) {
					return errors.New("当前线路的桌面清单待同步，请联网刷新后再打开")
				}
			} else if strings.Contains(strings.ToLower(cached), "opus") && !prefs.desktopOpusApproved(prefs.ClaudeSyncedTier, cached) {
				return errors.New("无法确认桌面模型价格，请联网刷新后再打开")
			}
		} else if catalog == nil {
			return errors.New("当前线路的桌面清单待同步，请联网刷新后再打开")
		}
		if catalog != nil {
			model := catalog.DesktopModel
			if model == "" {
				if gui := claudeDesktopCatalog(catalog, ""); catalog.Enabled && len(gui.Models) > 0 {
					return errors.New("请先为当前线路选择桌面默认模型")
				}
				return errors.New("当前线路没有可用的 Claude 桌面模型，请使用命令行或切换线路")
			}
			if strings.Contains(strings.ToLower(model), "opus") && !prefs.desktopOpusApproved(catalog.Tier, model) {
				if !r.Confirm || a.desktopOpusConfirmation(catalog.Tier, prefs.ClaudeScope) != model {
					price := ""
					for _, m := range catalog.Models {
						if m.ID == model && m.InputCNY != nil && m.OutputCNY != nil {
							price = fmt.Sprintf("，每百万 token 输入 ¥%.2f、输出 ¥%.2f，缓存另计", *m.InputCNY, *m.OutputCNY)
						}
					}
					a.setView(View{Screen: "confirm", Agent: "claude", claudeImport: flow, Line: "桌面版将使用 " + model + price, Note: model, Data: map[string]string{"tier": catalog.Tier, "scope": prefs.ClaudeScope}, Button: "使用此模型打开", Action: "launch-gui", Second: "取消", Second2: "home"})
					return nil
				}
				prefs.approveDesktopOpus(catalog.Tier, model)
				if err := saveModelPrefs(prefs); err != nil {
					return err
				}
			}
		}
		if a.env.SyncGUIModels == nil && catalog != nil {
			gui := claudeDesktopCatalog(catalog, catalog.DesktopModel)
			if !desktopMenuSynced(a.origin, secret, &gui) {
				return errGUIChanged
			}
		}
		if a.env.watchClaudePicker {
			watch = prepareClaudePicker(a.origin, secret, catalog)
			watch.imported = flow
		}
	}
	if err := a.env.LaunchGUI(r.Agent, secret, a.origin); err != nil {
		if errors.Is(err, errCodexUserKey) {
			a.setView(View{Screen: "error", Agent: "codex", Line: err.Error(), Button: "前往网页核对账户", Action: "switch-account"})
			return nil
		}
		if a.env.GOOS == "windows" && errors.Is(err, errGUIStartItemMissing) {
			a.setView(View{Screen: "notice", Agent: r.Agent, Line: "Windows 没能打开桌面版的启动项，原有设置已保留。", Button: "检查启动项", Action: "check-registration"})
			return nil
		}
		return err
	}
	if watch != nil {
		a.beginClaudePickerWatch(watch)
	} else {
		a.setLaunchNotice(View{Screen: "home", Agent: r.Agent, NoticeTone: "info", Notice: "已请求打开官方桌面版，请在新窗口中继续。"})
	}
	return nil
}

// DesktopAction serializes mutations, allowing independent launches. Only explicitly enumerated
// operations are available; there is no generic process or filesystem API.
func (a *App) DesktopAction(r DesktopRequest) error {
	switch r.Action {
	case "balance-refresh", "refresh", "home", "cancel-install", "check-updates", "restore", "restore-confirm", "sign-out", "sign-out-confirm", "support", "recharge", "open-pricing", "open-web", "usage-load", "skills-catalog-load", "switch-account", "pick-work-dir", "set-work-dir":
	default:
		if !validAgent(r.Agent) {
			return errors.New("请选择 Claude Code 或 Codex")
		}
	}
	r = a.reserveDesktopRequest(r)
	switch r.Action {
	case "refresh":
		a.desktopHydrate(context.Background(), true)
	case "home":
		if v := a.getView(); v.Action == "launch-gui" && v.claudeImport != nil {
			// The user declined an in-progress switch or price confirmation.
			a.progress(v.claudeImport.ticket, -1, "failed", "CLIENT_NOT_RELOADED")
		}
		a.setView(View{Screen: "home"})
	case "cancel-install":
		a.cancelDesktopInstall(r.Agent)
	case "install-suite":
		a.setView(View{Screen: "home"})
		component := "all"
		if a.env.ToolSnapshot != nil {
			for _, tool := range a.env.ToolSnapshot() {
				if tool.Agent != r.Agent {
					continue
				}
				// A stale retry button must not start an all-component install
				// (or resync the connection) over an existing installation.
				if tool.GUIInstalled && tool.CLIInstalled {
					a.refreshRuntimeEvidence()
					a.setView(View{Screen: "home", Agent: r.Agent, Notice: "已检测到桌面版和命令行，无需重复安装。请先尝试打开，或单独检查桌面版。"})
					return nil
				}
				if tool.CLIProbeFailed && !tool.CLIInstalled {
					return errCLIProbe
				}
				if tool.GUIProbeFailed {
					if tool.CLIInstalled {
						return errGUIProbe
					}
					component = "cli"
					continue
				}
				if tool.GUIInstalled && !tool.CLIInstalled {
					component = "cli"
				}
				if tool.CLIInstalled && !tool.GUIInstalled && tool.GUIAvailable {
					component = "gui"
				}
			}
		}
		return a.startDesktopInstall(r.Agent, component)
	case "update-tool":
		// Fixed destinations only. The renderer never supplies an arbitrary URL.
		if r.Mode == "guide-cli" {
			if r.Agent == "claude" {
				return a.env.Open("https://code.claude.com/docs/en/setup")
			}
			return a.env.Open("https://developers.openai.com/codex/cli/")
		}
		if r.Mode == "guide-gui" {
			if r.Agent == "claude" {
				if a.env.GOOS == "windows" && a.env.ToolSnapshot != nil {
					for _, tool := range a.env.ToolSnapshot() {
						c := tool.GUIInstall
						if tool.Agent == r.Agent && c != nil && c.Source == "msstore" && c.Failure != nil && c.Failure.Code == "channel" {
							return a.env.Open("https://apps.microsoft.com/detail/9p6k58ths811")
						}
					}
				}
				return a.env.Open("https://claude.com/download")
			}
			return a.env.Open("https://chatgpt.com/download/")
		}
		if r.Mode != "" && r.Mode != "cli" && r.Mode != "gui" {
			return errors.New("请选择命令行或桌面版")
		}
		checkCLI, checkGUI := false, false
		if a.env.ToolSnapshot != nil {
			for _, tool := range a.env.ToolSnapshot() {
				if tool.Agent == r.Agent {
					if tool.CLIProbeFailed && r.Mode == "cli" {
						return errCLIProbe
					}
					if tool.GUIProbeFailed && r.Mode == "gui" {
						return errGUIProbe
					}
					checkCLI = r.Mode != "gui" && tool.updatable("cli")
					checkGUI = r.Mode != "cli" && tool.updatable("gui")
					if r.Mode == "" && tool.needsGUIRecheck() {
						checkGUI = false
						if !checkCLI {
							return errors.New("上次桌面版安装未完成，请先检查本机状态，再单独重试桌面版")
						}
					}
				}
			}
		}
		if !checkCLI && !checkGUI {
			return errors.New("没有可直接更新的组件，请重新检查更新")
		}
		if checkGUI {
			running, err := a.env.guiProcessState(r.Agent)
			if err != nil {
				return errGUIProbe
			}
			if running {
				return errors.New("请先保存任务并关闭这个助手，再更新")
			}
		}
		if checkCLI && a.env.Running(r.Agent) {
			return errors.New("请先保存任务并关闭这个助手，再更新")
		}
		a.setView(View{Screen: "home"})
		component := "update"
		if !checkGUI {
			component = "update-cli"
		} else if !checkCLI {
			component = "update-gui"
		}
		return a.startDesktopInstall(r.Agent, component)
	case "check-updates":
		if r.Mode == "runtime" {
			a.refreshRuntimeEvidence()
			return nil
		}
		a.startUpdateCheck()
	case "open-web":
		a.mu.Lock()
		ws := a.workspace
		a.mu.Unlock()
		target := a.web() + "/account"
		if ws != nil && ws.Kind == "team" {
			target = a.web() + "/team"
		}
		if err := a.env.Open(target); err != nil {
			return errors.New("没能打开浏览器，请访问 jieshangai.com")
		}
	case "switch-account":
		agent := r.Agent
		if !validAgent(agent) {
			_, claudeOK := a.env.Configured("claude", a.origin)
			_, codexOK := a.env.Configured("codex", a.origin)
			if codexOK && !claudeOK {
				agent = "codex"
			} else {
				agent = "claude"
			}
		}
		if err := a.env.Open(a.web() + "/download?agent=" + agent + "&continue=1"); err != nil {
			return errors.New("没能打开浏览器，请访问 jieshangai.com")
		}
	case "balance-refresh":
		return a.refreshDesktopBalance()
	case "usage-load":
		_, err := a.fetchReservedUsage(r.Range, r.read)
		return err
	case "catalog-load":
		err := a.loadReservedDesktopCatalog(r.read, "", false)
		if err != nil {
			if errors.Is(err, errExpired) {
				return errors.New("连接凭证已失效，请回首页重新接上后再看可用模型")
			}
			return errors.New("暂时读不到可用模型清单，请稍后再试")
		}
	case "recharge":
		a.mu.Lock()
		ws := a.workspace
		a.mu.Unlock()
		if r.Agent != "" {
			var err error
			ws, err = a.assistantRechargeWorkspace(r.Agent)
			if err != nil {
				return err
			}
		}
		target := a.web() + "/account"
		if ws != nil && ws.Kind == "team" {
			target = a.web() + "/team"
		}
		if ws == nil || (ws.Kind != "team" && ws.Kind != "personal") {
			return errors.New("暂时无法确认充值工作区，请先刷新账户再充值")
		}
		if err := a.env.Open(target); err != nil {
			return errors.New("没能打开浏览器，请访问 jieshangai.com")
		}
	case "open-pricing":
		if err := a.env.Open(a.web() + "/models"); err != nil {
			return errors.New("没能打开浏览器，请访问 jieshangai.com/models")
		}
	case "pick-work-dir", "set-work-dir":
		chosen, _, err := setWorkDir(r.WorkDir)
		if err != nil {
			return err
		}
		label := chosen
		if idx := strings.LastIndexAny(chosen, `/\`); idx >= 0 && idx+1 < len(chosen) {
			label = chosen[idx+1:]
		}
		a.setView(View{Screen: "home", Notice: "已切换命令行工作目录：" + label})
	case "support":
		if !hasSupport() {
			return errors.New("暂时没有可用的客服联系方式")
		}
		a.act("support", "claude")
	case "prompts-list", "prompt-save", "prompt-enable", "prompt-delete":
		var list []Prompt
		var err error
		switch r.Action {
		case "prompts-list":
			list, err = ListPrompts(r.Agent)
		case "prompt-save":
			list, err = SavePrompt(r.Agent, r.PromptID, r.Name, r.Content)
		case "prompt-enable":
			list, err = EnablePrompt(r.Agent, r.PromptID)
		default:
			list, err = DeletePrompt(r.Agent, r.PromptID)
		}
		if err != nil {
			return err
		}
		cachePrompts(r.Agent, list)
	case "skills-catalog-load":
		return a.loadReservedRemoteSkillsCatalog(r.read.epoch, r.read.sequence, r.Agent)
	case "skills-list", "skill-import", "skill-import-zip", "skill-install-remote", "skill-enable", "skill-disable", "skill-delete":
		var list []Skill
		var err error
		switch r.Action {
		case "skill-import-zip":
			list, err = ImportSkillZip(r.Agent, r.SkillZip)
		case "skill-install-remote":
			list, err = a.installRemoteSkill(r.Agent, r.SkillDir)
		case "skills-list":
			list, err = ListSkills(r.Agent)
		case "skill-import":
			list, err = ImportSkill(r.Agent, r.SkillDir)
		case "skill-enable", "skill-disable":
			list, err = SetSkillEnabled(r.Agent, r.SkillDir, r.Action == "skill-enable")
		default:
			list, err = DeleteSkill(r.Agent, r.SkillDir)
		}
		if err != nil {
			return err
		}
		cacheSkills(r.Agent, list)
		if r.Action == "skill-install-remote" {
			a.setView(View{
				Screen: "home",
				Agent:  r.Agent,
				Notice: "已一键安装并启用 Skill（" + strings.TrimSpace(r.SkillDir) + "），新开的会话会自动加载。",
			})
		}
	case "mcp-list", "mcp-save", "mcp-enable", "mcp-disable", "mcp-delete":
		// Claude Code rewrites ~/.claude.json from memory while it runs and would
		// drop the change, so edits wait until it is closed.
		if r.Action != "mcp-list" && r.Agent == "claude" && a.env.Running("claude") {
			return errors.New("请先关闭 Claude Code，再修改 MCP 服务")
		}
		var list []MCPServer
		var err error
		switch r.Action {
		case "mcp-list":
			list, err = ListMCP(r.Agent)
		case "mcp-save":
			if r.MCP == nil {
				return errors.New("请填写 MCP 服务")
			}
			list, err = SaveMCP(r.Agent, *r.MCP)
		case "mcp-enable", "mcp-disable":
			list, err = SetMCPEnabled(r.Agent, r.PromptID, r.Action == "mcp-enable")
		default:
			list, err = DeleteMCP(r.Agent, r.PromptID)
		}
		if err != nil {
			return err
		}
		cacheMCP(r.Agent, list)
	case "resume-write":
		return a.resumeWrite(r)
	case "connect", "connect-ticket":
		autoOpen := a.windowsClaudeImport(r.Agent)
		if autoOpen && r.Action == "connect" && r.Confirm {
			v := a.getView()
			if v.Screen != "confirm" || v.Action != "connect" || v.claudeImport == nil {
				return errors.New("这次导入已取消，请重新发起。")
			}
			if v.claudeImport.scope != desktopCredentialScope(a.origin, a.configuredDesktopSecret("claude")) {
				return errors.New("Claude 的连接已更改，本次导入已取消。")
			}
			if v.claudeImport.ticket != "" {
				r.Action, r.Ticket = "connect-ticket", v.claudeImport.ticket
			}
		}
		if r.Action == "connect-ticket" {
			if !reTicket.MatchString(r.Ticket) {
				return errors.New("连接无效，请回网页重新接上")
			}
			if a.seenTickets[r.Ticket] {
				return nil
			}
			if autoOpen && a.pauseClaudeImport(r.Ticket) {
				return nil
			}
			a.seenTickets[r.Ticket] = true
			a.setView(connecting(r.Agent, 1))
			a.connect(r.Agent, r.Ticket, webTicket)
		} else if a.hasClientAuth() {
			if autoOpen && a.pauseClaudeImport("") {
				return nil
			}
			a.setView(connecting(r.Agent, 1))
			a.connectFromAuth(r.Agent)
		} else {
			a.setView(errorView("reauth", r.Agent))
		}
		a.finishDesktopConnection(r.Agent, autoOpen)
	case "install":
		err := a.installDesktopComponent(r.Agent, "cli")
		a.desktopLocalRefresh()
		if err != nil || !a.env.FindCLI(r.Agent) {
			a.setView(desktopInstallFailure(r.Agent, "cli", err))
			return nil
		}
		a.setView(View{Screen: "home", Notice: "安装好了，现在可以接上。"})
	case "launch":
		if !a.env.FindCLI(r.Agent) {
			return errors.New("请先安装这个助手")
		}
		secret, ok := a.env.Configured(r.Agent, a.origin)
		if !ok {
			return errors.New("请先接上这个助手")
		}
		if err := a.checkLocalLaunch(r.Agent, secret, false); err != nil {
			return err
		}
		if !(r.Agent == "codex" && a.env.GOOS == "windows") && a.env.Running(r.Agent) {
			a.setView(View{Screen: "notice", Agent: r.Agent, Line: "请先保存正在进行的任务，并关闭这个助手。接上AI不会替你关闭任务。", Button: "已关闭，打开助手", Action: "launch"})
			return nil
		}
		if err := a.env.Launch(r.Agent, secret); err != nil {
			return errors.New("没能打开助手，请再试一次或联系客服")
		}
		a.setLaunchNotice(View{Screen: "home", Agent: r.Agent, NoticeTone: "info", Notice: "已请求打开 " + agentName(r.Agent) + "，请在新窗口中继续。"})
	case "check-workspace", "enable-workspace":
		if r.Agent != "claude" || a.env.GOOS != "windows" || a.env.WorkspaceCheck == nil {
			return errors.New("此操作仅适用于 Windows 上的 Claude 桌面版")
		}
		return a.env.WorkspaceCheck(context.Background(), r.Action == "enable-workspace", r.Action == "check-workspace")
	case "check-registration":
		return a.desktopRegistration(r)
	case "open-app-repair":
		if a.env.GOOS != "windows" {
			return errors.New("此操作仅适用于 Windows")
		}
		if err := a.env.Open("ms-settings:appsfeatures"); err != nil {
			return err
		}
		// Do not reopen the old repair prompt when returning from Settings.
		a.mu.Lock()
		if a.view.Action == r.Action && a.view.Agent == r.Agent && a.view.Screen == "notice" {
			a.view = View{Screen: "home"}
		}
		a.mu.Unlock()
		return nil
	case "launch-gui":
		var flow *claudeImport
		if v := a.getView(); r.Confirm && v.Screen == "confirm" && v.Action == r.Action && v.Agent == r.Agent {
			flow = v.claudeImport
		}
		err := a.launchDesktop(r, flow)
		if flow != nil && err != nil {
			a.progress(flow.ticket, -1, "failed", "CLIENT_NOT_RELOADED")
		}
		return err
	case "check":
		a.manualDesktopCheck(r.Agent)
	case "test-chat":
		a.setView(working(r.Agent, "正在发送真实测试消息……"))
		usedModel, elapsed, err := a.confirmedTestChat(r)
		if err != nil {
			a.setView(View{Screen: "home"})
			return err
		}
		notice := fmt.Sprintf("对话已通（%s · 耗时 %dms），打开 %s 就能直接发话。", usedModel, elapsed.Milliseconds(), agentName(r.Agent))
		if r.Agent == "claude" {
			notice = fmt.Sprintf("命令行模型对话已通（%s · 耗时 %dms）。", usedModel, elapsed.Milliseconds())
		}
		a.setView(View{Screen: "home", Agent: r.Agent, Notice: notice})
		a.desktopRefresh()
	case "switch-tier", "check-tier", "sync-catalog":
		secret, ok := a.env.Configured(r.Agent, a.origin)
		if !ok || secret == "" {
			return errors.New("请先接上这个助手。")
		}
		notice := ""
		switch r.Action {
		case "switch-tier":
			label, err := a.switchTier(r.Agent, r.Tier)
			if errors.Is(err, errTierUnconfirmed) {
				a.setView(View{Screen: "home", Agent: r.Agent, SwitchStatus: "check-tier", Notice: err.Error()})
				return nil
			}
			if err != nil {
				a.setView(View{Screen: "home", Agent: r.Agent, SwitchStatus: "retry", Notice: err.Error()})
				return nil
			}
			notice = "已切到「" + label + "」线路。"
		case "check-tier":
			_, meta, tm, cs := a.checkDesktopBalance(r.Agent, secret, 1)
			if cs != connOK || meta == nil || tm.tier == "" {
				return errors.New("仍未确认当前线路，请稍后重新检查。")
			}
			label, err := a.applyDesktopTier(r.Agent, secret, tm)
			if err != nil {
				return err
			}
			notice = "已确认当前线路为「" + label + "」。"
		}
		status := "done"
		// The tier controls report partial success promptly. The separate sync
		// action uses the resilient read budget to recover the model menu.
		attempts := 1
		if r.Action == "sync-catalog" {
			attempts = gatewayReadAttempts
		}
		syncNote, err := a.loadDesktopCatalogContext(context.Background(), a.reserveDesktopRead(r.Agent, false), secret, true, attempts)
		if err != nil {
			status = "sync-catalog"
			notice += syncNote
			if guiSyncIncomplete(err) {
				notice += "命令行配置已更新。" + err.Error()
			} else {
				notice += "本地模型清单暂未同步。"
			}
		} else {
			notice += syncNote
			if notice == "" {
				notice = "模型清单已同步。"
			}
			notice += desktopRestartHint
		}
		a.setView(View{Screen: "home", Agent: r.Agent, SwitchStatus: status, Notice: notice})
	case "select-model":
		a.refreshRuntimeEvidence()
		read := a.beginDesktopRead(a.reserveDesktopRead(r.Agent, false), "")
		secret := read.secret
		if secret == "" {
			return errors.New("请先接上 " + agentName(r.Agent) + " 再切换默认模型")
		}
		cat, err := a.fetchDesktopCatalog(r.Agent, secret)
		a.connectionMu.Lock()
		defer a.connectionMu.Unlock()
		if current, ok := a.env.Configured(r.Agent, a.origin); !ok || current != secret {
			return errors.New("接入账号已变更，请刷新模型列表后再试")
		}
		if !a.applyDesktopRead(read, true, func(bool) {}) {
			return errors.New("线路或账号已变化，请刷新模型清单再选择")
		}
		recorded := a.recordCatalogResultLocked(read, cat, err)
		if err != nil || cat == nil || !cat.Enabled || len(cat.Models) == 0 {
			return errors.New("暂时读不到当前线路的模型列表，请稍后再试")
		}
		if !recorded {
			return errors.New("模型清单已变化，请刷新后再选择")
		}
		prefs := loadConnectionModelPrefs(r.Agent, a.origin, secret)
		mode := strings.ToLower(strings.TrimSpace(r.Mode))
		chosenModel := strings.TrimSpace(r.Model)
		summary := ""
		if r.Agent == "claude" {
			switch {
			case mode == "desktop":
				if r.Tier != "" && r.Tier != cat.Tier {
					return errors.New("线路已变化，请重新打开本档清单再选择")
				}
				gui := claudeDesktopCatalog(cat, chosenModel)
				if chosenModel == "" || gui.DefaultModel != chosenModel {
					return errors.New("该模型无法用于 Claude 桌面版")
				}
				prefs.setDesktopModel(cat.Tier, chosenModel)
				// Choosing a model is not approving its price: an Opus choice is
				// confirmed with the price on the next launch unless the caller
				// explicitly confirmed it here.
				if r.Confirm && strings.Contains(strings.ToLower(chosenModel), "opus") {
					prefs.approveDesktopOpus(cat.Tier, chosenModel)
				}
				summary = "桌面版 " + chosenModel
			case mode == "native" && chosenModel == "":
				prefs.ClaudeMode = "native"
				prefs.ClaudeModel = ""
				sel := resolveClaudeSelection(cat, prefs)
				summary = "原版 Claude 三档（主力 " + sel.activeModel + "）"
			case mode == "cn":
				if chosenModel == "" && len(cat.CnAlternatives) > 0 {
					chosenModel = cat.CnAlternatives[0].ID
				}
				if chosenModel == "" || !catalogContainsModel(cat, chosenModel) {
					return errors.New("当前线路暂不支持国产平替模型，可切换到省钱或均衡线路")
				}
				prefs.ClaudeMode = "cn"
				prefs.ClaudeModel = chosenModel
				summary = "国产省钱平替（" + chosenModel + "）"
			default:
				if chosenModel == "" || !catalogContainsModel(cat, chosenModel) {
					return errors.New("该模型在当前线路不可用，请刷新模型清单后再试")
				}
				if catalogModelIsCN(cat, chosenModel) || !strings.HasPrefix(strings.ToLower(chosenModel), "claude") {
					prefs.ClaudeMode = "cn"
				} else {
					prefs.ClaudeMode = "native"
				}
				prefs.ClaudeModel = chosenModel
				summary = chosenModel
			}
		} else {
			if chosenModel == "" || !catalogContainsModel(cat, chosenModel) {
				return errors.New("该模型在当前线路不可用，请刷新模型清单后再试")
			}
			prefs.CodexModel = chosenModel
			summary = chosenModel
		}
		snapshot := cloneDesktopCatalog(cat)
		_, writeErr := a.writeDesktopCatalogWithPrefs(r.Agent, secret, snapshot, &prefs, false, guiWriteOptions{})
		if writeErr != nil && !guiSyncIncomplete(writeErr) {
			return errors.New("没能写入本地配置文件，默认模型未切换，请检查文件权限后再试")
		}
		prefErr := saveModelPrefs(prefs)
		a.mu.Lock()
		// A catalog page opened during this switch may still have an older
		// response in flight. It must not replace the confirmed selection.
		if a.catalogRequests != nil {
			a.catalogRequests[r.Agent]++
		}
		a.publishCatalogLocked(read, snapshot)
		a.mu.Unlock()
		if prefErr != nil {
			return errors.New("本地配置已写入，但偏好未保存，请重试。")
		}
		if guiSyncIncomplete(writeErr) {
			notice := "命令行已切换到 " + snapshot.ActiveModel + "。"
			if mode == "desktop" {
				notice = "已保存本档桌面默认模型。"
			}
			a.setView(View{Screen: "home", Agent: r.Agent, SwitchStatus: "sync-catalog", Notice: notice + writeErr.Error()})
		} else {
			a.setView(View{Screen: "home", Agent: r.Agent, SwitchStatus: "done", Notice: "新会话将使用 " + summary + "。" + desktopRestartHint})
		}
	case "repair", "logout-confirm":
		if a.env.InvalidateTools != nil {
			a.env.InvalidateTools(r.Agent)
		}
		previous := a.getView()
		a.setView(working(r.Agent, "正在修复 "+agentName(r.Agent)+"……"))
		if a.env.OfficialLogin(r.Agent) {
			if r.Action != "logout-confirm" || !r.Confirm || previous.Screen != "confirm" || previous.Action != "logout-confirm" || previous.Agent != r.Agent {
				a.setView(View{Screen: "confirm", Agent: r.Agent, Line: "修复需要退出这个助手的官方账号。你的官方订阅不会改变。", Button: "确认退出并修复", Action: "logout-confirm", Second: "先不", Second2: "home"})
				return nil
			}
			if err := a.env.Logout(r.Agent); err != nil {
				return errors.New("没能退出官方账号，请手动退出后重试")
			}
		}
		secret, ok := a.env.Configured(r.Agent, a.origin)
		checkErr := errExpired
		if ok {
			checkErr = a.checkConnection(r.Agent, secret)
		}
		if errors.Is(checkErr, errNetwork) {
			a.fail(r.Agent, checkErr, "connection-test-failed", "")
			return nil
		}
		if ok && checkErr == nil {
			a.mu.Lock()
			a.current = session{agent: r.Agent, secret: secret}
			a.mu.Unlock()
			a.finish(r.Agent, true)
		} else if a.hasClientAuth() {
			a.connectFromAuth(r.Agent)
		} else {
			a.setView(errorView("reauth", r.Agent))
		}
		a.finishDesktopConnection(r.Agent, false)
	case "restore", "sign-out":
		return a.confirmRestore(r)
	case "restore-confirm", "sign-out-confirm":
		v := a.getView()
		if !r.Confirm || v.Screen != "confirm" || v.Action != r.Action || v.Agent != r.Agent || v.restoreTarget == nil || *v.restoreTarget != a.restoreTarget() {
			return errors.New("请先确认要恢复的设置")
		}
		for _, op := range a.installTaskSnapshot() {
			if op.Busy {
				return errors.New("请先完成或取消安装")
			}
		}
		a.setView(working(r.Agent, "正在恢复设置……"))
		var cleanupErr error
		notice := "两个助手的接上AI设置已经恢复。"
		if r.Agent != "" {
			if err := a.restoreAssistant(r.Agent, *v.restoreTarget); err != nil {
				return errors.New("还原未完成，请关闭该助手并检查配置文件和备份后重试")
			}
			notice = agentName(r.Agent) + " 已还原，另一个助手和本机登录已保留。"
		} else {
			if _, err := a.restoreConnections(); err != nil {
				return errors.New("没能完整恢复，请联系客服")
			}
			cleanupErr = clearDesktopAddons()
			if r.Action == "sign-out-confirm" {
				removeErr := a.clearClientAuth()
				if removeErr != nil || loadClientAuth(a.origin) != "" {
					cleanupErr = errors.Join(cleanupErr, errors.New("本机登录授权仍存在，请检查文件权限并重试退出"))
				}
				notice = "已退出本机并还原两个助手。"
			}
		}
		for _, agent := range []string{"claude", "codex"} {
			if list, err := ListMCP(agent); err == nil {
				cacheMCP(agent, list)
			}
			if list, err := ListSkills(agent); err == nil {
				cacheSkills(agent, list)
			}
		}
		a.mu.Lock()
		a.current = session{}
		a.ticket = ""
		a.balance = nil
		a.walletAgent = ""
		a.walletKey = ""
		a.walletEpoch++
		a.accountLabel = ""
		a.workspace = nil
		a.today = nil
		a.usage = nil
		clear(a.catalogs)
		a.skillCatalog = nil
		a.desktopChecks = make(map[string]desktopConnectionCheck)
		a.mu.Unlock()
		a.setView(View{Screen: "home"})
		a.desktopRefresh()
		if cleanupErr != nil {
			return fmt.Errorf("接入设置已恢复，但清理未完成：%w", cleanupErr)
		}
		a.setView(View{Screen: "home", Notice: notice})
	default:
		return errors.New("这个操作不可用")
	}
	return nil
}

// listOnly reports the read-only list actions that bypass the serial worker.
func listOnly(action string) bool {
	switch action {
	case "prompts-list", "mcp-list", "skills-list", "skills-catalog-load", "usage-load", "catalog-load", "balance-refresh":
		return true
	}
	return false
}

// ServeDesktop exposes JSON Lines over private pipes, never over HTTP.
// EOF terminates the process; writes are serialized, snapshots remain readable
// while the worker installs a CLI or waits on the gateway.
func (a *App) ServeDesktop(input io.Reader, output io.Writer) error {
	ctx, cancel := context.WithCancel(context.Background())
	publisher := desktopPublisher{ctx: ctx, output: output, app: a}
	emit := func(id, message string) { publisher.emitState(id, message, false) }
	jobs := make(chan DesktopRequest, 8)
	refreshJobs := make(chan string, 8)
	refreshDone := make(chan struct{})
	defer func() {
		cancel()
		a.mu.Lock()
		a.cancelPickerLocked()
		a.mu.Unlock()
		a.cancelDesktopInstall()
		a.installMu.Lock()
		pending := []chan struct{}{refreshDone}
		for report := range a.progressReports {
			pending = append(pending, report)
		}
		for _, op := range a.installations {
			if op.state.Busy {
				pending = append(pending, op.done)
			}
		}
		a.installMu.Unlock()
		timer := time.NewTimer(1500 * time.Millisecond)
		defer timer.Stop()
		for _, task := range pending {
			select {
			case <-task:
			case <-timer.C:
				return
			}
		}
	}()
	run := func(r DesktopRequest) {
		err := a.DesktopAction(r)
		message := ""
		if err != nil {
			message = err.Error()
			switch r.Action {
			case "launch", "launch-gui", "switch-tier", "select-model", "check-tier", "sync-catalog":
				// The renderer keeps errors and recovery at the initiating control.
			default:
				a.setView(View{Screen: "error", Agent: r.Agent, Line: message, Button: "返回首页", Action: "home"})
			}
		}
		emit(r.ID, message)
	}
	go func() {
		// One launch per assistant, with a barrier before any mutation.
		var launches sync.WaitGroup
		slots := map[string]chan struct{}{"claude": make(chan struct{}, 1), "codex": make(chan struct{}, 1)}
		for {
			flow := a.getView().claudeImport
			var installed <-chan struct{}
			if flow != nil {
				installed = flow.installed
			}
			select {
			case <-ctx.Done():
				return
			case <-installed:
				launches.Wait()
				if ctx.Err() != nil {
					return
				}
				a.resumeClaudeInstall(flow)
			case r := <-jobs:
				if (r.Action == "launch" || r.Action == "launch-gui") && validAgent(r.Agent) {
					slot := slots[r.Agent]
					select {
					case slot <- struct{}{}:
						launches.Go(func() { defer func() { <-slot }(); run(r) })
					default:
						emit(r.ID, "这个助手正在打开，请稍候")
					}
					continue
				}
				launches.Wait()
				if ctx.Err() != nil {
					return
				}
				run(r)
			}
		}
	}()
	var cachedTools map[string]ToolStatus
	if a.env.ToolSnapshot != nil {
		cachedTools = make(map[string]ToolStatus)
		for _, tool := range a.env.ToolSnapshot() {
			cachedTools[tool.Agent] = tool
		}
	}
	for _, agent := range []string{"claude", "codex"} {
		secret, configured := a.env.Configured(agent, a.origin)
		installed, inspected := false, false
		if cachedTools != nil {
			// A cold --version process can take seconds. Publish cached facts and
			// start reading the pipe before the serial worker performs any probes.
			installed, inspected = cachedTools[agent].CLIInstalled, cachedTools[agent].Inspected
		}
		st := AgentStatus{Agent: agent, Name: agentName(agent), Installed: installed, Configured: configured, State: "none", Badge: badgeUnconnected}
		switch {
		case configured:
			st.State, st.Badge = "checking", "已配置"
		case !inspected:
			st.State, st.Badge = "checking", "正在检查本机应用"
		case !installed:
			st.State, st.Badge = "nocli", badgeNoCLI
		}
		withdrawn := configured && readCatalogCache(a.origin, agent, secret).Withdrawn
		a.mu.Lock()
		a.bindCatalogCredentialLocked(agent, secret)
		if withdrawn {
			a.rememberWithdrawalLocked(agent, secret)
		}
		a.statuses = append(a.statuses, st)
		a.mu.Unlock()
	}
	a.hydrateOfflineCatalogs()
	emit("", "")
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				publisher.emitState("", "", true)
			}
		}
	}()
	go func() {
		defer close(refreshDone)
		a.serveDesktopRefreshes(ctx, refreshJobs, emit)
	}()
	reader := bufio.NewReader(input)
	line := make([]byte, 0, 4096)
	for {
		var readErr error
		line, readErr = readDesktopLine(reader, line)
		if errors.Is(readErr, errDesktopRequestTooLarge) {
			publisher.writeReply(desktopReply{ID: desktopRequestID(line), Error: readErr.Error()})
			continue
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		var r DesktopRequest
		d := json.NewDecoder(bytes.NewReader(line))
		d.DisallowUnknownFields()
		if err := d.Decode(&r); err != nil {
			publisher.writeReply(desktopReply{ID: desktopRequestID(line), Error: "请求格式无效"})
			continue
		}
		var extra any
		if err := d.Decode(&extra); err != io.EOF || len(r.ID) == 0 || len(r.ID) > 64 {
			publisher.writeReply(desktopReply{ID: desktopRequestID(line), Error: "请求格式无效"})
			continue
		}
		if r.Action == "state" {
			emit(r.ID, "")
			continue
		}
		if r.Action == "refresh" {
			select {
			case refreshJobs <- r.ID:
			default:
				publisher.writeReply(desktopReply{ID: r.ID, Error: "刷新正在进行，请稍后再试"})
			}
			continue
		}
		if r.Action == "cancel-install" {
			if r.Agent != "" && !validAgent(r.Agent) {
				publisher.writeReply(desktopReply{ID: r.ID, Error: "应用无效"})
				continue
			}
			a.cancelDesktopInstall(r.Agent)
			emit(r.ID, "")
			continue
		}
		// List reads bypass the mutation worker. Their own admission rules
		// keep results consistent with reconnects and other writes.
		if listOnly(r.Action) {
			// Scheduling may reverse goroutine start order. Reserve sequence and
			// wallet epoch here; configuration reads still run off the scanner.
			r = a.reserveDesktopRequest(r)
			go func(r DesktopRequest) {
				if r.Action == "mcp-list" && r.PromptID != "" {
					detail, err := readMCPDetail(r.Agent, r.PromptID)
					reply := desktopReply{ID: r.ID, MCPDetail: detail}
					if err != nil {
						reply.Error = err.Error()
					}
					publisher.writeReply(reply)
					return
				}
				message := ""
				if err := a.DesktopAction(r); err != nil {
					message = err.Error()
				}
				emit(r.ID, message)
			}(r)
			continue
		}
		select {
		case jobs <- r:
		default:
			publisher.writeReply(desktopReply{ID: r.ID, Error: "操作正在进行，请稍后再试"})
		}
	}
}
