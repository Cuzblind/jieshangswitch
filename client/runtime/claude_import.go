package clientruntime

import (
	"context"
	"errors"
)

// Private continuation for an explicit Windows Claude import. A ticket never
// crosses back to the renderer. Neither a refresh nor an ordinary installation
// creates one.
type claudeImport struct {
	ticket    string
	scope     string
	installed <-chan struct{}
}

func (a *App) windowsClaudeImport(agent string) bool {
	return agent == "claude" && a.env.GOOS == "windows" && a.env.LaunchGUI != nil
}

// Claiming replaces this device's old key at the gateway. Check predictable
// local failures first. The writer still rechecks the files and live process.
func (a *App) pauseClaudeImport(ticket string) bool {
	a.setView(working("claude", "正在检查 Claude 的运行状态和现有配置……"))
	if a.env.inspectGUIContext != nil && !a.hasDesktopApp("claude") {
		ctx, cancel := context.WithTimeout(context.Background(), guiProbeTimeout)
		defer cancel()
		a.env.inspectGUIContext(ctx, "claude")
	}
	existing := a.configuredDesktopSecret("claude")
	installed := a.hasDesktopApp("claude")
	var issue error
	var running bool
	if installed {
		running, issue = a.env.guiProcessState("claude")
	}
	button := "重新检查并导入"
	switch {
	case issue != nil:
		// A failed Windows probe cannot establish that Claude is running.
	case running:
		issue = errGUIInUse
		button = "已退出，继续导入"
	case existing != "" && a.env.Running("claude"):
		issue = errors.New("Claude Code 可能还有任务在运行。请先保存任务，退出 Claude 后再继续。")
		button = "已退出，继续导入"
	case !installed && a.env.ToolSnapshot != nil:
		for _, tool := range a.env.ToolSnapshot() {
			if tool.Agent == "claude" && tool.GUIAvailable && (!tool.GUIInspected || tool.GUIProbeFailed) {
				issue = errors.New("Windows 暂时无法确认 Claude 桌面版的安装状态，请稍后重试。")
			}
		}
	}
	if issue == nil && paths().CheckClaudeSettings() != nil {
		issue = errors.New("无法读取 Claude 的 settings.json 或备份记录。请检查文件格式和权限后重试。")
	}
	if issue == nil && installed {
		issue = checkClaudeImportFiles(a.origin)
	}
	if issue == nil {
		return false
	}
	a.setView(View{
		Screen: "confirm", Agent: "claude", Action: "connect", Line: issue.Error(),
		Extra: "尚未更换连接。处理后可以继续导入，原有设置会保留。", Button: button, Second: "先不", Second2: "home",
		claudeImport: &claudeImport{ticket: ticket, scope: desktopCredentialScope(a.origin, existing)},
	})
	return true
}

func checkClaudeImportFiles(origin string) error {
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	files, err := activeGUIFiles()
	if err != nil {
		return err
	}
	backups, err := readGUIBackups()
	if err != nil {
		return errors.New("无法读取 Claude 的配置备份，请检查文件权限或联系客服。")
	}
	previous, err := readGUISnapshots(files)
	if err != nil {
		return errGUIUnsafe
	}
	// Dry run the same parser, including the library and any existing entries.
	// A foreign profile still requires a separate, scoped consent after import.
	if _, _, err = desiredGUIFiles(files, previous, origin, "", nil, backups[files[2]]); err != nil {
		return errors.New("Claude 现有配置无法读取，请检查配置文件或联系客服。")
	}
	return nil
}

func (a *App) openImportedClaude(flow *claudeImport) {
	a.setView(working("claude", "正在打开 Claude 桌面版……"))
	err := a.launchDesktop(DesktopRequest{Action: "launch-gui", Agent: "claude"}, flow)
	if err != nil {
		message := "Claude 桌面版没能打开。请检查应用和连接状态，再重试。"
		if issue := guiSyncError(err); issue != nil {
			message = issue.Error()
		} else if errors.Is(err, errGUIProbe) {
			message = errGUIProbe.Error()
		}
		a.setView(View{Screen: "notice", Agent: "claude", ClaudeLaunch: "failed", Line: message, Extra: "无需反复导入。重试会核对当前配置，再打开 Claude。", Button: "重试打开 Claude", Action: "launch-gui"})
	}
	v := a.getView()
	if err != nil || v.Screen != "confirm" && v.ClaudeLaunch != "checking" {
		a.progress(flow.ticket, -1, "failed", "CLIENT_NOT_RELOADED")
	}
}

// Resume on the serial worker, never on the background install goroutine.
// Dismissing the view, changing accounts or starting another operation retires
// the continuation. Updates and stand-alone installs never trigger a launch.
func (a *App) resumeClaudeInstall(flow *claudeImport) {
	a.mu.Lock()
	if flow == nil || flow.installed == nil || a.view.claudeImport != flow {
		a.mu.Unlock()
		return
	}
	// Consume this signal once. A subsequent price or profile confirmation
	// must not put the already closed channel back in the worker's select.
	a.view.claudeImport = nil
	a.mu.Unlock()
	a.installMu.Lock()
	op := a.installations["claude"]
	ok := op != nil && op.done == flow.installed && !op.state.Busy && !op.state.Cancelled && op.state.Error == "" && op.state.Component == "gui"
	a.installMu.Unlock()
	if ok && a.hasDesktopApp("claude") && desktopCredentialScope(a.origin, a.configuredDesktopSecret("claude")) == flow.scope {
		a.openImportedClaude(&claudeImport{ticket: flow.ticket, scope: flow.scope})
		return
	}
	a.setView(View{Screen: "home", Agent: "claude", NoticeTone: "warning", Notice: "Claude 桌面版还没有打开，请查看安装和同步状态。"})
	a.progress(flow.ticket, -1, "failed", "CLIENT_NOT_RELOADED")
}
