package clientruntime

import (
	"context"
	"errors"
)

var errCodexUserKey = errors.New("Windows 桌面版的密钥缺失或与当前账户不一致。请核对账户后重新接上 Codex，无需重装。")

func (a *App) hasDesktopApp(agent string) bool {
	if a.env.ToolSnapshot != nil {
		for _, tool := range a.env.ToolSnapshot() {
			if tool.Agent == agent {
				return tool.GUIInstalled
			}
		}
	}
	return false
}

func markWithdrawn(st *AgentStatus) {
	st.State, st.Badge, st.Action, st.Button = "withdrawn", "需要核对权限", "check", "重新检查"
	st.Note = "上次检查时连接或模型权限不可用，请联网重新检查。"
}

// Publish only this card. Wallet selection remains atomic across the two
// responses, and a late check cannot change a newer connection or tier.
func (a *App) publishAssistant(ctx context.Context, st AgentStatus, secret string, request, epoch uint64) {
	a.applyDesktopCheck(&st, secret)
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	if a.configuredDesktopSecret(st.Agent) != secret {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil || a.statusRequest != request || a.catalogEpoch[st.Agent] != epoch {
		return
	}
	for i, prev := range a.statuses {
		if prev.Agent != st.Agent {
			continue
		}
		if st.Configured && st.Tier == "" {
			st.Tier, st.Tiers, st.TierLocked, st.TierLockReason = prev.Tier, prev.Tiers, prev.TierLocked, prev.TierLockReason
		}
		if cat := a.publishedCatalogLocked(st.Agent); cat != nil && cat.Tier != "" && st.Tier != "" && cat.Tier != st.Tier {
			delete(a.catalogs, st.Agent)
		}
		a.statuses[i] = st
	}
}

// Opening an application is a local operation. A confirmed denial overrides
// a stale UI snapshot, even during cold start. The gateway authorizes messages.
func (a *App) checkLocalLaunch(agent, secret string, gui bool) error {
	if a.env.ToolSnapshot != nil {
		for _, t := range a.env.ToolSnapshot() {
			if t.Agent != agent {
				continue
			}
			component := t.CLIInstall
			if gui {
				component = t.GUIInstall
			}
			if component != nil && component.Status == "running" {
				return errors.New("此组件正在安装，请稍候再打开")
			}
		}
	}
	if secret == "" {
		return errors.New("请先接上这个助手")
	}
	a.mu.Lock()
	known := a.catalogSecrets[agent]
	withdrawn := a.catalogWithdrawnLocked(agent)
	tier := a.desktopTierLocked(agent)
	state := ""
	for _, st := range a.statuses {
		if st.Agent == agent {
			state = st.State
		}
	}
	a.mu.Unlock()
	if state != "" && known != "" && known != secret {
		return errors.New("助手配置已经更改，请重新检查连接")
	}
	switch state {
	case "expired", "disabled", "stopped", "withdrawn":
		return errors.New("此连接暂不可用，请先核对账户与权限")
	}
	if a.env.OfficialLogin(agent) {
		return errors.New("助手中还登录着其他账号，请先确认登录方式")
	}
	entry := readCatalogCache(a.origin, agent, secret)
	if withdrawn || entry.Withdrawn {
		return errors.New("上次检查时此连接不可用，请联网重新检查后再打开")
	}
	if agent == "codex" {
		prefs := loadModelPrefs()
		if a.env.codexLaunchModel != nil {
			model, err := a.env.codexLaunchModel(a.origin)
			if err != nil {
				return errors.New("Codex 当前配置已更改或无法读取，请核对服务设置。原文件已保留。")
			}
			if model == "glm-5.3-flashx" {
				prefs.CodexModel = model
			}
		}
		if prefs.CodexModel == "glm-5.3-flashx" {
			if entry.Catalog == nil || tier != "" && tier != entry.Tier {
				return errors.New("暂时无法核对 GLM 的线路兼容性，请刷新后重试")
			}
			if codexNeedsReplacement(entry.Catalog, prefs) {
				return errors.New("当前线路的 GLM 暂不支持 Codex，请在 Codex 的「模型与价格」中选择替代模型")
			}
		}
	}
	return nil
}

func (a *App) setLaunchNotice(v View) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.view.claudeImport != nil {
		return
	}
	if a.view.Screen == "confirm" && a.view.Agent != v.Agent || a.pickerWatch != nil && v.Agent != "claude" {
		return
	}
	a.cancelManualPickerLocked()
	a.view = v
}
