package clientruntime

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
)

// Keep the claimed key in the existing private session. A renderer can only
// request the current dialog's one retry, never supply a key or file path.
type pendingWrite struct {
	session                    session
	auth, diskAuth, configured string
	epoch                      uint64
	files                      [2]writeTarget
}

type writeTarget struct {
	path   string
	exists bool
	digest [sha256.Size]byte
}

// Called with connectionMu held. A permission fix may change the file mode,
// but a different path or different contents require a new decision.
func (a *App) pendingWriteLocked(agent string) (pendingWrite, bool) {
	a.mu.Lock()
	p := pendingWrite{session: a.current, auth: a.clientAuthLocked(), epoch: a.connectionEpoch}
	a.mu.Unlock()
	if p.session.agent != agent || p.session.secret == "" {
		return p, false
	}
	p.configured = a.configuredDesktopSecret(agent)
	p.diskAuth = loadClientAuth(a.origin)
	if p.auth != p.diskAuth {
		return p, false
	}
	files := []string{paths().ClaudeSettings()}
	if agent == "codex" {
		files = []string{paths().CodexConfig(), paths().CodexEnv()}
	}
	for i, file := range files {
		if info, err := os.Stat(file); err == nil && info.Size() > 8<<20 {
			return p, false
		}
		snap, err := snapshotRuntimeFile(file)
		if err != nil {
			return p, false
		}
		p.files[i] = writeTarget{snap.path, snap.exists, sha256.Sum256(snap.data)}
	}
	return p, true
}

func (a *App) offerWriteRetry(v *View) {
	a.connectionMu.Lock()
	target, ok := a.pendingWriteLocked(v.Agent)
	a.connectionMu.Unlock()
	if !ok {
		v.Line, v.Button, v.Action = "无法核对本机设置。请检查文件权限，再从网页重新接上。", "回网页重新接上", "switch-account"
		return
	}
	v.retryWrite = &target
	v.ResumeID = rand.Text()
	v.Action, v.Button = "resume-write", "继续保存设置"
	v.Line = "已经取得连接，但设置没能保存。请检查当前用户的文件权限，再继续保存，无需重新安装。"
}

func (a *App) resumeWrite(r DesktopRequest) error {
	v := a.getView()
	stale := errors.New("这次接入或本机设置已变化，请重新核对后再接上。")
	if !r.Confirm || v.Screen != "error" || v.Action != "resume-write" || r.Agent != v.Agent || v.retryWrite == nil || r.Approval == "" || v.ResumeID != r.Approval {
		return stale
	}
	p := *v.retryWrite
	// Reject stale dialogs before doing anything with a previous credential.
	// Recheck after the network round trip to close the write race too.
	stillCurrent := func() bool {
		current, ok := a.pendingWriteLocked(r.Agent)
		return ok && current == p && a.getView().retryWrite == v.retryWrite
	}
	a.connectionMu.Lock()
	valid := stillCurrent()
	a.connectionMu.Unlock()
	if !valid {
		return stale
	}
	autoOpen := a.windowsClaudeImport(r.Agent) && p.session.ticket != ""
	if autoOpen {
		if running, err := a.env.guiProcessState("claude"); err != nil || running || a.env.Running("claude") {
			return errors.New("请先保存任务，完全退出 Claude 后再继续。")
		}
	}
	// A second attempt may happen much later. Avoid replacing a working
	// profile with an expired key, without replaying the one-time claim.
	if err := a.check(p.session.secret); err != nil {
		if errors.Is(err, errExpired) {
			a.setView(errorView("reauth", r.Agent))
			return nil
		}
		return errors.New("暂时无法核对连接。请检查网络后再继续保存，原配置已保留。")
	}
	a.connectionMu.Lock()
	if !stillCurrent() {
		a.connectionMu.Unlock()
		return stale
	}
	a.setView(connecting(r.Agent, 2))
	err := a.writeConnectionLocked(r.Agent, p.session.secret)
	a.connectionMu.Unlock()
	if err != nil {
		a.fail(r.Agent, err, "config-write-failed", p.session.ticket)
		return nil
	}
	a.verifyConnection(p.session, "present")
	a.finishDesktopConnection(r.Agent, autoOpen)
	return nil
}
