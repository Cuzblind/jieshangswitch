package clientruntime

import (
	"context"
	"errors"
	"strings"
	"time"
)

type workspaceStatus struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
}

func (s *workspaceStatus) canEnablePlatform() bool {
	return s != nil && (s.State == "disabled" || s.State == "services")
}

type workspaceProbe struct {
	Feature          int
	DisabledServices []string
	VMCompute        bool
	HNS              bool
	Hypervisor       *bool
	Boot             string
	Pending          bool
	EventIDs         []int
}

func classifyWorkspace(p workspaceProbe, pendingBoot string) workspaceStatus {
	switch {
	case p.Pending || pendingBoot != "" && (p.Boot == "" || pendingBoot == p.Boot):
		return workspaceStatus{"restart", "请保存工作并选择 Windows 的「重启」。重启后接上AI会重新检查。"}
	case p.Feature == 2 || p.Feature == 3:
		return workspaceStatus{"disabled", "Claude 工作区需要启用 Windows 虚拟机平台。启用时需要管理员确认。"}
	case p.Feature != 1:
		return workspaceStatus{"unknown", "无法读取虚拟机平台状态。请使用管理员账户检查或联系设备管理员。"}
	case len(p.DisabledServices) > 0:
		return workspaceStatus{"policy", "Windows 服务 " + strings.Join(p.DisabledServices, "、") + " 已被禁用。请让设备管理员恢复服务启动权限，然后重新检查。"}
	case !p.VMCompute || !p.HNS:
		if pendingBoot != "" && p.Boot != "" && pendingBoot != p.Boot {
			return workspaceStatus{"system-repair", "重启后 Windows 计算或网络服务仍缺失。请点「检查工作区」查看诊断，并交给设备管理员修复 Windows 组件。"}
		}
		return workspaceStatus{"services", "虚拟机平台已启用，但 Windows 计算或网络服务缺失。请检查系统组件。"}
	case p.Hypervisor == nil:
		return workspaceStatus{"unknown", "无法确认 Windows 虚拟机监控程序状态，请查看工作区诊断。"}
	case !*p.Hypervisor:
		return workspaceStatus{"virtualization", "Windows 虚拟机监控程序未运行。请检查固件虚拟化设置；虚拟机还需由宿主机开启嵌套虚拟化。"}
	default:
		return workspaceStatus{"ready", "工作区基础组件检查通过。请在 Claude 中打开工作区验证启动。"}
	}
}

func (m *toolManager) checkWorkspace(ctx context.Context, repair, diagnostics bool) error {
	if m.goos != "windows" {
		return errors.New("此检查仅适用于 Windows 上的 Claude 桌面版")
	}
	m.workspaceMu.Lock()
	defer m.workspaceMu.Unlock()
	timeout := 20 * time.Second
	if repair {
		timeout = 4 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	status, err := m.windowsWorkspace(ctx, repair, diagnostics)
	m.mu.Lock()
	st := m.states["claude"]
	if err != nil {
		status.Detail = err.Error()
	}
	st.Workspace = &status
	m.states["claude"] = st
	m.mu.Unlock()
	return err
}

// Called only during a user-requested Claude installation. Startup probes and
// update checks must not repeatedly raise UAC or change Windows features.
func (m *toolManager) repairWorkspaceAfterInstall(ctx context.Context, agent string, progress func(string)) {
	if m.goos != "windows" || agent != "claude" {
		return
	}
	status := m.state(agent).Workspace
	if !status.canEnablePlatform() {
		return
	}
	progress("正在配置 Claude 工作区，Windows 可能会请求管理员授权")
	if err := m.checkWorkspace(ctx, true, false); err != nil {
		m.diagnostic(agent, "gui", "workspace", "windows", "工作区自动配置未完成", err)
	}
}
