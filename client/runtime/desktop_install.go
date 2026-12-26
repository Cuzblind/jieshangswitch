package clientruntime

import (
	"context"
	"errors"
	"strings"
	"time"
)

type InstallTask struct {
	Component string `json:"component,omitempty"`
	Agent     string `json:"agent"`
	Line      string `json:"line"`
	Busy      bool   `json:"busy"`
	Error     string `json:"error,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
}
type desktopInstallation struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	state  InstallTask
}

var errInstallNetwork = errors.New("installer download unavailable")
var errInstallDependency = errors.New("installer prerequisite unavailable")

type UpdateCheckState struct {
	Checking  bool   `json:"checking"`
	Error     string `json:"error,omitempty"`
	CheckedAt string `json:"checkedAt,omitempty"`
}

func (a *App) updateSnapshot() UpdateCheckState {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	return a.toolUpdates
}
func (a *App) startUpdateCheck() {
	if a.env.CheckToolUpdates == nil {
		return
	}
	a.updateMu.Lock()
	if a.toolUpdates.Checking {
		a.updateMu.Unlock()
		return
	}
	a.toolUpdates.Checking = true
	a.toolUpdates.Error = ""
	a.updateMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		err := a.env.CheckToolUpdates(ctx)
		a.updateMu.Lock()
		defer a.updateMu.Unlock()
		a.toolUpdates.Checking = false
		a.toolUpdates.CheckedAt = time.Now().UTC().Format(time.RFC3339)
		if errors.Is(err, errGUIProbe) {
			a.toolUpdates.Error = errGUIProbe.Error()
		} else if errors.Is(err, errCLIProbe) {
			a.toolUpdates.Error = errCLIProbe.Error()
		} else if err != nil {
			a.toolUpdates.Error = "部分更新源暂时无法访问，已保留上次检查结果。"
		}
	}()
}

func (a *App) installTaskSnapshot() []InstallTask {
	a.installMu.Lock()
	defer a.installMu.Unlock()
	var out []InstallTask
	for _, agent := range []string{"claude", "codex"} {
		if op := a.installations[agent]; op != nil {
			out = append(out, op.state)
		}
	}
	return out
}

// Pipe reader cancellation does not wait for the operation queue or a download.
func (a *App) cancelDesktopInstall(agents ...string) {
	a.installMu.Lock()
	defer a.installMu.Unlock()
	for agent, op := range a.installations {
		if len(agents) == 0 || agents[0] == "" || agents[0] == agent {
			if op.state.Busy {
				op.state.Line = "正在取消，已安装的组件会保留……"
			}
			op.cancel()
		}
	}
}
func (a *App) beginInstall(agent string) (context.Context, *desktopInstallation, error) {
	a.installMu.Lock()
	defer a.installMu.Unlock()
	if a.installations == nil {
		a.installations = map[string]*desktopInstallation{}
	}
	if old := a.installations[agent]; old != nil && old.state.Busy {
		return nil, nil, errors.New("这个应用正在安装")
	}
	// A large active transfer can take more than a few minutes. Network stalls
	// are bounded separately by the downloader; the user can cancel at any time.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	op := &desktopInstallation{ctx: ctx, cancel: cancel, done: make(chan struct{}), state: InstallTask{Agent: agent, Line: "正在准备安装……", Busy: true}}
	a.installations[agent] = op
	return ctx, op, nil
}
func (a *App) taskProgress(op *desktopInstallation, line string) {
	a.installMu.Lock()
	op.state.Line = line
	a.installMu.Unlock()
}
func (a *App) finishInstall(op *desktopInstallation, component string, err error) error {
	_, configured := a.env.Configured(op.state.Agent, a.origin)
	a.installMu.Lock()
	defer a.installMu.Unlock()
	if op.ctx.Err() != nil {
		err = op.ctx.Err()
	}
	op.cancel()
	op.state.Component = component
	op.state.Busy = false
	switch {
	case errors.Is(err, context.Canceled):
		op.state.Cancelled = true
		op.state.Line = "已取消，已经装好的组件会保留。"
	case err != nil:
		op.state.Error = installErrorMessage(err)
		op.state.Line = "部分组件未完成，已经装好的组件会保留。"
	case component == "connection-changed":
		op.state.Line = "应用已安装。连接已变更，请确认当前账户和模型。"
	case component == "sync-pending":
		op.state.Line = "应用已安装，模型清单尚未同步。请联网后在「模型与价格」中确认。"
	case component == "update-gui" || component == "update":
		op.state.Line = "更新完成，配置已保留。请重新打开桌面版并新建会话，旧会话可能仍使用旧版本。"
	case component == "update-cli":
		op.state.Line = "更新完成，原来的接入配置已保留。"
	case component == "cli":
		op.state.Line = "命令行已安装。"
	case !configured:
		op.state.Line = "命令行与桌面版已安装完成，点「接上」即可开始使用。"
	case component == "gui":
		op.state.Line = "官方桌面版已安装并接好，点「打开 " + displayAgentName(op.state.Agent) + "」即可直接使用。"
	default:
		op.state.Line = "官方桌面版与命令行均已安装；点「打开 " + displayAgentName(op.state.Agent) + "」即可直接使用。"
	}
	close(op.done)
	return err
}
func (a *App) shouldAutoInstallGUI(agent string) bool {
	if a.env.InstallDesktop == nil || a.env.ToolSnapshot == nil {
		return false
	}
	a.installMu.Lock()
	if op := a.installations[agent]; op != nil && op.state.Busy {
		a.installMu.Unlock()
		return false
	}
	a.installMu.Unlock()
	snapshot := func() ToolStatus {
		for _, t := range a.env.ToolSnapshot() {
			if t.Agent == agent {
				return t
			}
		}
		return ToolStatus{}
	}
	st := snapshot()
	if st.GUIAvailable && !st.GUIInspected {
		ctx, cancel := context.WithTimeout(context.Background(), guiProbeTimeout)
		defer cancel()
		if a.env.inspectGUIContext != nil {
			a.env.inspectGUIContext(ctx, agent)
		} else if a.env.InspectToolsContext != nil {
			a.env.InspectToolsContext(ctx)
		}
		st = snapshot()
	}
	return st.GUIAvailable && st.GUIInspected && !st.GUIInstalled && !st.needsGUIRecheck()
}
func (a *App) startDesktopInstall(agent, component string) error {
	return a.startDesktopInstallForConnection(agent, component, nil)
}

func (a *App) startDesktopInstallForConnection(agent, component string, synced *claudeImport) error {
	ctx, op, err := a.beginInstall(agent)
	if err != nil {
		return err
	}
	// Capture the original connection before dispatch. An installer can outlive
	// a logout, a reconnect with the same key, or a new account's first import.
	syncMenu := !isToolUpdate(component) && component != "cli"
	var epoch uint64
	var secret string
	if syncMenu {
		a.mu.Lock()
		epoch = a.catalogEpoch[agent]
		a.mu.Unlock()
		secret = a.configuredDesktopSecret(agent)
	}
	go func() {
		err := a.callDesktopInstaller(ctx, agent, component, func(s string) { a.taskProgress(op, s) })
		a.desktopLocalRefresh()
		if err == nil && ctx.Err() == nil && syncMenu {
			current := a.configuredDesktopSecret(agent)
			a.mu.Lock()
			changed := epoch != a.catalogEpoch[agent] || current != secret
			var read desktopRead
			// An explicit import has already written this menu. Its normal
			// launch path revalidates it, including any changes during install.
			needsRead := !changed && secret != "" && synced == nil
			if needsRead {
				read = a.reserveDesktopReadLocked(agent, false)
			}
			a.mu.Unlock()
			if changed {
				component = "connection-changed"
			} else if needsRead {
				_, syncErr := a.loadDesktopCatalogContext(ctx, read, secret, true, gatewayReadAttempts)
				a.mu.Lock()
				cat := a.publishedCatalogLocked(agent)
				complete := cat != nil && cat.Enabled && len(cat.Models) > 0 && !cat.NeedsReplacement && (agent != "claude" || cat.GUIModelSynced)
				a.mu.Unlock()
				if syncErr != nil || !complete {
					component = "sync-pending"
				}
			}
		}
		a.finishInstall(op, component, err)
	}()
	return nil
}
func (a *App) callDesktopInstaller(ctx context.Context, agent, component string, progress func(string)) error {
	if a.env.InstallDesktop != nil {
		return a.env.InstallDesktop(ctx, agent, component, progress)
	}
	if component == "cli" {
		return a.env.InstallCLI(agent)
	}
	return errors.New("这个版本暂不支持桌面版自动安装")
}
func (a *App) installDesktopComponent(agent, component string) error {
	ctx, op, err := a.beginInstall(agent)
	if err != nil {
		return err
	}
	progress := func(s string) { a.taskProgress(op, s); v := working(agent, s); v.Cancellable = true; a.setView(v) }
	progress("正在安装 " + agentName(agent) + "……")
	err = a.callDesktopInstaller(ctx, agent, component, progress)
	if ctx.Err() != nil {
		err = ctx.Err()
	} else if component == "cli" && err == nil && !a.env.FindCLI(agent) {
		err = errors.New("命令行安装后仍无法启动")
	}
	return a.finishInstall(op, component, err)
}
func (a *App) waitForCLIInstall(agent string) error {
	a.installMu.Lock()
	op := a.installations[agent]
	// A completed or cancelled operation is history, not a dependency of
	// this attempt. Only join a download that is still in flight.
	busy := op != nil && op.state.Busy
	a.installMu.Unlock()
	if !busy {
		return nil
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if a.env.FindCLI(agent) {
			return nil
		}
		select {
		case <-op.done:
			if a.env.FindCLI(agent) {
				return nil
			}
			return errors.New("请先完成命令行版本安装")
		case <-ticker.C:
		}
	}
}
func installErrorMessage(err error) string {
	var failure *InstallFailure
	if errors.As(err, &failure) {
		if failure.NativeCode != "" {
			return failure.Message + "（" + failure.NativeCode + "）"
		}
		return failure.Message
	}
	switch {
	case errors.Is(err, errGUIProbe), errors.Is(err, errGUIRegistration):
		return err.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "安装已超时并停止，可以稍后重试。"
	case errors.Is(err, errInstallNetwork):
		return "当前下载源暂时无法访问，请检查网络后重试；不需要反复重开应用。"
	case errors.Is(err, errInstallDependency):
		return "系统依赖或用户安装权限不足，请检查系统提示；已装好的命令行版本仍可使用。"
	default:
		for _, s := range []string{"签名", "校验", "架构", "暂不支持", "请先保存", "管理员", "系统安装", "其他安装器", "目标版本", "已保留当前"} {
			if strings.Contains(err.Error(), s) {
				return err.Error()
			}
		}
		return "安装未完成，请检查是否有正在运行的旧版本，或尝试离线安装包。"
	}
}
func desktopInstallFailure(agent, component string, err error) View {
	if errors.Is(err, context.Canceled) {
		return View{Screen: "home", Agent: agent, NoticeTone: "info", Notice: "已取消安装，已经装好的组件会保留。"}
	}
	if err == nil {
		err = errors.New("installation did not become runnable")
	}
	return View{Screen: "cli-missing", Agent: agent, Line: installErrorMessage(err), Button: "重试安装", Action: "install-suite", Second: "返回首页", Second2: "home"}
}
func (a *App) desktopLocalRefresh() {
	// Probe outside a.mu: slow process startup must not block snapshots.
	type facts struct {
		agent                      string
		installed, configured, gui bool
	}
	var all []facts
	for _, agent := range []string{"claude", "codex"} {
		_, configured := a.env.Configured(agent, a.origin)
		all = append(all, facts{agent, a.env.FindCLI(agent), configured, a.hasDesktopApp(agent)})
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, f := range all {
		for i := range a.statuses {
			s := &a.statuses[i]
			if s.Agent != f.agent {
				continue
			}
			s.Installed, s.Configured = f.installed, f.configured
			if !s.Installed && !(s.Configured && f.gui) {
				s.State, s.Badge = "nocli", badgeNoCLI
			} else if s.Configured && (s.State == "nocli" || s.State == "none") {
				s.State, s.Badge = "checking", "已配置"
			} else if s.State == "nocli" {
				s.State, s.Badge = "none", badgeUnconnected
			}
		}
	}
}

// displayAgentName is the short product name shown on the desktop launch button.
func displayAgentName(agent string) string {
	if agent == "codex" {
		return "Codex"
	}
	return "Claude"
}
