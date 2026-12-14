import { lazy, Suspense, useEffect, useRef, useState } from "react";
import firstPrompt from "@/first-prompt.txt?raw";
import { formatCompactTokens } from "@/lib/format-tokens";
import { TestMessageDialog, testMessageIdentity } from "@/components/TestMessageDialog";
import "@/i18n";
import {
  ArrowLeftRight,
  ArrowUpRight,
  BarChart3,
  BookOpen,
  Building2,
  ChevronRight,
  ChevronsUpDown,
  Copy,
  Cpu,
  ExternalLink,
  FileText,
  FolderOpen,
  House,
  LifeBuoy,
  Loader2,
  Plug,
  RefreshCw,
  RotateCcw,
  Settings,
  User,
  Wallet,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Banner, BannerAction, BannerActions, BannerDescription, BannerTitle } from "@/components/ui/banner";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import {
  DropdownContent,
  DropdownLabel,
  DropdownMenu,
  DropdownSeparator,
  DropdownTrigger,
} from "@/components/ui/dropdown";
import { MenuItem } from "@/components/ui/menu-item";
import { Textarea } from "@/components/ui/textarea";
import { Tooltip, TooltipProvider } from "@/components/ui/tooltip";
import { FluidHoverHighlight } from "@/components/fluid-hover-highlight";
import { AssistantCard } from "@/components/AssistantCard";
import { CommandPalette } from "@/components/CommandPalette";
import { OperationDialog, ClientUpdateDialog } from "@/components/Dialogs";
import { BrandIcon } from "@/components/BrandIcon";
import { useAssistantSwitches } from "@/hooks/use-assistant-switches";
import { useFluidHover } from "@/hooks/use-fluid-hover";
import { Elevated } from "@/lib/elevated";
import { FluidProvider } from "@/lib/fluid-provider";
import { fontWeights } from "@/lib/font-weight";
import { useTheme } from "@/lib/theme";
import { useShape } from "@/lib/shape-context";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import { buildCommands, type CommandIntent, type Page } from "@/lib/command-palette";
import { buildDiagnosticJsonBundle, workDirKind } from "@/lib/diagnostics";
import { useTranslation } from "react-i18next";
import {
  desktopAction,
  hasLocalConnection,
  desktopCatalog,
  desktopMcpAction,
  desktopSetWorkDir,
  desktopSkillAction,
  desktopSkillsCatalog,
  desktopPromptAction,
  desktopState,
  desktopUsage,
  desktopWalletIdentity,
  formatToolUpdateTarget,
  onDesktopState,
  checkAppUpdate,
  applyAppUpdate,
  cancelAppUpdate,
  onAppUpdateProgress,
  type Action,
  type Agent,
  type DesktopState,
  type McpInput,
  type PromptArgs,
  type AppUpdate,
  type UsageRange,
} from "@/lib/desktop";

const ModelsPage = lazy(() => import("@/components/ModelsPage").then((m) => ({ default: m.ModelsPage })));
const PromptsPanel = lazy(() => import("@/components/PromptsPanel").then((m) => ({ default: m.PromptsPanel })));
const McpPanel = lazy(() => import("@/components/McpPanel").then((m) => ({ default: m.McpPanel })));
const SkillsPanel = lazy(() => import("@/components/SkillsPanel").then((m) => ({ default: m.SkillsPanel })));
const SettingsPage = lazy(() => import("@/components/SettingsPage").then((m) => ({ default: m.SettingsPage })));
const UsagePage = lazy(() => import("@/components/UsagePage").then((m) => ({ default: m.UsagePage })));

export const agents = [
  {
    agent: "claude" as const,
    name: "Claude Code",
    description: "适合整理资料、读论文、写文档。",
  },
  {
    agent: "codex" as const,
    name: "Codex",
    description: "适合写代码、分析表格、自动处理重复任务。",
  },
];

const pages: { page: Page; icon: typeof House; title: string; subtitle: string }[] = [
  { page: "home", icon: House, title: "我的助手", subtitle: "本机配置会保留。更换线路会改变后续用量的价格。" },
  { page: "usage", icon: BarChart3, title: "用量与日志", subtitle: "查看真实消费金额、Token 用量、年度活跃度与最近请求记录。" },
  { page: "models", icon: Cpu, title: "可用模型", subtitle: "当前线路最新可用模型清单，支持一键设为默认或复制模型 ID。" },
  { page: "skills", icon: BookOpen, title: "Skills", subtitle: "给助手装上专门的本领，比如写论文、做表格、查文献。" },
  { page: "mcp", icon: Plug, title: "MCP 服务", subtitle: "让助手连接文件、数据库、浏览器等外部工具。" },
  { page: "prompts", icon: FileText, title: "提示词", subtitle: "为助手准备常用的规则，启用后新开的会话会按它工作。" },
  { page: "settings", icon: Settings, title: "设置", subtitle: "外观、更新和恢复。" },
];

function AgentTabs({ value, busy, onChange }: { value: Agent; busy: boolean; onChange: (a: Agent) => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const hover = useFluidHover(ref, { axis: "x" });
  const shape = useShape();

  return (
    <div
      ref={ref}
      className="relative inline-flex items-center gap-0.5 rounded-lg bg-surface-2 p-0.5 ring-1 ring-border"
      role="group"
      aria-label="选择助手"
      {...hover.handlers}
    >
      <FluidHoverHighlight hover={hover} className={cn(shape.bg, "z-0")} />
      {agents.map((item, index) => {
        const active = value === item.agent;
        return (
          <button
            key={item.agent}
            ref={(el) => hover.registerItem(index, el)}
            type="button"
            aria-pressed={active}
            disabled={busy}
            onClick={() => onChange(item.agent)}
            className={cn(
              "relative z-10 inline-flex h-7 items-center gap-1.5 rounded-md px-3 whitespace-nowrap transition-colors duration-80 disabled:opacity-50",
              typeClass("caption"),
              active ? "choice-active" : "choice-idle",
            )}
            style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
          >
            <BrandIcon agent={item.agent} size={14} />
            {item.name}
          </button>
        );
      })}
    </div>
  );
}

const message = (err: unknown, fallback: string) => (typeof err === "string" ? err : fallback);

function DesktopShell() {
  const { mode, setMode } = useTheme();
  const { t } = useTranslation();
  const shape = useShape();
  const navRef = useRef<HTMLElement>(null);
  const navHover = useFluidHover(navRef, { axis: "y" });
  const lastFocusRefreshRef = useRef(0);
  const lastUsageWalletRef = useRef("");
  const lastCatalogKeyRef = useRef("");
  const lastSkillCatalogWalletRef = useRef("");
  const usageRequestRef = useRef(0);
  const catalogRequestRef = useRef(0);
  const skillCatalogRequestRef = useRef(0);
  const panelRequestRef = useRef(0);

  const [state, setState] = useState<DesktopState>();
  const stateRef = useRef(state);
  stateRef.current = state;
  const [page, setPage] = useState<Page>("home");
  const pageRef = useRef(page);
  pageRef.current = page;
  const balanceRequest = useRef(false);
  const [balanceLoading, setBalanceLoading] = useState(false);
  const [balanceError, setBalanceError] = useState("");
  async function refreshBalance(manual = true) {
    if (balanceRequest.current) return;
    const wallet = desktopWalletIdentity(stateRef.current);
    balanceRequest.current = true;
    setBalanceLoading(true);
    setBalanceError("");
    try {
      // An interrupted startup can leave no wallet selected. In that case
      // retry both status checks so the cards and wallet recover together.
      if (manual && stateRef.current?.statuses?.some(s => hasLocalConnection(s) || s.state === "withdrawn")) {
        const next = await desktopAction("refresh");
        if (wallet === desktopWalletIdentity(stateRef.current)) applyState(next);
        return;
      }
      const next = await desktopAction("balance-refresh");
      if (desktopWalletIdentity(next) === wallet) {
        setState(previous =>
          previous && desktopWalletIdentity(previous) === wallet && (previous.revision ?? 0) <= (next.revision ?? 0)
            ? { ...previous, balance: next.balance, today: next.today, statuses: previous.statuses.map(status => {
                const updated = next.statuses.find(item => item.agent === status.agent);
                return updated ? { ...status, balanceText: updated.balanceText } : status;
              }) }
            : previous,
        );
      }
    } catch {
      if (manual && wallet === desktopWalletIdentity(stateRef.current)) setBalanceError("刷新失败，仍显示上次余额");
    } finally {
      balanceRequest.current = false;
      setBalanceLoading(false);
    }
  }
  const [pending, setPending] = useState(false);
  const [launching, setLaunching] = useState<Partial<Record<Agent, boolean>>>({});
  const [switchOpen, setSwitchOpen] = useState(false);
  const [switchBoth, setSwitchBoth] = useState(false);
  const [testTarget, setTestTarget] = useState<{ agent: Agent; identity: string }>();
  const [error, setError] = useState("");
  const [copied, setCopied] = useState("");
  const [diagnosticFallback, setDiagnosticFallback] = useState("");
  const [dismissedView, setDismissedView] = useState("");
  const [launchFeedback, setLaunchFeedback] = useState<{
    action: "launch" | "launch-gui"; agent: Agent; error?: string;
  }>();
  const [goneNotice, setGoneNotice] = useState("");
  // Bumped after each finished action so a repeated, identical notice shows again.
  const [noticeSeq, setNoticeSeq] = useState(0);
  const [cancelling, setCancelling] = useState(false);
  const [panelAgent, setPanelAgent] = useState<Agent>("claude");
  const [usageRange, setUsageRange] = useState<UsageRange>("24h");
  const [usageLoading, setUsageLoading] = useState(false);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [skillCatalogLoading, setSkillCatalogLoading] = useState(false);
  const [skillCatalogError, setSkillCatalogError] = useState("");
  const [clientUpdate, setClientUpdate] = useState<AppUpdate>();
  const [availableUpdate, setAvailableUpdate] = useState<AppUpdate>();
  const [availableVersion, setAvailableVersion] = useState("");
  const [dismissedUpdateVersion, setDismissedUpdateVersion] = useState("");
  const [clientChecking, setClientChecking] = useState(false);
  const [clientUpdating, setClientUpdating] = useState(false);
  const [updateProgress, setUpdateProgress] = useState("");
  const [dismissedLowBalance, setDismissedLowBalance] = useState(false);
  const [dismissedStarterPrompt, setDismissedStarterPrompt] = useState(() => {
    try {
      return localStorage.getItem("jieshangai:dismiss-starter-prompt") === "1";
    } catch {
      return false;
    }
  });

  const applyState = (next: DesktopState) =>
    setState((previous) =>
      !previous || (next.revision ?? 0) >= (previous.revision ?? 0) ? next : previous,
    );

  useEffect(() => {
    let active = true;
    let dispose: (() => void) | undefined;
    const autoUpdate = window.setTimeout(() => {
      try {
        const last = Number(localStorage.getItem("jieshangai:tool-update-check") || 0);
        if (Date.now() - last < 24 * 60 * 60 * 1000) return;
      } catch {
        /* Storage can be disabled; the manual check still works. */
      }
      void desktopAction("check-updates")
        .then((next) => {
          if (active) applyState(next);
        })
        .catch(() => {});
    }, 3000);
    // Subscribe before reading the initial snapshot so cold-start events survive.
    void onDesktopState((next) => {
      if (active) applyState(next);
    })
      .then((unlisten) => {
        if (!active) {
          unlisten();
          return;
        }
        dispose = unlisten;
        return desktopState().then((next) => {
          if (active) applyState(next);
        });
      })
      .catch(() => {
        if (active) setError("没能连接客户端服务，请关闭接上AI后重新打开。");
      });
    return () => {
      active = false;
      window.clearTimeout(autoUpdate);
      dispose?.();
    };
  }, []);

  useEffect(() => {
    let live = true;
    let dispose: (() => void) | undefined;
    void onAppUpdateProgress(({ received, total }) => {
      if (live)
        setUpdateProgress(
          `正在下载更新：${(received / 1048576).toFixed(1)} MB${total ? ` / ${(total / 1048576).toFixed(1)} MB` : ""}`,
        );
    })
      .then((fn) => {
        if (live) dispose = fn;
        else fn();
      })
      .catch(() => {});
    return () => {
      live = false;
      dispose?.();
    };
  }, []);

  useEffect(() => {
    let active = true;
    const timer = window.setTimeout(() => {
      try {
        const key = "jieshangai:client-update-check";
        if (Date.now() - Number(localStorage.getItem(key) || 0) < 86400000) return;
        localStorage.setItem(key, String(Date.now()));
      } catch {
        /* Manual checking remains available. */
      }
      void checkAppUpdate()
        .then((update) => {
          if (active && update.available) {
            setAvailableUpdate(update);
            setAvailableVersion(update.version || "新版本");
          }
        })
        .catch(() => {});
    }, 5000);
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, []);

  const busy = pending || !!state?.view.busy || clientUpdating;
  const unavailable = state?.engineReady === false || !!state?.engineError;
  const switches = useAssistantSwitches(state, busy || unavailable, applyState);
  const switching = switches.switching;
  const installing = !!state?.installTasks?.some((task) => task.busy);

  // Refresh just the selected wallet when returning from the browser (e.g. after recharge).
  useEffect(() => {
    let active = true;
    const onFocus = () => {
      if (!active || busy || switching || unavailable || installing || !state?.authorized) return;
      const now = Date.now();
      if (now - lastFocusRefreshRef.current < 30000 || stateRef.current?.statuses?.some(hasLocalConnection)) return;
      lastFocusRefreshRef.current = now;
      void refreshBalance(false);
    };
    window.addEventListener("focus", onFocus);
    return () => {
      active = false;
      window.removeEventListener("focus", onFocus);
    };
  }, [busy, switching, unavailable, installing, state?.authorized]);

  async function checkClientUpdate() {
    setClientChecking(true);
    setError("");
    try {
      const update = await checkAppUpdate();
      setAvailableUpdate(update.available ? update : undefined);
      setAvailableVersion(update.available ? update.version || "新版本" : "");
      if (update.available) setDismissedUpdateVersion("");
      setClientUpdate(update);
    } catch (err) {
      setError(message(err, "更新检查未完成，当前版本仍可使用。"));
    } finally {
      setClientChecking(false);
    }
  }
  async function installClientUpdate() {
    if (!clientUpdate?.version) return;
    setClientUpdating(true);
    setUpdateProgress("正在准备更新……");
    try {
      await applyAppUpdate(clientUpdate.version);
    } catch (err) {
      if (!(typeof err === "string" && err.includes("已取消")))
        setError(message(err, "更新未完成，当前版本已保留。"));
    } finally {
      setClientUpdating(false);
    }
  }
  function closeClientUpdate() {
    setClientUpdate(undefined);
    if (clientUpdating) void cancelAppUpdate().catch(() => {});
    setClientUpdating(false);
  }

  // The daily check counts only once it finished cleanly; a failed one retries next launch.
  const updates = state?.toolUpdates;
  const checkedClean = updates && !updates.checking && !updates.error ? (updates.checkedAt ?? "") : "";
  useEffect(() => {
    if (!checkedClean) return;
    try {
      localStorage.setItem("jieshangai:tool-update-check", String(Date.parse(checkedClean) || Date.now()));
    } catch {
      /* Storage can be disabled; the manual check still works. */
    }
  }, [checkedClean]);

  async function loadUsage(nextRange: UsageRange) {
    const walletKey = desktopWalletIdentity(stateRef.current);
    const request = ++usageRequestRef.current;
    const previousRange = state?.usage?.range ?? usageRange;
    // An attempt is separate from cached data: a failed first load waits for
    // an explicit retry, page revisit, or connection change.
    lastUsageWalletRef.current = walletKey;
    setUsageRange(nextRange);
    setUsageLoading(true);
    setError("");
    try {
      const next = await desktopUsage(nextRange);
      if (request !== usageRequestRef.current || walletKey !== desktopWalletIdentity(stateRef.current)) return;
      applyState(next);
      if (next.usage?.range) setUsageRange(next.usage.range);
    } catch (err) {
      if (request !== usageRequestRef.current || walletKey !== desktopWalletIdentity(stateRef.current)) return;
      setUsageRange(previousRange);
      if (pageRef.current === "usage") setError(message(err, "没能读取用量记录，请再试一次。"));
    } finally {
      if (request === usageRequestRef.current) setUsageLoading(false);
    }
  }
  async function loadPanel(next: Page, agent: Agent) {
    const panelRequest = ++panelRequestRef.current;
    setPanelAgent(agent);
    setError("");
    try {
      if (next === "models") {
        const walletKey = desktopWalletIdentity(stateRef.current);
        const request = ++catalogRequestRef.current;
        lastCatalogKeyRef.current = `${walletKey}|${agent}`;
        setCatalogLoading(true);
        try {
          const updated = await desktopCatalog(agent);
          if (request !== catalogRequestRef.current || walletKey !== desktopWalletIdentity(stateRef.current)) return;
          applyState(updated);
        } catch (err) {
          if (request === catalogRequestRef.current && walletKey === desktopWalletIdentity(stateRef.current) && pageRef.current === "models") {
            setError(message(err, "没能读取可用模型，请再试一次。"));
          }
        } finally {
          if (request === catalogRequestRef.current) setCatalogLoading(false);
        }
        return;
      }
      if (next === "prompts") applyState(await desktopPromptAction("prompts-list", agent));
      if (next === "mcp") applyState(await desktopMcpAction("mcp-list", agent));
      if (next === "skills") {
        applyState(await desktopSkillAction("skills-list", agent));
        void loadSkillCatalog(agent);
      }
    } catch (err) {
      if (panelRequest !== panelRequestRef.current || pageRef.current !== next) return;
      const what =
        next === "models"
          ? "可用模型"
          : next === "mcp"
            ? "MCP 服务"
            : next === "skills"
              ? "Skills"
              : "提示词";
      setError(message(err, `没能读取${what}，请再试一次。`));
    }
  }
  function go(next: Page) {
    setLaunchFeedback(undefined);
    ++panelRequestRef.current;
    if (next === "usage") lastUsageWalletRef.current = "";
    if (next === "models") lastCatalogKeyRef.current = "";
    if (next === "skills") lastSkillCatalogWalletRef.current = "";
    setPage(next);
    setError("");
    if (!["home", "settings", "usage", "models"].includes(next)) void loadPanel(next, panelAgent);
  }
  async function loadSkillCatalog(agent?: Agent) {
    const connectedNow = !!stateRef.current?.statuses?.some((s) => s.state === "ok");
    if (!connectedNow) {
      setSkillCatalogError("");
      return;
    }
    const walletKey = desktopWalletIdentity(stateRef.current);
    const request = ++skillCatalogRequestRef.current;
    lastSkillCatalogWalletRef.current = walletKey;
    setSkillCatalogLoading(true);
    setSkillCatalogError("");
    try {
      const updated = await desktopSkillsCatalog(agent);
      if (request !== skillCatalogRequestRef.current || walletKey !== desktopWalletIdentity(stateRef.current)) return;
      applyState(updated);
    } catch (err) {
      if (request !== skillCatalogRequestRef.current || walletKey !== desktopWalletIdentity(stateRef.current)) return;
      setSkillCatalogError(message(err, "暂时读不到官方 Skill 广场，请稍后再试。"));
    } finally {
      if (request === skillCatalogRequestRef.current) setSkillCatalogLoading(false);
    }
  }
  async function runPrompt(action: "prompt-save" | "prompt-enable" | "prompt-delete", args: PromptArgs) {
    setPending(true);
    setError("");
    try {
      applyState(await desktopPromptAction(action, panelAgent, args));
      return true;
    } catch (err) {
      setError(message(err, "提示词操作没能完成，请再试一次。"));
      return false;
    } finally {
      setPending(false);
    }
  }
  async function runMcp(
    action: "mcp-save" | "mcp-enable" | "mcp-disable" | "mcp-delete",
    args: { promptId?: string; mcp?: McpInput },
  ) {
    setPending(true);
    setError("");
    try {
      applyState(await desktopMcpAction(action, panelAgent, args));
      return true;
    } catch (err) {
      setError(message(err, "MCP 操作没能完成，请再试一次。"));
      return false;
    } finally {
      setPending(false);
    }
  }
  async function runSkill(
    action: "skill-import" | "skill-import-zip" | "skill-install-remote" | "skill-enable" | "skill-disable" | "skill-delete",
    dir: string,
  ) {
    setPending(true);
    setError("");
    try {
      const next = await desktopSkillAction(action, panelAgent, dir);
      applyState(next);
      if (next.view.notice) {
        setGoneNotice("");
        setNoticeSeq((n) => n + 1);
      }
      return true;
    } catch (err) {
      setError(message(err, "Skill 操作没能完成，请再试一次。"));
      return false;
    } finally {
      setPending(false);
    }
  }
  async function act(action: Action, agent?: Agent, confirm = false) {
    if (busy || unavailable) return;
    if (agent && launching[agent]) return;
    if (action === "test-chat") {
      if (agent) setTestTarget({ agent, identity: testMessageIdentity(stateRef.current, agent) });
      return;
    }
    return runAction(action, agent, confirm);
  }
  async function runAction(action: Action, agent?: Agent, confirm = false) {
    const launch = agent && (action === "launch" || action === "launch-gui")
      ? { action, agent } as const : undefined;
    setLaunchFeedback(launch);
    const background = ["refresh", "install-suite", "update-tool", "check-updates"].includes(action);
    if (launch) setLaunching(prev => ({ ...prev, [launch.agent]: true }));
    else if (!background) setPending(true);
    setDismissedView(action === "refresh" ? viewKey : "");
    setError("");
    try {
      const next = await desktopAction(action, agent, confirm);
      applyState(next);
      if (action === "launch-gui" && agent === "claude") switches.finishDesktopSync(next);
      setLaunchFeedback(prev => prev === launch ? undefined : prev);
      setNoticeSeq((n) => n + 1);
    } catch (err) {
      const detail = message(err, "操作没能完成，请再试一次。");
      if (launch) {
        // A rejected confirmation leaves the previous view in the engine.
        // Show the error. Retrying must request fresh approval.
        if (confirm) setDismissedView(viewKey);
        setLaunchFeedback({ ...launch, error: detail });
      } else setError(detail);
    } finally {
      if (launch) setLaunching(prev => ({ ...prev, [launch.agent]: false }));
      else if (!background) setPending(false);
    }
  }
  // One button checks both assistants and this client; updates follow from it.
  const toolUpdatesReady = (state?.tools ?? []).filter((t) => t.updateAvailable).map((t) => t.agent);
  async function checkAll() {
    void checkAppUpdate()
      .then((update) => {
        setAvailableUpdate(update.available ? update : undefined);
        setAvailableVersion(update.available ? update.version || "新版本" : "");
        if (update.available) {
          setDismissedUpdateVersion("");
          setClientUpdate(update);
        }
      })
      .catch(() => {});
    await act("check-updates");
  }
  function openAvailableUpdate() {
    if (availableUpdate?.available) {
      setClientUpdate(availableUpdate);
      return;
    }
    void checkClientUpdate();
  }
  async function updateAll() {
    for (const agent of toolUpdatesReady) await act("update-tool", agent);
  }
  async function cancelInstall(agent?: Agent) {
    if (cancelling) return;
    setCancelling(true);
    try {
      applyState(await desktopAction("cancel-install", agent));
    } catch {
      setError("暂时没能取消安装，请稍后再试。");
    } finally {
      setCancelling(false);
    }
  }
  async function copy(
    action: "copy-qq" | "copy-email" | "copy-report" | "copy-first-prompt",
    label: string,
  ) {
    try {
      await desktopAction(action);
      setCopied(label);
    } catch {
      setError("没能复制，请手动选中并复制。");
    }
  }
  async function copyPaletteDiagnostics() {
    const json = JSON.stringify(buildDiagnosticJsonBundle(stateRef.current), null, 2);
    try {
      await navigator.clipboard.writeText(json);
      setCopied("脱敏诊断信息");
    } catch {
      setDiagnosticFallback(json);
    }
  }

  async function selectWorkDir(dir: string) {
    if (busy || unavailable) return;
    setPending(true);
    setError("");
    try {
      const next = await desktopSetWorkDir(dir);
      applyState(next);
      if (next.view.notice) {
        setGoneNotice("");
        setNoticeSeq((n) => n + 1);
      }
    } catch (err) {
      setError(message(err, "没能切换工作目录，请再试一次。"));
    } finally {
      setPending(false);
    }
  }

  function executeCommand(intent: CommandIntent) {
    switch (intent.kind) {
      case "page": return go(intent.page);
      case "action": return void act(intent.action, intent.agent);
      case "tier": {
        if (page !== "home") go("home");
        return void switches.run(intent.agent, { kind: "tier", tier: intent.tier });
      }
      case "directory": return void selectWorkDir(intent.path);
      case "theme": return setMode(intent.mode);
      case "balance": return void refreshBalance();
      case "update": return void checkClientUpdate();
      case "copy-report": return void copyPaletteDiagnostics();
    }
  }

  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(""), 3000);
    return () => window.clearTimeout(timer);
  }, [copied]);

  const view = state?.view;
  const viewKey = JSON.stringify(view ?? {});
  const dismissDialog = () => {
    setDismissedView(viewKey);
    if (!unavailable && !busy)
      void desktopAction("home")
        .then(applyState)
        .catch(() => {});
  };
  // Claude can be in front when it reports a failed model load.
  const noticeKey = `${viewKey}#${noticeSeq}`;
  const notice = !view?.switchStatus && view?.notice && goneNotice !== noticeKey ? view.notice : "";
  const diagnosticCopied = copied === "脱敏诊断信息";
  const toastMessage = launchFeedback?.error || (launchFeedback && "正在打开助手…") || (diagnosticCopied ? "已复制脱敏诊断信息" : notice);
  useEffect(() => {
    if (!view?.notice || view.noticeTone === "warning" || view.noticeTone === "error") return;
    const key = noticeKey;
    const timer = window.setTimeout(() => setGoneNotice(key), 4500);
    return () => window.clearTimeout(timer);
  }, [noticeKey]); // eslint-disable-line react-hooks/exhaustive-deps
  const modal =
    !!view && !["home", "working", "connecting"].includes(view.screen) && !view.busy && !pending && dismissedView !== viewKey;
  const current = pages.find((p) => p.page === page)!;
  const test = state?.version?.includes("-test");
  const anyConnected = !!state?.statuses?.some((s) => s.state === "ok");
  const configured = state?.statuses?.filter(s => s.configured) ?? [];
  const localAvailable = !!state?.statuses?.some(hasLocalConnection);
  const firstSetup = page === "home" && !!state && !anyConnected && !configured.length && !unavailable && !state.statuses?.some(s => s.state === "checking");
  const repairNeeded = state?.statuses?.some((s) => ["broken", "offline", "expired", "conflict"].includes(s.state));
  const [setupTitle, setupHelp] = installing
    ? ["正在安装助手", "请保持接上AI 打开。如果系统询问安装权限，请先核对应用名称。"]
    : repairNeeded
      ? ["恢复助手连接", "在要使用的助手下点「一键修复」，按提示重新连接。"]
      : state?.authorized
        ? ["选择要接上的助手", "接上后会自动配置推荐模型。原来的设置会备份，随时可以恢复。"]
        : ["先选一个助手", "将打开浏览器登录，授权后回到这里。已有应用会保留，只安装需要的组件。"];
  const claudeConnected = !!state?.statuses?.some((s) => s.agent === "claude" && s.state === "ok");
  const codexConnected = !!state?.statuses?.some((s) => s.agent === "codex" && s.state === "ok");
  const preferredSwitchAgent: Agent | undefined = codexConnected && !claudeConnected ? "codex" : undefined;
  const panelAgentConnected = !!state?.statuses?.some((s) => s.agent === panelAgent && s.state === "ok");
  const workspaceLabel = state?.workspace?.label || (state?.authorized || configured.length ? "工作区待确认" : "未登录");
  const separateAccounts = configured.length > 1 && configured.some(s =>
    (!!s.workspaceLabel && s.workspaceLabel !== state?.workspace?.label) ||
    (!!s.accountLabel && s.accountLabel !== state?.accountLabel));
  const walletIdentity = desktopWalletIdentity(state);
  useEffect(() => setBalanceError(""), [walletIdentity]);
  const isTeamWorkspace = state?.workspace?.kind === "team";
  const WorkspaceIcon = isTeamWorkspace ? Building2 : User;

  // When a deep-link or account switch changes the active wallet while the user is on Usage or Models,
  // automatically reload that page's server data so stale wallet numbers never linger.
  useEffect(() => {
    if (page !== "usage" || !anyConnected || busy || unavailable) return;
    if (lastUsageWalletRef.current === walletIdentity) return;
    void loadUsage(usageRange);
  }, [page, anyConnected, walletIdentity, usageRange, busy, unavailable]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (page !== "models" || !panelAgentConnected || busy || unavailable) return;
    const key = `${walletIdentity}|${panelAgent}`;
    if (lastCatalogKeyRef.current === key) return;
    void loadPanel("models", panelAgent);
  }, [page, panelAgent, panelAgentConnected, walletIdentity, busy, unavailable]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (page !== "skills" || !anyConnected || busy || unavailable) return;
    if (lastSkillCatalogWalletRef.current === walletIdentity) return;
    void loadSkillCatalog(panelAgent);
  }, [page, panelAgent, anyConnected, walletIdentity, busy, unavailable]); // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <div className="flex h-full min-h-0 w-full overflow-hidden bg-surface-1 text-foreground">
      {/* Sidebar */}
      <aside className="flex min-h-0 w-56 shrink-0 flex-col overflow-hidden border-r border-border bg-surface-2 px-3 py-3">
        <div className="mb-3 flex items-center gap-2.5 px-2">
          <img src="/brand.svg" alt="" className="size-6 rounded-md" />
          <span className={cn(typeClass("subtitle"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
            接上AI
          </span>
          {test && (
            <Badge variant="solid" color="amber" size="compact">
              测试版
            </Badge>
          )}
        </div>

        {/* Workspace & Account Switcher */}
        <div className="mb-3">
          <DropdownMenu size="compact" disabled={busy || switching || unavailable}>
            <DropdownTrigger
              render={
                <button
                  type="button"
                  aria-label={`工作区菜单：${workspaceLabel}`}
                  className={cn(
                    "flex w-full items-center gap-2 rounded-lg border border-border bg-surface-1 px-2.5 py-1.5 text-left transition-colors duration-80 hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50",
                  )}
                >
                  <WorkspaceIcon size={15} className="shrink-0 text-primary" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <div
                      className={cn(typeClass("caption"), "truncate text-foreground")}
                      style={{ fontVariationSettings: fontWeights.semibold }}
                    >
                      {workspaceLabel}
                    </div>
                    {state?.accountLabel && (
                      <div className={cn(typeClass("micro"), "truncate text-muted-foreground")}>
                        {state.accountLabel}
                      </div>
                    )}
                  </div>
                  <ChevronsUpDown size={13} className="shrink-0 text-muted-foreground" aria-hidden="true" />
                </button>
              }
            />
            <DropdownContent align="start" sideOffset={6} className="w-56">
              <DropdownLabel>
                {state?.accountLabel || (state?.authorized ? "已授权本机账号" : "未登录工作区")}
              </DropdownLabel>
              <DropdownSeparator />
              <MenuItem
                index={0}
                icon={ArrowLeftRight}
                label="切换工作区 / 账号"
                onSelect={() => configured.length > 1 ? setSwitchOpen(true) : void act("switch-account", configured[0]?.agent ?? preferredSwitchAgent)}
              />
              <MenuItem
                index={1}
                icon={ExternalLink}
                label="打开网页控制台"
                onSelect={() => void act("open-web")}
              />
              <MenuItem
                index={2}
                icon={Wallet}
                label="账户充值"
                disabled={!state?.workspace}
                onSelect={() => void act("recharge")}
              />
              <DropdownSeparator />
              <MenuItem
                index={3}
                icon={RefreshCw}
                label="重新检查助手与账户"
                onSelect={() => void act("refresh")}
              />
              <MenuItem
                index={4}
                icon={RotateCcw}
                label="管理连接与恢复设置"
                onSelect={() => go("settings")}
              />
            </DropdownContent>
          </DropdownMenu>
        </div>

        <nav ref={navRef} aria-label="主导航" className="relative flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto" {...navHover.handlers}>
          <FluidHoverHighlight hover={navHover} className={cn(shape.bg, "z-0")} />
          {pages.map(({ page: value, icon: Icon }, index) => {
            const active = page === value;
            return (
              <div key={value} className="flex flex-col">
                {value === "skills" && (
                  <span className={cn(typeClass("micro"), "mt-3 mb-1 px-2 text-muted-foreground")}>
                    进阶扩展（选配）
                  </span>
                )}
                {value === "settings" && <span className="my-2 h-px bg-border" aria-hidden="true" />}
                <button
                  ref={(el) => navHover.registerItem(index, el)}
                  type="button"
                  aria-current={active ? "page" : undefined}
                  onClick={() => go(value)}
                  className={cn(
                    "relative z-10 flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-left transition-colors duration-80",
                    typeClass("body"),
                    active ? "choice-active" : "choice-idle",
                  )}
                  style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
                >
                  <Icon size={16} strokeWidth={active ? 2 : 1.5} aria-hidden="true" />
                  <span>{t(`nav.${value}`)}</span>
                  {value === "settings" && availableVersion && (
                    <span className="ml-auto size-2 rounded-full bg-primary" aria-hidden="true" />
                  )}
                </button>
              </div>
            );
          })}
        </nav>

        <div className="mt-2 flex shrink-0 flex-col gap-1.5">
          <Elevated offset={2} shadowLevel={1} className="rounded-xl">
            <Card aria-label="账户余额" role="region" className="flex flex-col gap-2 rounded-xl p-3">
              <div className="flex items-center justify-between gap-2">
                <span className={cn(typeClass("caption"), "inline-flex items-center gap-1.5 text-muted-foreground")}>
                  <Wallet size={12} aria-hidden="true" />
                  {separateAccounts ? "当前工作区余额" : "账户余额"}
                </span>
                {state?.balance?.low && (
                  <Badge variant="solid" color="amber" size="compact">
                    偏低
                  </Badge>
                )}
              </div>
              <p className={cn(typeClass("subtitle"), "m-0 tabular-nums text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                {state?.balance?.text ?? (state?.authorized ? "余额暂不可用" : "接上后查看余额")}
              </p>
              {state?.balance?.hint && (
                <small className={cn(typeClass("micro"), state.balance.red ? "text-destructive" : "text-muted-foreground")}>
                  {state.balance.hint}
                </small>
              )}
              <div className="flex items-center gap-1.5 pt-1">
                <Button
                  className="flex-1"
                  variant="tertiary"
                  size="compact"
                  trailingIcon={ArrowUpRight}
                  disabled={busy || unavailable || !state?.workspace}
                  onClick={() => void act("recharge")}
                >
                  去网页充值
                </Button>
                <Tooltip content="刷新余额" side="top">
                  <Button
                    variant="ghost"
                    size="compact"
                    aria-label="刷新余额"
                    disabled={balanceLoading || unavailable}
                    onClick={() => void refreshBalance()}
                  >
                    <RefreshCw size={14} aria-hidden="true" className={balanceLoading ? "animate-spin" : undefined} />
                  </Button>
                </Tooltip>
              </div>
              {balanceError && <small role="status">{balanceError}</small>}
            </Card>
          </Elevated>

          {state?.support && (
            <Button
              variant="ghost"
              size="compact"
              leadingIcon={LifeBuoy}
              className="justify-start"
              disabled={busy || unavailable}
              onClick={() => void act("support")}
            >
              联系客服
            </Button>
          )}
          <CommandPalette
            commands={buildCommands({ state, busy, switching, unavailable, installing, balanceLoading, clientChecking })}
            blocked={modal || !!clientUpdate || !!diagnosticFallback}
            os={state?.os}
            onExecute={executeCommand}
          />
          <button
            type="button"
            disabled={clientChecking || clientUpdating}
            onClick={() => (availableVersion ? openAvailableUpdate() : void checkClientUpdate())}
            title={availableVersion ? `点击更新至 ${availableVersion}` : "点击检查客户端更新"}
            className={cn(
              typeClass("micro"),
              "flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-muted-foreground transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50",
            )}
          >
            <span className="truncate">接上AI {state?.version ?? ""}</span>
            {availableVersion && (
              <Badge variant="solid" color="accent" size="compact">
                有更新
              </Badge>
            )}
          </button>
        </div>
      </aside>

      {/* Main Content */}
      <main className="flex min-w-0 flex-1 flex-col overflow-y-auto px-7 py-6">
        <div className="mx-auto flex w-full max-w-4xl flex-col gap-5">
          <header className="flex flex-wrap items-start justify-between gap-4">
            <div className="min-w-0">
              <h1 className={cn(typeClass("display"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.bold }}>
                {firstSetup ? setupTitle : current.title}
              </h1>
              <p className={cn(typeClass("body"), "mt-1 mb-0 text-muted-foreground")}>{firstSetup ? setupHelp : current.subtitle}</p>
            </div>
            {page === "home" && (
              <div className="flex items-center gap-2">
                {toolUpdatesReady.length > 0 ? (
                  <Tooltip
                    content={
                      (state?.tools ?? [])
                        .filter((t) => t.updateAvailable)
                        .map((t) => `${t.agent === "claude" ? "Claude Code" : "Codex"} → ${formatToolUpdateTarget(t) || "新版"}`)
                        .join(" · ") || "更新已安装的助手"
                    }
                    side="bottom"
                  >
                    <Button
                      variant="tertiary"
                      size="compact"
                      leadingIcon={RefreshCw}
                      disabled={busy || unavailable || installing}
                      onClick={() => void updateAll()}
                    >
                      全部更新
                    </Button>
                  </Tooltip>
                ) : (
                  <Button
                    variant="tertiary"
                    size="compact"
                    loading={!!state?.toolUpdates?.checking}
                    leadingIcon={state?.toolUpdates?.checking ? undefined : RefreshCw}
                    disabled={busy || unavailable || !!state?.toolUpdates?.checking}
                    onClick={() => void checkAll()}
                  >
                    {state?.toolUpdates?.checking ? "正在检查" : "检查更新"}
                  </Button>
                )}
              </div>
            )}
            {(page === "models" || page === "skills" || page === "mcp" || page === "prompts") && (
              <AgentTabs value={panelAgent} busy={busy || catalogLoading} onChange={(a) => void loadPanel(page, a)} />
            )}
          </header>

          {test && page === "home" && (
            <Banner status="warning" contrast="low" size="compact">
              <BannerTitle>测试版，请勿用于正式账户。</BannerTitle>
            </Banner>
          )}
          {availableVersion && dismissedUpdateVersion !== availableVersion && (
            <Banner
              status="info"
              contrast="low"
              size="compact"
              dismissible
              dismissLabel="暂不提醒此版本"
              onDismiss={() => setDismissedUpdateVersion(availableVersion)}
            >
              <BannerTitle>接上AI 有新版本 {availableVersion} 可用</BannerTitle>
              <BannerDescription>
                {availableUpdate?.notes || "包含最新功能与稳定性优化，更新后会自动保留你当前的连接配置。"}
              </BannerDescription>
              <BannerActions>
                <BannerAction
                  variant="primary"
                  disabled={clientChecking || clientUpdating || installing}
                  onClick={openAvailableUpdate}
                >
                  立即更新
                </BannerAction>
              </BannerActions>
            </Banner>
          )}
          {page === "home" && anyConnected && state?.balance?.low && !dismissedLowBalance && (
            <Banner
              status="warning"
              contrast="low"
              size="compact"
              dismissible
              dismissLabel="暂不提醒"
              onDismiss={() => setDismissedLowBalance(true)}
            >
              <BannerTitle>当前账户余额偏低（{state.balance.text}），建议提前充值避免对话中断</BannerTitle>
              <BannerActions>
                <BannerAction
                  variant="secondary"
                  disabled={busy || unavailable || !state.workspace}
                  onClick={() => void act("recharge")}
                >
                  去网页充值
                </BannerAction>
              </BannerActions>
            </Banner>
          )}

          {page === "home" && switchBoth && configured.length === 2 && (
            <Banner status="info" contrast="low" size="compact">
              <BannerTitle>请核对 Claude 的费用归属后，再为 Codex 选择相同工作区。未完成授权的助手保留原配置。</BannerTitle>
              <BannerActions>
                <BannerAction disabled={busy || installing} onClick={() => void act("switch-account", "codex")}>继续授权 Codex</BannerAction>
                <BannerAction onClick={() => setSwitchBoth(false)}>收起</BannerAction>
              </BannerActions>
            </Banner>
          )}
          {page === "home" && separateAccounts && (
            <Banner status="warning" contrast="low" size="compact">
              <BannerTitle>请分别核对两张卡上的费用归属，侧栏只显示当前工作区。</BannerTitle>
              <BannerActions><BannerAction onClick={() => setSwitchOpen(true)}>管理账号</BannerAction></BannerActions>
            </Banner>
          )}
          {/* Status & feedback banners */}
          <div className="flex flex-col gap-2">
            {(error || state?.engineError) && (
              <Banner status="error" contrast="high" size="compact">
                <BannerTitle>{state?.engineError || error}</BannerTitle>
              </Banner>
            )}
            {busy && (
              <Banner status="info" contrast="low" size="compact" icon={Loader2}>
                <BannerTitle>{view?.line || "正在处理，请稍等……"}</BannerTitle>
                {view?.cancellable && (
                  <BannerActions>
                    <BannerAction variant="secondary" disabled={cancelling} onClick={() => void cancelInstall()}>
                      {cancelling ? "正在取消…" : "取消安装"}
                    </BannerAction>
                  </BannerActions>
                )}
              </Banner>
            )}
            {!state && !error && (
              <Banner status="default" contrast="low" size="compact" icon={Loader2}>
                <BannerTitle>正在检测本机助手……</BannerTitle>
              </Banner>
            )}
          </div>

          {page === "home" && (() => {
            const neitherInstalled =
              !!state?.tools?.length &&
              state.tools.every((t) => t.inspected !== false && !t.cliInstalled && !t.guiInstalled);
            return (
              <>
                {anyConnected && !dismissedStarterPrompt && (state?.today?.requests ?? 0) < 5 && (
                  <Banner
                    status="default"
                    contrast="low"
                    size="compact"
                    dismissible
                    dismissLabel="不再提示"
                    onDismiss={() => {
                      setDismissedStarterPrompt(true);
                      try {
                        localStorage.setItem("jieshangai:dismiss-starter-prompt", "1");
                      } catch {
                        /* ignore storage failures */
                      }
                    }}
                  >
                    <BannerTitle>先试一句 · 发送后按用量计费</BannerTitle>
                    <BannerDescription>
                      <span className="select-text">{firstPrompt.trim()}</span>
                    </BannerDescription>
                    <BannerActions>
                      <BannerAction
                        variant="secondary"
                        disabled={busy || unavailable}
                        onClick={() => void copy("copy-first-prompt", "首句提示词")}
                      >
                        <span className="inline-flex items-center gap-1.5">
                          <Copy size={13} aria-hidden="true" />
                          {copied === "首句提示词" ? "已复制，打开助手粘贴发送" : "复制首句提示词"}
                        </span>
                      </BannerAction>
                    </BannerActions>
                  </Banner>
                )}
                <section className="grid grid-cols-1 gap-4 md:grid-cols-2" aria-label="助手">
                  {agents.map((item) => (
                    <AssistantCard
                      key={item.agent}
                      {...item}
                      state={state}
                      busy={busy || !!launching[item.agent]}
                      feedback={switches.forAgent(item.agent)}
                      onRetry={() => switches.retry(item.agent)}
                      unavailable={unavailable}
                      cancelling={cancelling}
                      recommended={neitherInstalled && item.agent === "claude"}
                      demotePrimary={neitherInstalled && item.agent === "codex"}
                      act={(a, agent) => void act(a, agent)}
                      cancelInstall={(agent) => void cancelInstall(agent)}
                      onSwitchTier={(agent, tier) => void switches.run(agent, { kind: "tier", tier })}
                      onSelectModel={(agent, opts) => void switches.run(agent, { kind: "model", ...opts })}
                      onOpenModels={(agent) => {
                        setPanelAgent(agent);
                        go("models");
                      }}
                    />
                  ))}
                </section>
                {anyConnected && (
                  <Elevated offset={2} shadowLevel={1} className="rounded-xl">
                    <Card
                      aria-label="今日用量概览"
                      role="region"
                      className="rounded-xl px-4 py-3"
                    >
                      <div className="flex w-full flex-wrap items-center justify-between gap-3">
                        <div className="flex flex-wrap items-center gap-x-5 gap-y-1.5">
                          <span
                            className={cn(typeClass("caption"), "inline-flex items-center gap-1.5 text-muted-foreground")}
                            style={{ fontVariationSettings: fontWeights.semibold }}
                          >
                            <BarChart3 size={14} aria-hidden="true" />
                            近 24 小时用量
                          </span>
                          <span className={cn(typeClass("caption"), "tabular-nums text-foreground")}>
                            花费{" "}
                            <strong style={{ fontVariationSettings: fontWeights.semibold }}>
                              ¥{state?.today?.costCny ?? "0.00"}
                            </strong>
                          </span>
                          <span className={cn(typeClass("caption"), "tabular-nums text-foreground")}>
                            请求{" "}
                            <strong style={{ fontVariationSettings: fontWeights.semibold }}>
                              {(state?.today?.requests ?? 0).toLocaleString("zh-CN")}
                            </strong>{" "}
                            次
                          </span>
                          <span className={cn(typeClass("caption"), "tabular-nums text-foreground")}>
                            Tokens{" "}
                            <strong style={{ fontVariationSettings: fontWeights.semibold }}>
                              {formatCompactTokens(state?.today?.tokens ?? 0)}
                            </strong>
                          </span>
                        </div>
                        <Button
                          variant="ghost"
                          size="compact"
                          trailingIcon={ChevronRight}
                          onClick={() => go("usage")}
                        >
                          查看全部日志
                        </Button>
                      </div>
                    </Card>
                  </Elevated>
                )}
                {(anyConnected || localAvailable) && state?.workDir && (() => {
                  const fullDir = state.workDir;
                  const shortDir = fullDir.split(/[\\/]/).filter(Boolean).pop() || fullDir;
                  const isDefaultWorkDir = workDirKind(fullDir) === "default";
                  const recents = (state.recentDirs ?? []).filter((d) => d && d !== fullDir);
                  const basenameCounts = new Map<string, number>();
                  for (const dir of [fullDir, ...recents]) {
                    const base = dir.split(/[\\/]/).filter(Boolean).pop() || dir;
                    basenameCounts.set(base, (basenameCounts.get(base) ?? 0) + 1);
                  }
                  const recentLabel = (dir: string) => {
                    const parts = dir.split(/[\\/]/).filter(Boolean);
                    const base = parts[parts.length - 1] || dir;
                    if ((basenameCounts.get(base) ?? 0) > 1 && parts.length >= 2) {
                      return `${parts[parts.length - 2]}/${base}`;
                    }
                    return base;
                  };
                  return (
                    <Elevated offset={2} shadowLevel={1} className="rounded-xl">
                      <Card
                        aria-label="命令行工作目录"
                        role="region"
                        className="rounded-xl px-4 py-3"
                      >
                        <div className="flex w-full flex-wrap items-center justify-between gap-3">
                          <div className="flex min-w-0 flex-1 items-center gap-2.5">
                            <FolderOpen size={15} className="shrink-0 text-primary" aria-hidden="true" />
                            <div className="min-w-0">
                              <div className="flex flex-wrap items-center gap-2">
                                <span
                                  className={cn(typeClass("caption"), "text-muted-foreground")}
                                  style={{ fontVariationSettings: fontWeights.semibold }}
                                >
                                  命令行工作目录
                                </span>
                                <span
                                  className={cn(typeClass("caption"), "truncate text-foreground")}
                                  style={{ fontVariationSettings: fontWeights.semibold }}
                                >
                                  {shortDir}
                                </span>
                                <Badge variant="ghost" color="gray" size="compact">
                                  仅打开命令行时生效
                                </Badge>
                              </div>
                              <p className={cn(typeClass("micro"), "m-0 truncate text-muted-foreground")} title={fullDir}>
                                {fullDir}
                              </p>
                            </div>
                          </div>
                          <div className="flex shrink-0 items-center gap-1.5">
                            {recents.length > 0 && (
                              <DropdownMenu size="compact" disabled={busy || unavailable}>
                                <DropdownTrigger
                                  render={
                                    <Button variant="ghost" size="compact" trailingIcon={ChevronsUpDown}>
                                      最近目录
                                    </Button>
                                  }
                                />
                                <DropdownContent align="end" sideOffset={6} className="w-64">
                                  <DropdownLabel>最近使用过的工作文件夹</DropdownLabel>
                                  <DropdownSeparator />
                                  {recents.map((dir, index) => (
                                    <MenuItem
                                      key={dir}
                                      index={index}
                                      icon={FolderOpen}
                                      label={recentLabel(dir)}
                                      onSelect={() => void selectWorkDir(dir)}
                                    />
                                  ))}
                                  <DropdownSeparator />
                                  <MenuItem
                                    index={recents.length}
                                    icon={RotateCcw}
                                    label="恢复默认工作区"
                                    onSelect={() => void selectWorkDir("")}
                                  />
                                </DropdownContent>
                              </DropdownMenu>
                            )}
                            {!isDefaultWorkDir && (
                              <Button
                                variant="ghost"
                                size="compact"
                                leadingIcon={RotateCcw}
                                disabled={busy || unavailable}
                                onClick={() => void selectWorkDir("")}
                              >
                                恢复默认
                              </Button>
                            )}
                            <Button
                              variant="tertiary"
                              size="compact"
                              leadingIcon={FolderOpen}
                              disabled={busy || unavailable}
                              onClick={() => void act("pick-work-dir")}
                            >
                              选择文件夹
                            </Button>
                          </div>
                        </div>
                      </Card>
                    </Elevated>
                  );
                })()}
              </>
            );
          })()}

          {page === "home" && state?.toolUpdates?.error && (
            <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")} role="status">
              {state.toolUpdates.error}
            </p>
          )}

          <Suspense fallback={<p role="status" className="text-sm text-muted-foreground">正在打开{current.title}…</p>}>
            {page === "usage" && (
              <UsagePage
                usage={state?.usage}
                range={usageRange}
                loading={usageLoading}
                anyConnected={anyConnected}
                onRangeChange={(nextRange) => void loadUsage(nextRange)}
                onRefresh={() => void loadUsage(usageRange)}
                onGoHome={() => go("home")}
              />
            )}
            {page === "models" && (() => {
              const panelStatus = state?.statuses?.find((s) => s.agent === panelAgent);
              return (
                <ModelsPage
                  key={panelAgent}
                  agent={panelAgent}
                  catalog={state?.catalogs?.[panelAgent]}
                  connected={panelAgentConnected}
                  loading={catalogLoading}
                  busy={busy || unavailable}
                  feedback={switches.forAgent(panelAgent)}
                  onRetry={() => switches.retry(panelAgent)}
                  activeTier={panelStatus?.tier}
                  tiers={panelStatus?.tiers}
                  tierLocked={panelStatus?.tierLocked}
                  tierLockReason={panelStatus?.tierLockReason}
                  onRefresh={() => void loadPanel("models", panelAgent)}
                  onGoHome={() => go("home")}
                  onOpenPricing={() => void act("open-pricing")}
                  onSwitchTier={(tier) => void switches.run(panelAgent, { kind: "tier", tier })}
                  onSelectModel={(model, mode) => void switches.run(panelAgent, { kind: "model", model, mode })}
                  onSelectDesktopModel={(model, tier) =>
                    void switches.run(panelAgent, { kind: "model", mode: "desktop", model, tier })
                  }
                />
              );
            })()}
            {page === "skills" && (
              <SkillsPanel
                key={panelAgent}
                agent={panelAgent}
                skills={state?.skills?.[panelAgent] ?? []}
                busy={busy}
                run={runSkill}
                catalog={state?.skillCatalog}
                catalogLoading={skillCatalogLoading}
                catalogError={skillCatalogError}
                connected={anyConnected}
                onRefreshCatalog={() => void loadSkillCatalog(panelAgent)}
                onRecharge={() => void act("recharge")}
                onGoHome={() => go("home")}
              />
            )}
            {page === "mcp" && (
              <McpPanel
                key={panelAgent}
                agent={panelAgent}
                servers={state?.mcp?.[panelAgent] ?? []}
                busy={busy}
                claudeRunning={panelAgent === "claude" && !!state?.statuses?.find((s) => s.agent === "claude")?.running}
                run={runMcp}
              />
            )}
            {page === "prompts" && (
              <PromptsPanel
                key={panelAgent}
                agent={panelAgent}
                prompts={state?.prompts?.[panelAgent] ?? []}
                busy={busy}
                run={runPrompt}
              />
            )}
            {page === "settings" && (
              <SettingsPage
                mode={mode}
                setMode={setMode}
                state={state}
                availableVersion={availableVersion}
                clientChecking={clientChecking}
                clientUpdating={clientUpdating}
                installing={installing}
                disabled={busy || unavailable}
                reportCopied={copied === "诊断信息"}
                onClientUpdate={() => void checkClientUpdate()}
                onToolUpdates={() => void act("check-updates")}
                onCopyReport={() => void copy("copy-report", "诊断信息")}
                onRestore={(agent) => void act("restore", agent)}
                onSignOut={() => void act("sign-out")}
              />
            )}
          </Suspense>
        </div>
      </main>
      {testTarget && (
        <TestMessageDialog
          agent={testTarget.agent}
          state={state}
          identity={testTarget.identity}
          disabled={busy || unavailable || switching}
          onClose={() => setTestTarget(undefined)}
          onSend={() => {
            setTestTarget(undefined);
            if (testMessageIdentity(stateRef.current, testTarget.agent) === testTarget.identity) {
              void runAction("test-chat", testTarget.agent);
            }
          }}
        />
      )}

      {toastMessage && (
        <div className="desktop-toast fixed right-5 bottom-5 z-40 w-[min(26rem,calc(100vw-2.5rem))]">
          <Banner
            open
            status={launchFeedback?.error ? "error" : launchFeedback ? "info" : diagnosticCopied ? "success" : view?.noticeTone ?? "success"}
            icon={launchFeedback && !launchFeedback.error ? Loader2 : undefined}
            contrast="high"
            size="compact"
            dismissible={!launchFeedback || !!launchFeedback.error}
            dismissLabel="关闭提示"
            onDismiss={() => {
              if (!launchFeedback && diagnosticCopied) setCopied("");
              else { setLaunchFeedback(undefined); setGoneNotice(noticeKey); }
            }}
          >
            <BannerTitle>{toastMessage}</BannerTitle>
            {launchFeedback?.error && (
              <BannerActions>
                <BannerAction onClick={() => void act(launchFeedback.action, launchFeedback.agent)} disabled={busy || unavailable}>重试</BannerAction>
              </BannerActions>
            )}
          </Banner>
        </div>
      )}
      <Dialog open={!!diagnosticFallback} onOpenChange={(open) => { if (!open) setDiagnosticFallback(""); }}>
        <DialogContent size="lg">
          <DialogTitle>脱敏诊断信息</DialogTitle>
          <DialogDescription>无法访问剪贴板，请选中下方内容并手动复制。</DialogDescription>
          <Textarea aria-label="脱敏诊断 JSON" readOnly rows={12} value={diagnosticFallback} />
        </DialogContent>
      </Dialog>
      <Dialog open={switchOpen} onOpenChange={setSwitchOpen}>
        <DialogContent size="sm">
          <DialogTitle>选择要切换的助手</DialogTitle>
          <DialogDescription>通过网页授权后只更改所选助手，另一个仍使用原来的账户和余额。请在网页确认费用归属。</DialogDescription>
          {configured.map(s => (
            <Button key={s.agent} variant="secondary" disabled={busy || installing || !!launching[s.agent]} onClick={() => {
              setSwitchOpen(false);
              void act("switch-account", s.agent);
            }}>切换 {s.name} · {[s.workspaceLabel, s.accountLabel].filter(Boolean).join(" · ") || "费用归属待确认"}</Button>
          ))}
          <Button variant="tertiary" disabled={busy || installing || !!launching.claude || !!launching.codex} onClick={() => {
            setSwitchOpen(false);
            setSwitchBoth(true);
            void act("switch-account", "claude");
          }}>依次切换两个助手（先授权 Claude）</Button>
        </DialogContent>
      </Dialog>
      <OperationDialog
        open={modal}
        view={view}
        state={state}
        busy={busy}
        copied={copied}
        onDismiss={dismissDialog}
        onCopy={(a, label) => void copy(a, label)}
        onAct={(a, agent, confirm) => void act(a, agent, confirm)}
      />
      <ClientUpdateDialog
        update={clientUpdate}
        updating={clientUpdating}
        progress={updateProgress}
        onClose={closeClientUpdate}
        onInstall={() => void installClientUpdate()}
      />
    </div>
  );
}

export default function App() {
  return (
    <FluidProvider>
      <TooltipProvider>
        <DesktopShell />
      </TooltipProvider>
    </FluidProvider>
  );
}
