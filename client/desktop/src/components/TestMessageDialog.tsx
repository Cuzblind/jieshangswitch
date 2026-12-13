import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { desktopWalletIdentity, type Agent, type DesktopState } from "@/lib/desktop";

export function testMessageIdentity(state: DesktopState | undefined, agent: Agent) {
  const status = state?.statuses?.find((item) => item.agent === agent);
  const catalog = state?.catalogs?.[agent];
  return JSON.stringify([
    desktopWalletIdentity(state), agent, status?.state, status?.tier, catalog?.tier,
    catalog?.active_model || catalog?.default_model,
  ]);
}

export function TestMessageDialog({
  agent, state, identity, disabled, onClose, onSend,
}: {
  agent: Agent;
  state?: DesktopState;
  identity: string;
  disabled: boolean;
  onClose: () => void;
  onSend: () => void;
}) {
  const current = state?.statuses?.find((item) => item.agent === agent);
  const ready = current?.state === "ok" && testMessageIdentity(state, agent) === identity;
  const tool = agent === "claude" ? "Claude Code" : "Codex";
  const catalog = state?.catalogs?.[agent];
  const model = catalog?.active_model || catalog?.default_model;
  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>发送一条测试消息？</DialogTitle>
          <DialogDescription>
            {ready
              ? `用 ${tool} 的命令行配置发送一条简短请求，按实际用量计费。只想查看连接状态，可以返回点「免费检查连接」。`
              : "账户、线路或模型已变化，请返回首页重新确认。"}
          </DialogDescription>
        </DialogHeader>
        {ready && (
          <div className="mt-3 space-y-1 rounded-lg bg-surface-2 px-3 py-2 text-sm">
            <p>付费方 · {state?.workspace?.kind === "team" ? state.workspace.label || "团队" : "个人账户"}</p>
            <p className="break-words">{agent === "claude" ? "命令行模型" : "当前配置"} · {model || "发送前读取当前模型"}</p>
            {agent === "claude" && <p>这项测试无法确认 Claude 桌面版是否已加载模型。</p>}
          </div>
        )}
        <div className="mt-5 flex justify-end gap-2">
          <Button variant="tertiary" onClick={onClose}>取消</Button>
          <Button variant="primary" disabled={disabled || !ready} onClick={onSend}>确认发送并计费</Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
