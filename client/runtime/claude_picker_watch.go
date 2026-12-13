package clientruntime

import (
	"fmt"
	"time"
)

// A launch observation is advisory. It must not hold up the action queue,
// send a prompt, or take focus back from a user's next action.
type claudePickerWatch struct {
	cursor            claudePickerCursor
	stop              chan struct{}
	epoch             uint64
	tier, model, seal string
	expected          int
}

func guiSealFingerprint(origin, secret string, profile map[string]any) string {
	key, _ := profile[guiKey].(string)
	if !isSealedGUIKey(key) || profile[guiOrigin] != origin {
		return ""
	}
	return desktopCredentialScope(desktopCredentialScope(origin, secret), key)
}

func prepareClaudePicker(origin, secret string, cat *DesktopCatalogPayload) *claudePickerWatch {
	w := &claudePickerWatch{stop: make(chan struct{})}
	if cat != nil {
		w.tier, w.model = cat.Tier, cat.DesktopModel
		w.expected = len(claudeDesktopCatalog(cat, cat.DesktopModel).Models)
	}
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	_, third, err := resolveGUIConfigDirs()
	if err != nil {
		return w
	}
	if profile, receipt, err := managedGUIProfile(); err == nil && matchesGUIKey(profile, origin, secret, receipt) {
		w.seal = guiSealFingerprint(origin, secret, profile)
	}
	w.cursor = captureClaudePickerLog(third)
	return w
}

func (a *App) cancelPickerLocked() {
	if a.pickerWatch != nil {
		close(a.pickerWatch.stop)
		a.pickerWatch = nil
	}
}

func (a *App) beginClaudePickerWatch(w *claudePickerWatch) {
	a.mu.Lock()
	a.cancelPickerLocked()
	w.epoch = a.catalogEpoch["claude"]
	a.pickerWatch = w
	a.view = View{Screen: "home", Agent: "claude", NoticeTone: "info", Notice: "已请求打开 Claude 桌面版，正在核对模型列表…"}
	a.mu.Unlock()
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		var last claudePickerResult
		stable := 0
		for tick := 1; ; tick++ {
			select {
			case <-w.stop:
				return
			case <-ticker.C:
			}
			got := readClaudePickerLog(w.cursor)
			if got != last {
				stable, last = 0, got
			} else {
				stable++
			}
			// Allow a subsequent auth failure or retry to supersede a
			// provisional picker event. No log is a normal warm activation.
			if tick >= 30 || w.cursor.path == "" || got.Kind != "" && stable >= 2 {
				a.finishClaudePickerWatch(w, got)
				return
			}
		}
	}()
}

func (a *App) finishClaudePickerWatch(w *claudePickerWatch, got claudePickerResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pickerWatch != w {
		return
	}
	a.cancelPickerLocked()
	if a.view.Screen != "home" || a.view.Agent != "claude" {
		return
	}
	cat := a.publishedCatalogLocked("claude")
	if w.epoch != a.catalogEpoch["claude"] ||
		w.model != "" && (cat == nil || cat.Tier != w.tier || cat.DesktopModel != w.model || cat.GUIModelPending) {
		a.view = View{Screen: "home"}
		return
	}
	if got.Kind == "credentials" || got.Kind == "rejected" {
		a.failedSeal = w.seal
	} else if got.Kind == "loaded" {
		a.failedSeal = ""
	}
	a.view.NoticeTone, a.view.Notice = claudePickerNotice(got, w.expected)
}

func claudePickerNotice(got claudePickerResult, expected int) (string, string) {
	switch got.Kind {
	case "loaded":
		if expected > 0 && expected != got.Count {
			return "warning", fmt.Sprintf("Claude 加载了 %d 款模型，与写入的 %d 款不一致。请保存任务并从托盘退出 Claude，再从接上AI 打开。", got.Count, expected)
		}
		return "success", fmt.Sprintf("Claude 桌面版已加载 %d 款模型。", got.Count)
	case "credentials":
		return "warning", "Claude 桌面版未能读取连接凭据。请保存任务并从托盘退出 Claude，再从接上AI 打开。"
	case "rejected":
		return "warning", "Claude 桌面版的连接凭据被拒绝。请检查账户连接，从托盘退出 Claude 后再打开。"
	case "config":
		return "warning", "Claude 桌面版未能读取配置，请检查本机策略和配置文件权限。"
	case "empty":
		return "warning", "Claude 桌面版没有加载到模型。请保存任务并从托盘退出 Claude，再从接上AI 打开。"
	case "other-source":
		return "warning", "Claude 正在使用其他来源的模型，请检查桌面版当前配置或设备管理策略。"
	default:
		return "info", "未收到 Claude 新的模型加载记录。若模型按钮仍是灰色，请保存任务并从托盘退出 Claude，再从接上AI 打开。"
	}
}
