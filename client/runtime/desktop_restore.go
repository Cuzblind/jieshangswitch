package clientruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"jieshangai/client/core"
)

// This private challenge never crosses the IPC boundary.
type restoreTarget struct{ claude, codex, auth string }

func (a *App) restoreTarget() restoreTarget {
	return restoreTarget{a.configuredDesktopSecret("claude"), a.configuredDesktopSecret("codex"), a.clientAuth()}
}

func (a *App) confirmRestore(r DesktopRequest) error {
	if r.Agent != "" && (!validAgent(r.Agent) || r.Action == "sign-out") {
		return errors.New("请选择要还原的助手")
	}
	target := a.restoreTarget()
	v := View{restoreTarget: &target, Screen: "confirm", Agent: r.Agent, Action: r.Action + "-confirm", Button: "全部恢复", Second: "先不", Second2: "home",
		Line: "这会恢复 Claude 和 Codex 命令行及桌面版的接入设置，并停用接上AI添加的 MCP 服务和 Skills，不会删除助手或你的文件。",
		Note: "保留本机登录。要停用远程设备，请前往我的账户。"}
	if r.Agent != "" {
		if a.configuredDesktopSecret(r.Agent) == "" {
			return errors.New("没有找到这个助手的接入设置，请重新检查")
		}
		v.Button = "仅还原 " + agentName(r.Agent)
		v.Line = "将还原 Claude 的 settings.json、桌面连接和首次启动设置。"
		if r.Agent == "codex" {
			v.Line = "将还原 Codex 的 config.toml、模型清单和密钥设置，包括接入时修改过的终端启动文件。"
		}
		v.Note = "保留另一个助手、共享路径和本机登录。请先保存任务并关闭要还原的助手。"
	} else if r.Action == "sign-out" {
		v.Button = "退出本机并还原"
		v.Note = "同时清除本机登录授权和余额缓存。再次接入需要重新授权，其他设备不受影响。"
	}
	if r.Agent == "" && a.env.Edited() {
		v.Extra = "检测到接入后修改过的设置，恢复可能覆盖这些修改。"
	} else if r.Agent != "" {
		p := paths()
		edits, err := p.EditedForAgent(r.Agent)
		if err != nil {
			return errors.New("无法读取备份记录，请先检查本机配置")
		}
		var names []string
		for _, file := range edits {
			if r.Agent == "claude" && file == p.ClaudeSettings() || r.Agent == "codex" && (file == p.CodexConfig() || file == p.Zshrc() || file == p.Bashrc()) {
				names = append(names, filepath.Base(file))
			}
		}
		if r.Agent == "claude" && desktopGUIEdited() {
			names = append(names, "Claude 桌面设置")
		}
		if len(names) > 0 {
			v.Extra = "接入后有改动的文件包括 " + strings.Join(names, "、") + "。还原前会在 .jieshangai 目录保留副本。"
		}
	}
	a.setView(v)
	return nil
}

// Snapshot only the files in the selected scope. A later failure (e.g. a
// locked desktop file) must not consume the original backup or manifest.
func scopedSnapshots(agent string) ([]runtimeFileSnapshot, error) {
	p := paths()
	files := []string{filepath.Join(p.Dir(), "backup-manifest.tsv"), modelPrefsPath()}
	tracked := []string{p.CodexConfig(), p.Zshrc(), p.Bashrc()}
	if agent == "claude" {
		if _, _, err := onboardingRestoreState(); err != nil {
			return nil, err
		}
		tracked = []string{p.ClaudeSettings()}
		gui, err := readGUIBackups()
		if err != nil {
			return nil, err
		}
		for path := range gui {
			files = append(files, path)
		}
		files = append(files, guiBackupPath(), claudeJSONPath(), claudeOnboardingBackupPath())
	} else {
		files = append(files, p.CodexEnv(), p.CodexCatalog())
	}
	for _, path := range tracked {
		files = append(files, path, path+core.BackupSuffix)
	}
	var snapshots []runtimeFileSnapshot
	for _, path := range files {
		snap, err := snapshotRuntimeFile(path)
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snap)
	}
	return snapshots, nil
}

func (a *App) restoreAssistant(agent string, target restoreTarget) (err error) {
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	secret := a.configuredDesktopSecret(agent)
	if !validAgent(agent) || secret == "" || target != a.restoreTarget() {
		return errors.New("接入设置已变更，请重新确认")
	}
	snapshots, err := scopedSnapshots(agent)
	if err != nil {
		return errors.New("无法备份当前设置，请检查文件权限后重试")
	}
	a.invalidateConnectionData()
	defer func() {
		if err == nil {
			return
		}
		for _, snap := range snapshots {
			now, e := snapshotRuntimeFile(snap.path)
			if e == nil && now.exists == snap.exists && now.mode == snap.mode && bytes.Equal(now.data, snap.data) {
				continue
			}
			err = snap.rollbackOnError(err)
		}
	}()
	if _, err = paths().RestoreAgent(agent, core.RestoreOpts{Confirm: true, Origin: a.origin}); err != nil {
		return err
	}
	if agent == "claude" {
		gui, e := readGUIBackups()
		if e != nil {
			return e
		}
		for _, s := range snapshots {
			if b, ok := gui[s.path]; ok && s.exists && !sameGUIObject(s.data, b.Applied) {
				copyPath := filepath.Join(paths().Dir(), filepath.Base(s.path)+".recovery."+randHex(8))
				if err = writePrivateFile(copyPath, s.data); err != nil {
					return err
				}
			}
		}
		if err = restoreDesktopGUI(); err != nil {
			return err
		}
		if err = restoreClaudeOnboarding(); err != nil {
			return err
		}
	}
	if a.configuredDesktopSecret(agent) != "" {
		return errors.New("接入设置仍然存在")
	}
	if raw, e := os.ReadFile(modelPrefsPath()); e == nil {
		var prefs modelPrefs
		if json.Unmarshal(raw, &prefs) != nil {
			return errors.New("模型偏好无法读取")
		}
		if agent == "claude" {
			prefs = modelPrefs{CodexModel: prefs.CodexModel}
		} else {
			prefs.CodexModel = ""
		}
		if err = saveModelPrefs(prefs); err != nil {
			return err
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if agent == "codex" {
		return removeCodexUserKey(secret)
	}
	return nil
}
