package clientruntime

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

//go:embed repair/registration.ps1
var registrationScript string

type registrationChallenge struct {
	target string
	until  time.Time
}

type registrationResult struct {
	state, version, codes, target string
}

// Only package identity, numeric versions and HRESULTs may cross the shell
// boundary. The target is private and must never come from the renderer.
var registrationRecord = regexp.MustCompile(`^JAI ([a-z]+) (-|\d{1,5}(?:\.\d{1,5}){3}) (-|(?i:0x[0-9a-f]{8})(?:,(?i:0x[0-9a-f]{8})){0,5}) (-|[a-zA-Z0-9._!-]{1,250})$`)
var registrationTarget = regexp.MustCompile(`^([A-Za-z0-9.]+)_(\d{1,5}(?:\.\d{1,5}){3})_(?i:x64|x86|arm|arm64|neutral)__([A-Za-z0-9]{13})!([a-zA-Z0-9._-]+)!([A-Z])([PR])$`)

func parseRegistration(agent, expected, raw string) registrationResult {
	unknown := registrationResult{state: "unknown"}
	fields := registrationRecord.FindStringSubmatch(strings.TrimSpace(raw))
	if fields == nil {
		return unknown
	}
	r := registrationResult{state: fields[1], version: fields[2], codes: fields[3], target: fields[4]}
	switch r.state {
	case "ok", "issue", "repaired":
		target := registrationTarget.FindStringSubmatch(r.target)
		if target == nil || !msixIdentityAllowed(target[1], agent) || target[2] != r.version || r.codes != "-" {
			return unknown
		}
		if r.state == "repaired" && expected == "" {
			return unknown
		}
		if expected != "" && expected != r.target {
			return registrationResult{state: "changed"}
		}
	case "busy", "missing", "multiple", "failed", "unverified", "pending", "system", "changed":
	default:
		return unknown
	}
	return r
}

func (m *toolManager) checkRegistration(ctx context.Context, agent, expected string) registrationResult {
	if runtime.GOOS != "windows" || TestOrigin != "" {
		return registrationResult{state: "unknown"}
	}
	return m.checkRegistrationWith(ctx, agent, expected, runRegistration)
}

func runRegistration(ctx context.Context, agent, expected string) (string, error) {
	mode := "check"
	if expected != "" {
		mode = "repair"
	}
	shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if !filepath.IsAbs(shell) {
		return "", errors.New("未找到系统 PowerShell")
	}
	return runToolCommand(ctx, shell, []string{"-NoProfile", "-NonInteractive", "-Command", registrationScript},
		cmdEnv("JAI_REG_APP="+agent, "JAI_REG_MODE="+mode, "JAI_REG_EXPECTED="+expected), false)
}

func (m *toolManager) checkRegistrationWith(ctx context.Context, agent, expected string,
	run func(context.Context, string, string) (string, error)) registrationResult {
	if m.goos != "windows" || !validAgent(agent) || ctx.Err() != nil {
		return registrationResult{state: "unknown"}
	}
	if !m.guiMu.TryLock() {
		return registrationResult{state: "busy"}
	}
	defer m.guiMu.Unlock()
	if op := m.state(agent).GUIInstall; op != nil && op.Status == "running" {
		return registrationResult{state: "busy"}
	}
	out, err := run(ctx, agent, expected)
	if err != nil || ctx.Err() != nil {
		return registrationResult{state: "unknown"}
	}
	r := parseRegistration(agent, expected, out)
	if r.state == "failed" {
		m.diagnostic(agent, "gui", "registration", "appx", r.codes, errors.New("Windows 注册未完成"))
	}
	if r.state == "ok" || r.state == "repaired" {
		// The installer's version and the launcher's version must agree.
		info, probeErr := m.probeDesktop(ctx, agent, true)
		if probeErr != nil || !r.matches(agent, info) {
			return registrationResult{state: "pending"}
		}
		m.recordGUI(agent, info)
	}
	return r
}

func (r registrationResult) matches(agent string, info guiInfo) bool {
	target := registrationTarget.FindStringSubmatch(r.target)
	if target == nil {
		return false
	}
	base := target[5] + `:\`
	if target[6] == "P" {
		base += `Program Files\`
	}
	full, _, _ := strings.Cut(r.target, "!")
	root := base + `WindowsApps\` + full + `\`
	return len(info.Path) > len(root) && strings.EqualFold(info.Path[:len(root)], root) &&
		!info.External && strings.EqualFold(info.PackageStatus, "Ok") &&
		info.PackageName == target[1] && msixIdentityAllowed(target[1], agent) && msixPublisherAllowed(info.Publisher, agent) &&
		info.Version == r.version && target[2] == r.version && info.Family == target[1]+"_"+target[3] && info.AppID == target[4]
}

// Check first. A second, explicit click authorizes one repair for the exact
// package just checked. A dismissal, another view or a Store swap cancels it.
func (a *App) desktopRegistration(r DesktopRequest) error {
	if a.env.GOOS != "windows" || a.env.registration == nil || !validAgent(r.Agent) {
		return errors.New("此操作仅适用于 Windows 桌面版")
	}
	for _, task := range a.installTaskSnapshot() {
		if task.Agent == r.Agent && task.Busy {
			a.setView(registrationView(r.Agent, registrationResult{state: "busy"}))
			return nil
		}
	}
	name := displayAgentName(r.Agent)
	expected := ""
	line := "正在检查 " + name + " 的 Windows 启动项……"
	if r.Confirm {
		a.mu.Lock()
		v := a.view
		if v.Screen != "confirm" || v.Agent != r.Agent || v.Action != r.Action || v.registration == nil ||
			v.registration.target == "" || !time.Now().Before(v.registration.until) {
			a.mu.Unlock()
			return errors.New("请先重新检查当前桌面版的启动项")
		}
		expected = v.registration.target
		a.view.registration = nil
		a.mu.Unlock()
		line = "正在修复并核对 " + name + " 的 Windows 启动项……"
	}
	a.setView(working(r.Agent, line))
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	result := a.env.registration(ctx, r.Agent, expected)
	if ctx.Err() != nil {
		result = registrationResult{state: "pending"}
	}
	a.setView(registrationView(r.Agent, result))
	return nil
}

func registrationView(agent string, result registrationResult) View {
	name := displayAgentName(agent)
	v := View{Screen: "notice", Agent: agent, Action: "check-registration", Button: "重新检查", Extra: "原有连接和设置已保留。请勿卸载或重置应用。"}
	switch result.state {
	case "ok", "repaired":
		v.Screen, v.Action, v.Button = "done", "home", "返回首页"
		v.Line = name + " " + result.version + " 的 Windows 启动项正常，未改动应用。"
		if result.state == "repaired" {
			v.Line = "已修复 " + name + " " + result.version + " 的 Windows 启动项。"
		}
		v.Extra = "这次没有升级应用。请回到首页尝试打开。如果仍打不开，在 Windows「已安装的应用」中选择「修复」，请勿重置。"
	case "issue":
		v.Screen, v.Button, v.Second, v.Second2 = "confirm", "修复启动项", "先不", "home"
		v.Line = name + " " + result.version + " 的 Windows 启动项异常。要修复吗？"
		v.Extra = "请先保存任务并退出 " + name + "。只会为当前 Windows 用户重新注册已安装的版本，不下载、不重置，不更改接入配置。"
		v.registration = &registrationChallenge{target: result.target, until: time.Now().Add(5 * time.Minute)}
	case "busy":
		v.Line = "请保存任务并完全退出 " + name + "，等待安装或更新结束后再检查。"
	case "changed":
		v.Line = "检查期间应用状态已变更，已停止修复。请重新检查。"
	case "pending":
		v.Line = "还不能确认 " + name + " 的启动项已恢复。请稍后重新检查。"
	case "missing":
		v.Line = "当前 Windows 账户下没有查到 " + name + " 的应用包。请先从开始菜单尝试打开。"
	case "failed", "multiple", "system", "unverified":
		v.Action, v.Button = "open-app-repair", "打开 Windows 应用设置"
		switch result.state {
		case "failed":
			v.Line = "Windows 未能修复 " + name + " 的启动项。"
			if result.codes != "-" && result.codes != "" {
				// A per-user re-registration never falls back to admin or a
				// reinstall. Classify the inner code even when CF6 is absent.
				f := &InstallFailure{NativeCode: "0X80073CF6"}
				f.registrationFailure(result.codes)
				if f.Code != "registration" {
					v.Line = f.Message
				}
				v.Note = "错误码 " + strings.Join(strings.Split(result.codes, ","), "、")
			}
		case "multiple":
			v.Line = "检测到多个 " + name + " 版本，未做改动。请在 Windows 设置中选择要修复的版本。"
		case "system":
			v.Line = "Windows 报告的应用状态不支持直接修复。请在应用设置中查看“高级选项”。"
		case "unverified":
			v.Line = "无法确认 " + name + " 的安装来源，未做改动。请从原安装渠道检查。"
		}
	default:
		v.Line = "暂时无法确认 " + name + " 的启动项，请稍后检查。"
	}
	return v
}
