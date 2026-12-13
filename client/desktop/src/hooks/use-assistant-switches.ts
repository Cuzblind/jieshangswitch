import { useEffect, useRef, useState } from "react";
import { desktopAction, desktopSelectModel, desktopSwitchTier, type Agent, type CatalogSnapshot, type DesktopState } from "@/lib/desktop";

type Choice =
  | { kind: "tier"; tier: string }
  | { kind: "model"; model?: string; mode?: "cn" | "native" | "desktop"; tier?: string };
type Operation = "apply" | "check-tier" | "sync-catalog";

export interface SwitchFeedback {
  choice: Choice;
  operation: Operation;
  phase: "pending" | "slow" | "error" | "done";
  message: string;
  scope: string;
  previousCatalog?: CatalogSnapshot;
}

export function switchPending(feedback?: SwitchFeedback) {
  return feedback?.phase === "pending" || feedback?.phase === "slow";
}

function scopeOf(state?: DesktopState) {
  return JSON.stringify([state?.connectionEpoch, state?.workspace?.kind, state?.workspace?.teamId, state?.accountLabel]);
}

export function useAssistantSwitches(state: DesktopState | undefined, blocked: boolean, applyState: (s: DesktopState) => void) {
  const [entries, setEntries] = useState<Partial<Record<Agent, SwitchFeedback>>>({});
  const requestRef = useRef(0);
  const active = useRef(new Map<Agent, { sequence: number; scope: string; timer?: number; pending: boolean }>());
  const scope = scopeOf(state);
  const scopeRef = useRef(scope);
  scopeRef.current = scope;
  useEffect(() => {
    const requests = active.current;
    return () => {
      for (const request of requests.values()) window.clearTimeout(request.timer);
      requests.clear();
    };
  }, []);
  function forAgent(agent: Agent) {
    return entries[agent]?.scope === scope ? entries[agent] : undefined;
  }

  async function run(agent: Agent, choice: Choice, operation: Operation = "apply") {
    const previous = active.current.get(agent);
    if (blocked || (previous?.scope === scope && previous.pending)) return;
    window.clearTimeout(previous?.timer);
    const request = { sequence: ++requestRef.current, scope, pending: true, timer: undefined as number | undefined };
    active.current.set(agent, request);
    const option = state?.statuses.find((s) => s.agent === agent)?.tiers?.find((t) => choice.kind === "tier" && t.name === choice.tier);
    const target = choice.kind === "tier" ? (option?.label || choice.tier) + "线路" : choice.model || "原版 Claude";
    const label = operation === "check-tier" ? "正在确认当前线路…" : operation === "sync-catalog" ? "正在同步模型清单…" : `正在切换到${target}…`;
    const base = { scope, choice, operation, previousCatalog: state?.catalogs?.[agent] };
    const ownsFeedback = () => active.current.get(agent) === request && scopeRef.current === scope;
    function show(phase: SwitchFeedback["phase"], message: string, nextOperation = operation) {
      if (!ownsFeedback()) return;
      setEntries((current) => ({ ...current, [agent]: { ...base, phase, message, operation: nextOperation } }));
    }
    function clear() {
      if (!ownsFeedback()) return;
      setEntries((current) => ({ ...current, [agent]: undefined }));
      active.current.delete(agent);
    }
    show("pending", "");
    request.timer = window.setTimeout(() => show("slow", label), 300);
    try {
      const next = operation !== "apply" ? await desktopAction(operation, agent)
        : choice.kind === "tier" ? await desktopSwitchTier(agent, choice.tier)
        : await desktopSelectModel(agent, { model: choice.model, mode: choice.mode, tier: choice.tier });
      window.clearTimeout(request.timer);
      if (!ownsFeedback()) return;
      const result = next.view;
      // The native bridge returns a shared snapshot. A different assistant's
      // view (or a different connection) cannot confirm this operation.
      if (scopeOf(next) !== scope || result.screen !== "home" || (result.agent && result.agent !== agent)) {
        clear();
        return;
      }
      // A whole-state reply belongs to the latest switch. Independent
      // assistants may still finish and show their own local feedback.
      if (request.sequence === requestRef.current) applyState(next);
      if (result.switchStatus === "check-tier" || result.switchStatus === "sync-catalog") {
        show("error", result.notice || "请重新确认切换结果。", result.switchStatus);
      } else if (result.switchStatus === "retry") {
        show("error", result.notice || "切换失败，请重试。");
      } else {
        show("done", result.notice || "已切换。");
        request.timer = window.setTimeout(clear, 4500);
      }
    } catch (error) {
      window.clearTimeout(request.timer);
      if (choice.kind === "tier" && operation === "apply") {
        // The native bridge may have lost the reply after the gateway committed.
        show("error", "暂未确认切换结果，请重新检查当前线路。", "check-tier");
      } else {
        show("error", typeof error === "string" ? error : "操作未完成，请重试。");
      }
    } finally {
      request.pending = false;
    }
  }
  function retry(agent: Agent) {
    const entry = forAgent(agent);
    if (entry?.phase === "error") void run(agent, entry.choice, entry.operation);
  }
  function finishDesktopSync(next: DesktopState) {
    const entry = forAgent("claude");
    if (entry?.phase !== "error" || entry.operation !== "sync-catalog") return;
    if (scopeOf(next) !== scope || next.view.screen !== "home" || next.view.agent !== "claude") return;
    if (!next.catalogs?.claude?.gui_model_synced || next.catalogs.claude.gui_model_pending) return;
    setEntries((current) => current.claude === entry ? { ...current, claude: undefined } : current);
  }
  return { forAgent, run, retry, finishDesktopSync, switching: switchPending(forAgent("claude")) || switchPending(forAgent("codex")) };
}
