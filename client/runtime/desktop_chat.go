package clientruntime

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// The renderer receives a random one-use reference, never the credential or
// an account fingerprint. Equal masked account names need not be the same payer.
type chatTarget struct {
	secret, payer, workspace, tier, model string
	epoch                                 uint64
}

type chatApproval struct {
	target chatTarget
	proof  string
}

var errChatChanged = errors.New("账户、线路或模型已变化，未发送测试消息。请刷新后重新确认。")

func desktopTestChatModel(cat *DesktopCatalogPayload) (string, error) {
	if cat == nil || !cat.Enabled || len(cat.Models) == 0 {
		return "", errors.New("当前线路暂无授权模型，请切换线路或联系管理员")
	}
	model := cmp.Or(cat.ActiveModel, cat.DefaultModel, cat.Models[0].ID)
	if cat.NeedsReplacement || !catalogContainsModel(cat, model) {
		return "", errors.New("当前线路未授权所选模型，请先选择可用模型")
	}
	return model, nil
}

func (a *App) chatTargetLocked(st AgentStatus) (chatTarget, bool) {
	cat := a.publishedCatalogLocked(st.Agent)
	model, err := desktopTestChatModel(cat)
	secret := a.catalogSecrets[st.Agent]
	if err != nil || !catalogMatchesAgent(cat, st.Agent) || secret == "" || !st.Configured || st.State != "ok" || st.payerKey == "" ||
		(st.AccountLabel == "" && st.WorkspaceLabel == "") || a.catalogWithdrawnLocked(st.Agent) ||
		(st.Tier != "" && cat.Tier != "" && st.Tier != cat.Tier) {
		return chatTarget{}, false
	}
	return chatTarget{secret: secret, payer: st.payerKey, workspace: st.WorkspaceLabel,
		tier: cmp.Or(st.Tier, cat.Tier), model: model, epoch: a.catalogEpoch[st.Agent]}, true
}

func (a *App) chatProofLocked(st AgentStatus) string {
	target, ok := a.chatTargetLocked(st)
	if !ok {
		delete(a.chatApprovals, st.Agent)
		return ""
	}
	if a.chatApprovals == nil {
		a.chatApprovals = make(map[string]chatApproval)
	}
	if saved := a.chatApprovals[st.Agent]; saved.target == target {
		return saved.proof
	}
	proof := rand.Text()
	a.chatApprovals[st.Agent] = chatApproval{target, proof}
	return proof
}

func (a *App) currentChatTargetLocked(agent string) chatTarget {
	for _, st := range a.statuses {
		if st.Agent == agent {
			target, _ := a.chatTargetLocked(st)
			return target
		}
	}
	return chatTarget{}
}

func (a *App) confirmedTestChat(req DesktopRequest) (string, time.Duration, error) {
	agent := req.Agent
	a.mu.Lock()
	approval := a.chatApprovals[agent]
	if !req.Confirm || req.Approval == "" || req.Approval != approval.proof || approval.target != a.currentChatTargetLocked(agent) {
		a.mu.Unlock()
		return "", 0, errChatChanged
	}
	delete(a.chatApprovals, agent)
	a.mu.Unlock()

	r := a.beginDesktopRead(a.reserveDesktopRead(agent, false), "")
	target := approval.target
	if r.secret != target.secret || r.epoch != target.epoch {
		return "", 0, errChatChanged
	}
	// Both checks are free. Confirm the payer for THIS key, even if the home
	// page is showing another assistant's account. Never retry the paid POST.
	var payer *balanceMeta
	var tier tierMeta
	var status connState
	checked := make(chan struct{})
	go func() {
		defer close(checked)
		_, payer, tier, status = a.checkDesktopBalance(agent, r.secret, 1)
	}()
	model, err := a.prepareChatModel(r)
	<-checked
	if err != nil {
		return "", 0, err
	}
	if status != connOK || payer == nil {
		return "", 0, errors.New("未能确认付费账户，未发送测试消息。请联网后重新检查。")
	}
	workspace := ""
	if payer.workspace != nil {
		workspace = payer.workspace.Label
	}
	a.connectionMu.Lock()
	secret := a.configuredDesktopSecret(agent)
	a.mu.Lock()
	current := a.currentChatTargetLocked(agent)
	a.mu.Unlock()
	a.connectionMu.Unlock()
	if current != target || secret != target.secret || walletIdentityKey(agent, payer) != target.payer || workspace != target.workspace ||
		tier.tier != "" && tier.tier != target.tier || model != target.model {
		return "", 0, errChatChanged
	}
	return a.sendChatProbe(agent, secret, model)
}

func parseChatReply(agent string, raw []byte) (string, error) {
	type block struct{ Type, Text string }
	var out struct {
		Model, Status string
		Error         json.RawMessage
		Content       []block
		Output        []struct {
			Type, Status string
			Content      []block
		}
		OutputText string `json:"output_text"`
	}
	bad := errors.New("服务器没有返回完整的文字回复，请检查线路或模型后再试")
	if json.Unmarshal(raw, &out) != nil || (len(out.Error) > 0 && string(out.Error) != "null") ||
		(out.Status != "" && out.Status != "completed") {
		return "", bad
	}
	hasText := func(blocks []block, kind string) bool {
		for _, b := range blocks {
			if (b.Type == kind || b.Type == "") && strings.TrimSpace(b.Text) != "" {
				return true
			}
		}
		return false
	}
	if agent == "claude" && hasText(out.Content, "text") {
		return out.Model, nil
	}
	if agent == "codex" {
		if strings.TrimSpace(out.OutputText) != "" {
			return out.Model, nil
		}
		for _, item := range out.Output {
			if (item.Type == "message" || item.Type == "") && (item.Status == "" || item.Status == "completed") && hasText(item.Content, "output_text") {
				return out.Model, nil
			}
		}
	}
	return "", bad
}
