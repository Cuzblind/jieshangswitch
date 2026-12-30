import { lazy, Suspense, useEffect, useRef, useState } from "react";
import type { PromptDrafts } from "@/components/PromptsPanel";
import firstPrompt from "@/first-prompt.txt?raw";
import { TestMessageDialog, testMessageIdentity } from "@/components/TestMessageDialog";
import "@/i18n";
import {
  ArrowLeftRight,
  ArrowUpRight,
  BarChart3,
  BookOpen,
  Building2,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  ChevronsUpDown,
  Copy,
  Cpu,
  ExternalLink,
  FileText,
  House,
  Info,
  LifeBuoy,
  Loader2,
  LogOut,
  Plug,
  RefreshCw,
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
import { AssistantCard, AssistantDetail, PayerPill, TierSelector, deriveAssistant, shortName, tierHint, tierLabel, type DetailTab, type StatusKind } from "@/components/AssistantCard";
import { SetupWizard } from "@/components/SetupWizard";
import { versionNotice } from "@/lib/tool-versions";
import { useClientUpdateCheck } from "@/hooks/use-client-update-check";
import { batchUpdates, needsDesktopReview, needsSetupRecheck } from "@/lib/install-feedback";
import { defaultTrayPrefs, focusMainWindow, getTrayPrefs, onTrayLaunch, setTrayPrefs, systemNotify, type TrayPrefs } from "@/lib/tray";
import { CommandPalette } from "@/components/CommandPalette";
import { OperationDialog, ClientUpdateDialog } from "@/components/Dialogs";
import { BrandIcon } from "@/components/BrandIcon";
import { switchPending, useAssistantSwitches } from "@/hooks/use-assistant-switches";
import { useFluidHover } from "@/hooks/use-fluid-hover";
import { Elevated } from "@/lib/elevated";
import { FluidProvider } from "@/lib/fluid-provider";
import { fontWeights } from "@/lib/font-weight";
import { useTheme } from "@/lib/theme";
import { useShape } from "@/lib/shape-context";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import { buildCommands, type CommandIntent, type Page } from "@/lib/command-palette";
import { buildDiagnosticJsonBundle } from "@/lib/diagnostics";
import {
  desktopAction,
  hasLocalConnection,
  desktopCatalog,
  desktopMcpAction,
  desktopMcpDetail,
  desktopSetWorkDir,
  desktopSkillAction,
  desktopSkillsCatalog,
  desktopPromptAction,
  desktopState,
  desktopUsage,
  desktopWalletIdentity,
  onDesktopState,
  applyAppUpdate,
  cancelAppUpdate,
  onAppUpdateProgress,
  type Action,
  type UpdateMode,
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
  { page: "home", icon: House, title: "首页", subtitle: "本机配置会保留。更换档位会改变之后的价格。" },
  { page: "usage", icon: BarChart3, title: "用量与花费", subtitle: "查看真实花费金额、每次请求明细，需要时再看 Token 和分析。" },
  { page: "models", icon: Cpu, title: "助手详情", subtitle: "模型与价格、版本与组件、连接与排障。" },
  { page: "skills", icon: BookOpen, title: "Skills", subtitle: "给助手装上专门的本领，比如写论文、做表格、查文献。" },
  { page: "mcp", icon: Plug, title: "MCP 服务", subtitle: "让助手连接文件、数据库、浏览器等外部工具。" },
  { page: "prompts", icon: FileText, title: "提示词", subtitle: "为助手准备常用的规则，启用后新开的会话会按它工作。" },
  { page: "settings", icon: Settings, title: "设置", subtitle: "外观、更新、通知、诊断和恢复。" },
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
            {shortName(item.agent)}
          </button>
        );
      })}
    </div>
  );
}

const message = (err: unknown, fallback: string) => (typeof err === "string" ? err : fallback);

function skillCatalogKey(state: DesktopState | undefined, agent: Agent) {
  return JSON.stringify([agent, state?.connectionEpoch, desktopWalletIdentity(state),
    state?.statuses.map(s => [s.agent, s.state === "ok", s.workspaceLabel, s.accountLabel])]);
}

function DesktopShell() {
  const { mode, setMode } = useTheme();
  const lastFocusRefreshRef = useRef(0);
  const lastUsageWalletRef = useRef("");
  const lastCatalogKeyRef = useRef("");
  const lastSkillCatalogWalletRef = useRef("");
  const usageRequestRef = useRef(0);
  const catalogRequestRef = useRef(0);
  const skillCatalogRequestRef = useRef(0);
  const panelRequestRef = useRef(0);
  const promptDrafts = useRef<PromptDrafts>({});

  const [state, setState] = useState<DesktopState>();
  const stateRef = useRef(state);
  stateRef.current = state;
  const [page, setPage] = useState<Page>("home");
  const [detailTab, setDetailTab] = useState<DetailTab>("models");
  // A reminder the user picked from the folded list, and what was on top then.
  // A more serious reminder arriving later takes the top again.
  const [alertFocus, setAlertFocus] = useState<{ id: string; top: string }>({ id: "", top: "" });
  const [scrollToModels, setScrollToModels] = useState(false);
  const [diagnosticsOpen, setDiagnosticsOpen] = useState(false);
  const [starterEligible, setStarterEligible] = useState(false);
  // The first-run wizard's picks: the assistant being set up now, and the one to offer next.
  const [setupFirst, setSetupFirst] = useState<Agent>();
  const [setupNext, setSetupNext] = useState<Agent>();
  const [awaitingLogin, setAwaitingLogin] = useState(false);
  const [trayPrefs, setTrayPrefsState] = useState<TrayPrefs>(defaultTrayPrefs);
  const [trayAvailable, setTrayAvailable] = useState(false);
  const [lastAgent, setLastAgent] = useState<Agent | undefined>(() => {
    try {
      const saved = localStorage.getItem("jieshangai:last-agent");
      return saved === "claude" || saved === "codex" ? saved : undefined;
    } catch {
      return undefined;
    }
  });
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
  // Switching both assistants' accounts: Claude first, then Codex. "before" is
  // Claude's payer when it started, so the next step waits for a real change.
  const [switchBoth, setSwitchBoth] = useState<{ before: string; confirmed: boolean }>();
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
  const { check: checkAppUpdate, available: availableUpdate } = useClientUpdateCheck();
  const availableVersion = availableUpdate ? availableUpdate.version || "新版本" : "";
  const [clientChecking, setClientChecking] = useState(false);
  const [clientUpdating, setClientUpdating] = useState(false);
  const [updateProgress, setUpdateProgress] = useState("");
  // "稍后提醒" for the balance: per wallet and severity, for 24 hours.
  const [balanceSnooze, setBalanceSnooze] = useState<{ key: string; until: number }>(() => {
    try {
      return JSON.parse(localStorage.getItem("jieshangai:balance-snooze") || "") as { key: string; until: number };
    } catch {
      return { key: "", until: 0 };
    }
  });
  const [dismissedStarterPrompt, setDismissedStarterPrompt] = useState(() => {
    try {
      return localStorage.getItem("jieshangai:dismiss-starter-prompt") === "1";
    } catch {
      return false;
    }
  });

  // An empty reply (never expected from the engine) must not blank the window.
  const applyState = (next: DesktopState | undefined) =>
    setState((previous) =>
      !next ? previous : !previous || (next.revision ?? 0) >= (previous.revision ?? 0) ? next : previous,
    );

  useEffect(() => {
    let active = true;
    let dispose: (() => void) | undefined;
    const sixHours = 6 * 60 * 60 * 1000;
    let autoUpdate: number;
    const checkTools = () => {
      if (!active) return;
      try {
        const last = Number(localStorage.getItem("jieshangai:tool-update-check") || 0);
        const elapsed = Date.now() - last;
        if (last > 0 && elapsed >= 0 && elapsed < sixHours) {
          autoUpdate = window.setTimeout(checkTools, sixHours - elapsed);
          return;
        }
      } catch {
        /* Storage can be disabled; the manual check still works. */
      }
      autoUpdate = window.setTimeout(checkTools, sixHours);
      void desktopAction("check-updates")
        .then((next) => {
          if (active) applyState(next);
        })
        .catch(() => {});
    };
    autoUpdate = window.setTimeout(checkTools, 3000);
    let lastRuntimeCheck = 0;
    const onReturn = () => {
      if (Date.now() - lastRuntimeCheck < 5000 || !stateRef.current?.tools?.some(t =>
        t.guiInstalled || needsDesktopReview(t))) return;
      lastRuntimeCheck = Date.now();
      void desktopAction("check-updates", undefined, false, "runtime")
        .then(next => { if (active) applyState(next); })
        .catch(() => {});
    };
    window.addEventListener("focus", onReturn);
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
        if (active) setError("没能连接客户端服务。请在菜单栏（Windows 在右下角托盘）选择「完全退出接上AI」，再重新打开。");
      });
    return () => {
      active = false;
      window.clearTimeout(autoUpdate);
      window.removeEventListener("focus", onReturn);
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

  const busy = pending || !!state?.view.busy || clientUpdating;
  const unavailable = state?.engineReady === false || !!state?.engineError;
  const switches = useAssistantSwitches(state, busy || unavailable, applyState);
  const switching = switches.switching;
  const installing = !!state?.installTasks?.some((task) => task.busy);

  // Tray: read preferences once, and let the tray menu open an assistant.
  const trayLaunchRef = useRef<(agent: Agent) => void>(() => {});
  useEffect(() => {
    let live = true;
    let dispose: (() => void) | undefined;
    void getTrayPrefs().then(({ available, ...prefs }) => {
      if (!live) return;
      setTrayPrefsState(prefs);
      setTrayAvailable(available);
    });
    void onTrayLaunch((agent) => trayLaunchRef.current(agent))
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
  async function updateTrayPrefs(next: TrayPrefs) {
    const previous = trayPrefs;
    setTrayPrefsState(next);
    try {
      const { available, ...saved } = await setTrayPrefs(next);
      setTrayPrefsState(saved);
      setTrayAvailable(available);
    } catch (err) {
      setTrayPrefsState(previous);
      setError(message(err, "没能保存后台运行设置，请再试一次。"));
    }
  }
  // While the window is hidden in the tray, keep the wallet fresh so a low
  // balance can still be reported. Twice an hour is enough.
  useEffect(() => {
    if (!trayPrefs.closeToTray || !trayPrefs.notify) return;
    const timer = window.setInterval(() => {
      if (document.hidden && stateRef.current?.authorized) void refreshBalance(false);
    }, 30 * 60 * 1000);
    return () => window.clearInterval(timer);
  }, [trayPrefs.closeToTray, trayPrefs.notify]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (state?.authorized || state?.view.screen === "connecting" || installing) setAwaitingLogin(false);
  }, [state?.authorized, state?.view.screen, installing]);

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

  // The six-hour check counts only once it finished cleanly; a failed one retries next launch.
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
        const local = await desktopSkillAction("skills-list", agent);
        if (panelRequest !== panelRequestRef.current || pageRef.current !== next) return;
        // A slow local list must not replace a newer remote catalog.
        setState(prev => prev && (prev.revision ?? 0) <= (local.revision ?? 0)
          ? { ...prev, skills: local.skills, skillsUnavailable: local.skillsUnavailable } : prev);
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
    if (next !== "settings") setDiagnosticsOpen(false);
    setLaunchFeedback(undefined);
    ++panelRequestRef.current;
    if (next === "usage") lastUsageWalletRef.current = "";
    if (next === "models") lastCatalogKeyRef.current = "";
    if (next !== "skills") lastSkillCatalogWalletRef.current = "";
    setPage(next);
    setError("");
    if (!["home", "settings", "usage", "models"].includes(next)) void loadPanel(next, panelAgent);
  }
  async function loadSkillCatalog(agent: Agent) {
    const connectedNow = !!stateRef.current?.statuses?.some((s) => s.state === "ok");
    if (!connectedNow) {
      setSkillCatalogError("");
      return;
    }
    const walletKey = skillCatalogKey(stateRef.current, agent);
    const request = ++skillCatalogRequestRef.current;
    lastSkillCatalogWalletRef.current = walletKey;
    setSkillCatalogLoading(true);
    setSkillCatalogError("");
    try {
      const updated = await desktopSkillsCatalog(agent);
      if (request !== skillCatalogRequestRef.current || walletKey !== skillCatalogKey(stateRef.current, agent)) return;
      applyState(updated);
    } catch (err) {
      if (request !== skillCatalogRequestRef.current || walletKey !== skillCatalogKey(stateRef.current, agent)) return;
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
  // A tray launch runs only when the home page would allow it. Otherwise, or
  // when the engine needs a confirmation or reports an error, the window comes
  // back so the user can see why.
  trayLaunchRef.current = (agent) => {
    const s = stateRef.current?.statuses?.find(x => x.agent === agent);
    const tool = stateRef.current?.tools?.find(t => t.agent === agent);
    const catalog = stateRef.current?.catalogs?.[agent];
    const feedback = switches.forAgent(agent);
    const launchable = !busy && !unavailable && !launching[agent] && !!s && (s.state === "ok" || hasLocalConnection(s)) &&
      !!tool?.guiInstalled && tool.guiInstall?.status !== "running" && !switchPending(feedback) &&
      !(feedback && feedback.phase !== "done" && (feedback.operation === "check-tier" || feedback.operation === "sync-catalog")) &&
      !(agent === "claude" && catalog && !catalog.desktop_model) && !catalog?.needs_replacement;
    if (!launchable) {
      void focusMainWindow();
      go("home");
      return;
    }
    void runAction("launch-gui", agent).then((next) => {
      if (!next || !["home", "working", "connecting"].includes(next.view.screen)) void focusMainWindow();
    });
  };
  async function act(action: Action, agent?: Agent, confirm = false, mode?: UpdateMode) {
    // Signing out or restoring both assistants ends any half-finished first run.
    if (action === "sign-out" || (action === "restore" && !agent)) {
      setSetupFirst(undefined);
      setSetupNext(undefined);
    }
    if (busy || unavailable) return;
    if (agent && launching[agent]) return;
    if (action === "resume-write") {
      return runAction(action, agent, true, undefined, state?.view.resumeId);
    }
    if (action === "test-chat") {
      if (agent) setTestTarget({ agent, identity: testMessageIdentity(stateRef.current, agent) });
      return;
    }
    return runAction(action, agent, confirm, mode);
  }
  async function runAction(action: Action, agent?: Agent, confirm = false, mode?: UpdateMode, approval?: string): Promise<DesktopState | undefined> {
    const launch = agent && (action === "launch" || action === "launch-gui")
      ? { action, agent } as const : undefined;
    setLaunchFeedback(launch);
    const background = ["refresh", "install-suite", "update-tool", "check-updates"].includes(action);
    if (launch) {
      setLaunching(prev => ({ ...prev, [launch.agent]: true }));
      setLastAgent(launch.agent);
      try {
        localStorage.setItem("jieshangai:last-agent", launch.agent);
      } catch {
        /* ignore storage failures */
      }
    }
    else if (!background) setPending(true);
    setDismissedView(action === "refresh" ? viewKey : "");
    setError("");
    try {
      const next = approval ? await desktopAction(action, agent, confirm, mode, approval)
        : mode ? await desktopAction(action, agent, confirm, mode) : await desktopAction(action, agent, confirm);
      applyState(next);
      if (action === "launch-gui" && agent === "claude") switches.finishDesktopSync(next);
      setLaunchFeedback(prev => prev === launch ? undefined : prev);
      setNoticeSeq((n) => n + 1);
      return next;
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
  const { items: toolUpdatesReady, label: batchLabel } = batchUpdates(state?.tools);
  async function checkAll() {
    void checkAppUpdate()
      .then((update) => {
        if (update.available) setClientUpdate(update);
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
    for (const { agent, mode } of toolUpdatesReady) await act("update-tool", agent, false, mode);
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
      case "page": return intent.page === "models" ? openDetail(panelAgent, "models") : go(intent.page);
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
  // A switch notice is hidden only while a component shows it as switch feedback;
  // a direct sync retry has no such component, so its result stays visible.
  const switchShown = !!view?.switchStatus && (view.agent === "claude" || view.agent === "codex"
    ? !!switches.forAgent(view.agent)
    : !!(switches.forAgent("claude") || switches.forAgent("codex")));
  const notice = !switchShown && view?.notice && goneNotice !== noticeKey ? view.notice : "";
  const copiedToast = copied === "脱敏诊断信息" ? "已复制脱敏诊断信息" : copied === "诊断信息" ? "已复制问题报告，可以发给客服" : "";
  const diagnosticCopied = !!copiedToast;
  const toastMessage = launchFeedback?.error || (launchFeedback && "正在打开助手…") || copiedToast || notice;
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
  const wizard = firstSetup && !state?.installTasks?.length && state?.view.screen !== "connecting";
  const claudeConnected = !!state?.statuses?.some((s) => s.agent === "claude" && s.state === "ok");
  const codexConnected = !!state?.statuses?.some((s) => s.agent === "codex" && s.state === "ok");
  const preferredSwitchAgent: Agent | undefined = codexConnected && !claudeConnected ? "codex" : undefined;
  const panelAgentConnected = !!state?.statuses?.some((s) => s.agent === panelAgent && s.state === "ok");
  const workspaceLabel = state?.workspace?.label || (state?.authorized || configured.length ? "账户待确认" : "未登录");
  const separateAccounts = configured.length > 1 && configured.some(s =>
    (!!s.workspaceLabel && s.workspaceLabel !== state?.workspace?.label) ||
    (!!s.accountLabel && s.accountLabel !== state?.accountLabel));
  const walletIdentity = desktopWalletIdentity(state);
  useEffect(() => setBalanceError(""), [walletIdentity]);
  // The first-run picks end only when the user ends them (back, install only,
  // "以后再说", sign out, restore): a slow browser login passes through states
  // with no authorization yet, which must not look like a sign-out.
  // Two payers with the same workspace name are told apart by the account.
  const payerNames = configured.map(s => s.workspaceLabel || s.accountLabel || "");
  const payerDetail = separateAccounts && new Set(payerNames).size < payerNames.length;
  const isTeamWorkspace = state?.workspace?.kind === "team";
  const WorkspaceIcon = isTeamWorkspace ? Building2 : User;

  // When a deep-link or account switch changes the active wallet while the user is on Usage or Models,
  // automatically reload that page's server data so stale wallet numbers never linger.
  useEffect(() => {
    if (page !== "usage" || !anyConnected || busy || unavailable) return;
    if (lastUsageWalletRef.current === walletIdentity) return;
    void loadUsage(usageRange);
  }, [page, anyConnected, walletIdentity, usageRange, busy, unavailable]); // eslint-disable-line react-hooks/exhaustive-deps

  // The model list loads only on the 模型与价格 tab, not for versions or connection.
  useEffect(() => {
    if (page !== "models" || detailTab !== "models" || !panelAgentConnected || busy || unavailable) return;
    const key = `${walletIdentity}|${panelAgent}`;
    if (lastCatalogKeyRef.current === key) return;
    void loadPanel("models", panelAgent);
  }, [page, detailTab, panelAgent, panelAgentConnected, walletIdentity, busy, unavailable]); // eslint-disable-line react-hooks/exhaustive-deps

  const skillKey = skillCatalogKey(state, panelAgent);
  const skillCatalog = state?.skillCatalog?.agent === panelAgent ? state.skillCatalog : undefined;
  useEffect(() => {
    if (page !== "skills" || !anyConnected) {
      lastSkillCatalogWalletRef.current = "";
      ++skillCatalogRequestRef.current;
      setSkillCatalogLoading(false);
      setSkillCatalogError("");
      return;
    }
    if (busy || unavailable || lastSkillCatalogWalletRef.current === skillKey) return;
    void loadSkillCatalog(panelAgent);
  }, [page, panelAgent, anyConnected, skillKey, busy, unavailable]); // eslint-disable-line react-hooks/exhaustive-deps

  const openDetail = (agent: Agent, tab: DetailTab, focusList = false) => {
    setPanelAgent(agent);
    setDetailTab(tab);
    setScrollToModels(focusList);
    go("models");
  };
  // "更换模型" for Codex lands on the model list itself.
  useEffect(() => {
    if (!scrollToModels || page !== "models" || detailTab !== "models") return;
    const timer = window.setTimeout(() => {
      document.getElementById("model-list")?.scrollIntoView?.({ block: "start" });
      setScrollToModels(false);
    }, 60);
    return () => window.clearTimeout(timer);
  }, [scrollToModels, page, detailTab]);
  function openDiagnostics() {
    setDiagnosticsOpen(true);
    go("settings");
    window.setTimeout(() => document.getElementById("diagnostics")?.scrollIntoView?.({ block: "start" }), 60);
  }
  const assistantProps = (item: (typeof agents)[number]) => ({
    ...item,
    state,
    busy: busy || !!launching[item.agent],
    feedback: switches.forAgent(item.agent),
    onRetry: () => switches.retry(item.agent),
    unavailable,
    cancelling,
    act: (a: Action, agent?: Agent, mode?: UpdateMode) => void act(a, agent, false, mode),
    cancelInstall: (agent?: Agent) => void cancelInstall(agent),
    onSelectModel: (agent: Agent, opts: { model?: string; mode?: "native" | "cn" | "desktop"; tier?: string }) =>
      void switches.run(agent, { kind: "model", ...opts }),
    onOpenModels: (agent: Agent) => openDetail(agent, "models", true),
    onOpenDetail: openDetail,
    onCopyReport: () => void copy("copy-report", "诊断信息"),
    onOpenDiagnostics: openDiagnostics,
  });

  // One status derivation per assistant, shared by the headline, the rows,
  // the one solid button and the reminders, so they never disagree.
  const rows = state ? agents.map(item => ({ agent: item.agent, d: deriveAssistant(assistantProps(item)) })) : [];
  const kindOf = (agent: Agent) => rows.find(r => r.agent === agent)?.d.status.kind;
  const namesOf = (kinds: StatusKind[]) => rows.filter(r => kinds.includes(r.d.status.kind)).map(r => shortName(r.agent));
  const rowNeedsUser = rows.some(r => r.d.status.kind === "action" || r.d.status.kind === "blocked");
  const blockedRow = rows.find(r => r.d.status.kind === "blocked")?.agent;

  // Who pays with the wallet shown on Home. Two assistants can pay separately.
  const walletLabel = state?.workspace?.label;
  const walletPayers = configured.filter(s => !separateAccounts ||
    (s.workspaceLabel === walletLabel && (!s.accountLabel || !state?.accountLabel || s.accountLabel === state.accountLabel)));
  const walletName = walletLabel
    ? separateAccounts && walletPayers.length ? `${walletPayers.map(s => shortName(s.agent)).join("、")} 的${walletLabel}` : walletLabel
    : "当前账户";
  const rechargeLabel = separateAccounts && walletLabel ? `去${walletLabel}充值` : "去网页充值";
  const balanceAmount = state?.balance?.text?.match(/¥\s?[\d,]+(?:\.\d+)?/)?.[0];

  // Balance severity: "out" (used up or in debt) blocks messages, "low" does not.
  const balanceSeverity: "" | "low" | "out" = !anyConnected || !state?.balance?.low ? "" : state.balance.red ? "out" : "low";
  const balanceKey = `${walletIdentity}|${balanceSeverity}`;
  const balanceSnoozed = balanceSnooze.key === balanceKey && balanceSnooze.until > Date.now();
  function snoozeBalance() {
    const next = { key: balanceKey, until: Date.now() + 24 * 60 * 60 * 1000 };
    setBalanceSnooze(next);
    try {
      localStorage.setItem("jieshangai:balance-snooze", JSON.stringify(next));
    } catch {
      /* The reminder then returns next launch. */
    }
  }

  // Background reminders: when the window is away (hidden in the tray or behind
  // other windows), report what would stop the next message: who, and what to
  // do next. Each assistant, wallet and problem is reported when it appears or
  // gets worse; a problem that went away and came back is reported again.
  const brokenStates = (state?.statuses ?? [])
    .filter(s => s.configured && ["expired", "broken", "conflict", "withdrawn", "stopped", "disabled"].includes(s.state))
    .map(s => `${s.agent}:${s.state}`);
  const versionNotices = (state?.tools ?? []).flatMap(tool => {
    const notice = versionNotice(tool, state?.catalogs?.[tool.agent]);
    return notice ? [notice] : [];
  });
  const outdated = versionNotices.map(n => n.title);
  const remindedRef = useRef<{ wallet: string; balance: "" | "low" | "out"; broken: string[]; outdated: string[] }>({ wallet: "", balance: "", broken: [], outdated: [] });
  useEffect(() => {
    const away = typeof document !== "undefined" && (document.hidden || !document.hasFocus());
    const seen = remindedRef.current;
    const rank = { "": 0, low: 1, out: 2 };
    if (away && trayPrefs.notify) {
      const before = seen.wallet === walletIdentity ? rank[seen.balance] : 0;
      if (rank[balanceSeverity] > before) {
        if (balanceSeverity === "out") void systemNotify("余额已用完", `${walletName}的余额已用完，充值后才能继续发消息。打开接上AI 可以去充值。`);
        else void systemNotify("余额快用完了", `${walletName}${balanceAmount ? `还剩 ${balanceAmount}` : "余额偏低"}，建议提前充值，避免对话中断。`);
      }
      for (const entry of brokenStates.filter(e => !seen.broken.includes(e))) {
        const [agent, problem] = entry.split(":") as [Agent, string];
        const name = shortName(agent);
        if (problem === "expired") void systemNotify(`${name} 需要重新登录`, `打开接上AI，点 ${name} 旁的「重新登录」。`);
        else if (problem === "withdrawn") void systemNotify(`${name} 的账户权限有变化`, `打开接上AI，点 ${name} 旁的「重新检查权限」。`);
        else if (problem === "stopped" || problem === "disabled") void systemNotify(`${name} 暂时用不了`, `这台设备的连接已停用，打开接上AI 查看账户。`);
        else void systemNotify(`${name} 需要修复`, `打开接上AI，点 ${name} 旁的「一键修复」。`);
      }
      for (const { title, body } of versionNotices) {
        if (!seen.outdated.includes(title)) void systemNotify(title, body);
      }
    }
    remindedRef.current = { wallet: walletIdentity, balance: balanceSeverity, broken: brokenStates, outdated };
  }, [walletIdentity, balanceSeverity, brokenStates.join(), outdated.join(), trayPrefs.notify]); // eslint-disable-line react-hooks/exhaustive-deps

  // First-run tip: once, right after the first successful connection.
  const sawStateRef = useRef<boolean | null>(null);
  useEffect(() => {
    if (!state) return;
    const before = sawStateRef.current;
    sawStateRef.current = anyConnected;
    if (before === false && anyConnected) {
      try {
        if (localStorage.getItem("jieshangai:starter-shown") === "1") return;
        localStorage.setItem("jieshangai:starter-shown", "1");
      } catch {
        /* Show it anyway this session. */
      }
      setStarterEligible(true);
    }
  }, [!!state, anyConnected]); // eslint-disable-line react-hooks/exhaustive-deps

  const neitherInstalled =
    !!state?.tools?.length && state.tools.every((t) => t.inspected !== false && !t.cliProbeFailed && !t.cliInstalled && !t.guiInstalled &&
      (!t.guiAvailable || (t.guiInspected !== false && !t.guiProbeFailed)));
  // One row owns the page's solid button: an assistant that needs the user
  // first, otherwise the one opened last, otherwise the first one to set up.
  const actionRow = rows.find(r => r.d.status.kind === "blocked")?.agent ?? rows.find(r => r.d.status.kind === "action")?.agent;
  const launchableRows = rows.filter(r => ["ready", "advisory", "local"].includes(r.d.status.kind)).map(r => r.agent);
  const emphasized: Agent | undefined = actionRow ??
    (lastAgent && launchableRows.includes(lastAgent) ? lastAgent : launchableRows[0]) ??
    rows[0]?.agent;

  // Home reminders. Only the first is shown in full; the rest fold into one line.
  type HomeAlert = { id: string; label: string; status: "info" | "warning" | "error" | "default"; node: React.ReactNode };
  const homeAlerts: HomeAlert[] = [];
  const claudePayer = () => {
    const claude = state?.statuses?.find(s => s.agent === "claude");
    return [claude?.workspaceLabel, claude?.accountLabel].filter(Boolean).join(" · ");
  };
  if (switchBoth) {
    const now = claudePayer();
    const changed = !!now && now !== switchBoth.before;
    homeAlerts.push({ id: "switch-both", label: "切换两个助手的账号", status: "info", node: changed || switchBoth.confirmed ? (
      <>
        <BannerTitle>Claude 已改为由 {now || "新账户"} 付费。继续为 Codex 选择同一个账户？</BannerTitle>
        <BannerDescription>没有完成授权的助手会保留原来的付费账户。</BannerDescription>
        <BannerActions>
          <BannerAction variant="primary" disabled={busy || installing} onClick={() => { setSwitchBoth(undefined); void act("switch-account", "codex"); }}>继续授权 Codex</BannerAction>
          <BannerAction onClick={() => setSwitchBoth(undefined)}>结束切换</BannerAction>
        </BannerActions>
      </>
    ) : (
      <>
        <BannerTitle>请在网页完成 Claude 的授权，确认由谁付费</BannerTitle>
        <BannerDescription>完成后这里会提示继续授权 Codex。如果两个账户名字相同、这里看不出变化，可以点「我已完成」。</BannerDescription>
        <BannerActions>
          <BannerAction variant="secondary" disabled={busy || installing} onClick={() => void act("switch-account", "claude")}>重新打开网页</BannerAction>
          <BannerAction onClick={() => setSwitchBoth({ ...switchBoth, confirmed: true })}>我已完成</BannerAction>
          <BannerAction onClick={() => setSwitchBoth(undefined)}>结束切换</BannerAction>
        </BannerActions>
      </>
    ) });
  }
  if (balanceSeverity === "out" && !balanceSnoozed) {
    homeAlerts.push({ id: "balance-out", label: "余额已用完", status: "error", node: (
      <>
        <BannerTitle>{state?.balance?.text?.startsWith("欠") ? `${walletName}${state.balance.text}` : `${walletName}的余额已用完`}，充值后才能继续发消息</BannerTitle>
        <BannerActions>
          <BannerAction variant={blockedRow ? "secondary" : "primary"} disabled={busy || unavailable || !state?.workspace} onClick={() => void act("recharge")}>{rechargeLabel}</BannerAction>
          <BannerAction onClick={snoozeBalance}>稍后提醒</BannerAction>
        </BannerActions>
      </>
    ) });
  }
  // First run: the picked assistants' progress stays on top until done.
  const picked = [setupFirst, setupNext].filter((a): a is Agent => !!a);
  const firstReady = !!setupFirst && ["ready", "advisory"].includes(kindOf(setupFirst) ?? "");
  const nextPending = !!setupNext && !configured.some(s => s.agent === setupNext);
  const nextNeedsRecheck = needsSetupRecheck(state?.tools?.find(t => t.agent === setupNext));
  if (picked.length && !(firstReady && !nextPending)) {
    const endSetup = () => { setSetupFirst(undefined); setSetupNext(undefined); };
    homeAlerts.push({ id: "setup-progress", label: "正在装好助手", status: "info", node: (
      <>
        <BannerTitle>{firstReady && setupNext ? `${shortName(setupFirst!)} 已接好，可以先打开` : "正在帮你装好助手"}</BannerTitle>
        <BannerDescription>
          <span className="flex flex-col gap-0.5">
            {picked.map(agent => (
              <span key={agent}><strong>{shortName(agent)}</strong>　{rows.find(r => r.agent === agent)?.d.status.text ?? "等待接入"}</span>
            ))}
          </span>
        </BannerDescription>
        <BannerActions>
          {firstReady && setupNext && nextPending && state?.authorized && (nextNeedsRecheck ? (
            <BannerAction variant="primary" disabled={busy || installing || state.toolUpdates?.checking} onClick={() => void act("check-updates")}>重新检查 {shortName(setupNext)}</BannerAction>
          ) : (
            <BannerAction variant="primary" disabled={busy || installing} onClick={() => { endSetup(); void act("connect", setupNext); }}>继续接上 {shortName(setupNext)}</BannerAction>
          ))}
          <BannerAction onClick={endSetup}>{firstReady ? "以后再说" : "收起"}</BannerAction>
        </BannerActions>
      </>
    ) });
  }
  if (balanceSeverity === "low" && !balanceSnoozed) {
    // Suggest the cheaper tier only for assistants paying with this wallet,
    // and only where the user may change it.
    const canSave = walletPayers.some(s => s.state === "ok" && !s.tierLocked && (s.tiers?.length ?? 0) > 1);
    homeAlerts.push({ id: "low-balance", label: "余额快用完了", status: "warning", node: (
      <>
        <BannerTitle>{walletName}{balanceAmount ? `还剩 ${balanceAmount}` : "余额偏低"}，建议提前充值，避免对话中断</BannerTitle>
        {canSave && <BannerDescription>也可以在下方把「速度与价格」换成省钱档，让余额用得更久。</BannerDescription>}
        <BannerActions>
          <BannerAction variant={rowNeedsUser ? "secondary" : "primary"} disabled={busy || unavailable || !state?.workspace} onClick={() => void act("recharge")}>{rechargeLabel}</BannerAction>
          <BannerAction onClick={snoozeBalance}>稍后提醒</BannerAction>
        </BannerActions>
      </>
    ) });
  }
  if (anyConnected && starterEligible && !dismissedStarterPrompt) {
    homeAlerts.push({ id: "starter", label: "先试一句", status: "default", node: (
      <>
        <BannerTitle>接好了，先试一句 · 发送后按用量计费</BannerTitle>
        <BannerDescription><span className="select-text">{firstPrompt.trim()}</span></BannerDescription>
        <BannerActions>
          <BannerAction variant="secondary" disabled={busy || unavailable} onClick={() => void copy("copy-first-prompt", "首句提示词")}>
            <span className="inline-flex items-center gap-1.5">
              <Copy size={13} aria-hidden="true" />
              {copied === "首句提示词" ? "已复制，打开助手粘贴发送" : "复制首句提示词"}
            </span>
          </BannerAction>
          <BannerAction onClick={() => {
            setDismissedStarterPrompt(true);
            try {
              localStorage.setItem("jieshangai:dismiss-starter-prompt", "1");
            } catch {
              /* ignore storage failures */
            }
          }}>不再提示</BannerAction>
        </BannerActions>
      </>
    ) });
  }
  // What blocks messages comes first; onboarding tips come last. While an
  // assistant row needs the user, money and tips fold into the one-line list
  // so they never take the row's place.
  const alertRank = ["balance-out", "switch-both", "setup-progress", "low-balance", "starter"];
  homeAlerts.sort((a, b) => alertRank.indexOf(a.id) - alertRank.indexOf(b.id));
  const fullAlerts = rowNeedsUser ? homeAlerts.filter(a => ["balance-out", "switch-both", "setup-progress"].includes(a.id)) : homeAlerts;
  const pickedAlert = alertFocus.top === (fullAlerts[0]?.id ?? "") ? homeAlerts.find(a => a.id === alertFocus.id) : undefined;
  const focusedAlert = pickedAlert ?? fullAlerts[0];
  const otherAlerts = homeAlerts.filter(a => a !== focusedAlert);
  const focusAlert = (id: string) => setAlertFocus({ id, top: fullAlerts[0]?.id ?? "" });
  // The banner's own button is the page's solid one unless a row needs the user more.
  const alertOwnsPrimary = !!focusedAlert && focusedAlert.status !== "default" &&
    (focusedAlert.id === "balance-out" ? !blockedRow : !rowNeedsUser || focusedAlert.id !== "low-balance");

  const unconfirmedDesktops = rows.filter(r => r.d.tool?.guiProbeFailed).map(r => shortName(r.agent));
  const homeHeadline = (() => {
    if (!state) return ["正在检测本机助手……", ""];
    const working = namesOf(["ready", "advisory"]);
    const localOnly = namesOf(["local"]);
    const needs = namesOf(["action"]);
    const blocked = namesOf(["blocked"]);
    const setup = namesOf(["setup"]);
    const checking = namesOf(["checking", "busy"]);
    const usable = [...working, ...localOnly];
    if (balanceSeverity === "out" && usable.length) return ["可以打开助手，充值后才能发消息", `${walletName}的余额已用完。`];
    // An assistant that needs the user outranks an install still running.
    if (installing && !needs.length && !blocked.length) return ["正在安装助手", "请保持接上AI 打开。如果系统询问安装权限，请先核对应用名称。"];
    if (needs.length) return [usable.length ? `${usable.join("、")} 可以使用，${needs.join("、")} 需要处理` : `${needs.join("、")} 需要处理`,
      "在下方对应助手旁按提示操作，原来的设置会保留。"];
    if (blocked.length) return [usable.length ? `${usable.join("、")} 可以使用，${blocked.join("、")} 暂时用不了` : `${blocked.join("、")} 的连接已停用`,
      "请检查账户状态，原来的设置仍然保留。"];
    if (checking.length && !usable.length) return ["正在检查助手……", ""];
    if (unconfirmedDesktops.length) return [`暂时无法确认 ${unconfirmedDesktops.join("、")} 桌面版`, "请稍后重新检查。已保存的设置会保留，无需重复安装。"];
    if (localOnly.length && !working.length) return ["本机配置已保存，联网后可以发消息", "可以先打开助手，网络恢复后就能正常使用。"];
    if (localOnly.length) return [`${working.join("、")} 可以使用，${localOnly.join("、")} 正在确认网络`, "已保存的助手可以先打开，发消息需要联网。"];
    if (rows.some(r => r.d.updateFailed || r.d.partialInstall)) return ["已保留原来的配置", "可以先打开已安装的版本或命令行，无需重新接上。"];
    if (working.length) return [working.length > 1 ? "两个助手都可以直接用" : `${working[0]} 可以直接用`,
      setup.length ? `需要时可以在下方接上 ${setup.join("、")}。` : "关掉接上AI 也不影响使用，需要时再回来。"];
    return ["选择要接上的助手", "接上后会自动配置推荐模型。原来的设置会备份，随时可以还原。"];
  })();
  const allGood = !!state && !installing && balanceSeverity !== "out" && rows.length > 0 && !unconfirmedDesktops.length &&
    !rows.some(r => r.d.updateFailed || r.d.partialInstall) &&
    rows.every(r => ["ready", "advisory", "setup"].includes(r.d.status.kind)) && rows.some(r => ["ready", "advisory"].includes(r.d.status.kind));

  const navItems: { id: "home" | "usage" | "ext"; label: string; pages: Page[] }[] = [
    { id: "home", label: "首页", pages: ["home"] },
    { id: "usage", label: "用量", pages: ["usage"] },
    { id: "ext", label: "扩展", pages: ["skills", "mcp", "prompts"] },
  ];
  const tierFeedback = (agent: Agent) => {
    const f = switches.forAgent(agent);
    return f?.choice.kind === "tier" && f.operation !== "sync-catalog" ? f : undefined;
  };
  const tierDisabled = (agent: Agent) => {
    const f = switches.forAgent(agent);
    return busy || unavailable || switchPending(f) || !!state?.installTasks?.find(t => t.agent === agent)?.busy ||
      (f?.operation === "check-tier" && f.phase !== "done");
  };
  const tierAgents = (state?.statuses ?? []).filter(s => s.state === "ok" && (s.tier || state?.catalogs?.[s.agent]?.tier || s.tiers?.length || s.tierLocked));

  const detailAgent = agents.find(a => a.agent === panelAgent)!;
  const detailStatus = state?.statuses?.find(s => s.agent === panelAgent);
  const recentDirs = (state?.recentDirs ?? []).filter((d) => d && d !== state?.workDir);

  return (
    <div className="flex h-full min-h-0 w-full flex-col overflow-hidden bg-surface-1 text-foreground">
      {/* Top bar */}
      <header className="flex h-13 shrink-0 items-center gap-3 border-b border-border bg-surface-2 px-4">
        <div className="flex min-w-0 items-center gap-2">
          <img src="/brand.svg" alt="" className="size-6 rounded-md" />
          <span className={cn(typeClass("subtitle"), "whitespace-nowrap text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
            接上AI
          </span>
          {test && (
            <Badge variant="solid" color="amber" size="compact">
              测试版
            </Badge>
          )}
        </div>

        <nav aria-label="主导航" className="mx-auto flex items-center gap-0.5 rounded-lg bg-surface-1 p-0.5 ring-1 ring-border">
          {navItems.map((item) => {
            const active = item.pages.includes(page);
            return (
              <button
                key={item.id}
                type="button"
                aria-current={active ? "page" : undefined}
                onClick={() => go(item.id === "ext" ? (["skills", "mcp", "prompts"].includes(page) ? page : "skills") : item.pages[0])}
                className={cn(
                  "relative inline-flex h-7 items-center rounded-md px-4 whitespace-nowrap transition-colors duration-80",
                  typeClass("body"),
                  active ? "choice-active" : "choice-idle",
                )}
                style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
              >
                {item.label}
              </button>
            );
          })}
        </nav>

        <div className="flex shrink-0 items-center gap-1.5">
          <CommandPalette
            compact
            commands={buildCommands({ state, busy, switching, unavailable, installing, balanceLoading, clientChecking })}
            blocked={modal || !!clientUpdate || !!diagnosticFallback}
            os={state?.os}
            onExecute={executeCommand}
          />
          {/* Account menu */}
          <DropdownMenu size="compact" disabled={busy || switching || unavailable}>
            <DropdownTrigger
              render={
                <button
                  type="button"
                  aria-label={`账户菜单：${workspaceLabel}`}
                  className="flex max-w-52 items-center gap-2 rounded-full border border-border bg-surface-1 py-0.5 pr-2.5 pl-0.5 text-left transition-colors duration-80 hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
                >
                  <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-surface-3 text-primary">
                    <WorkspaceIcon size={13} aria-hidden="true" />
                  </span>
                  <span className={cn(typeClass("caption"), "truncate text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                    {separateAccounts ? "2 个付费账户" : workspaceLabel}
                  </span>
                  <ChevronsUpDown size={12} className="shrink-0 text-muted-foreground" aria-hidden="true" />
                </button>
              }
            />
            <DropdownContent align="end" sideOffset={6} className="w-64">
              <DropdownLabel>
                {state?.accountLabel || (state?.authorized ? "已授权本机账号" : "未登录")}
              </DropdownLabel>
              {configured.length > 0 && (
                <div className={cn(typeClass("caption"), "flex flex-col gap-0.5 px-3 pb-1.5 text-muted-foreground")}>
                  {configured.map(s => (
                    <span key={s.agent} className="flex justify-between gap-3">
                      <span className="text-foreground">{shortName(s.agent)}</span>
                      <span className="truncate">{[s.workspaceLabel, s.accountLabel].filter(Boolean).join(" · ") || "付费账户待确认"}</span>
                      {separateAccounts && s.balanceText && <span className="shrink-0" title="上次查询的结果">{s.balanceText}</span>}
                    </span>
                  ))}
                </div>
              )}
              <DropdownSeparator />
              <MenuItem
                index={0}
                icon={ArrowLeftRight}
                label="切换账号"
                onSelect={() => configured.length > 1 ? setSwitchOpen(true) : void act("switch-account", configured[0]?.agent ?? preferredSwitchAgent)}
              />
              <MenuItem index={1} icon={ExternalLink} label="打开网页控制台" onSelect={() => void act("open-web")} />
              <MenuItem index={2} icon={Wallet} label="账户充值" disabled={!state?.workspace} onSelect={() => void act("recharge")} />
              <DropdownSeparator />
              <MenuItem index={3} icon={RefreshCw} label="重新检查助手与账户" onSelect={() => void act("refresh")} />
              <MenuItem index={4} icon={LifeBuoy} label="联系客服" disabled={!state?.support} onSelect={() => void act("support")} />
              <DropdownSeparator />
              <MenuItem index={5} icon={LogOut} label="退出本机…" destructive disabled={!state?.authorized && !configured.length} onSelect={() => void act("sign-out")} />
            </DropdownContent>
          </DropdownMenu>
          <Tooltip content={availableVersion ? `设置 · 接上AI 可更新到 ${availableVersion}` : "设置"} side="bottom">
            <button
              type="button"
              aria-label={availableVersion ? "设置（有更新）" : "设置"}
              aria-current={page === "settings" ? "page" : undefined}
              onClick={() => go("settings")}
              className={cn(
                "relative flex size-8 items-center justify-center rounded-lg text-muted-foreground transition-colors duration-80 hover:bg-hover hover:text-foreground",
                page === "settings" && "bg-hover text-foreground",
              )}
            >
              <Settings size={16} aria-hidden="true" />
              {availableVersion && <span className="absolute top-1 right-1 size-2 rounded-full bg-[var(--cta)] ring-2 ring-surface-2" aria-hidden="true" />}
            </button>
          </Tooltip>
        </div>
      </header>

      {/* Main Content */}
      <main className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto px-7 py-6">
        <div className="mx-auto flex w-full max-w-3xl flex-col gap-5">
          {page !== "home" && page !== "models" && (
            <header className="flex flex-wrap items-start justify-between gap-4">
              <div className="min-w-0">
                <h1 className={cn(typeClass("display"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.bold }}>
                  {["skills", "mcp", "prompts"].includes(page) ? "扩展" : current.title}
                </h1>
                <p className={cn(typeClass("body"), "mt-1 mb-0 text-muted-foreground")}>
                  {["skills", "mcp", "prompts"].includes(page) ? "选配功能，不装也能正常使用。" : current.subtitle}
                </p>
              </div>
            </header>
          )}
          {["skills", "mcp", "prompts"].includes(page) && (
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div aria-label="扩展类别" role="group" className="flex items-center gap-5 border-b border-border">
                {(["skills", "mcp", "prompts"] as const).map(p => (
                  <button
                    key={p}
                    type="button"
                    aria-current={page === p ? "page" : undefined}
                    onClick={() => go(p)}
                    className={cn(typeClass("body"), "-mb-px border-b-2 py-2 transition-colors", page === p ? "border-foreground text-foreground" : "border-transparent text-muted-foreground hover:text-foreground")}
                    style={{ fontVariationSettings: page === p ? fontWeights.semibold : fontWeights.normal }}
                  >
                    {{ skills: "技能 Skills", mcp: "外部工具 MCP", prompts: "提示词" }[p]}
                  </button>
                ))}
              </div>
              <AgentTabs value={panelAgent} busy={busy || catalogLoading} onChange={(a) => void loadPanel(page, a)} />
            </div>
          )}


          {test && (page === "home" || page === "settings") && (
            <Banner status="warning" contrast="low" size="compact">
              <BannerTitle>测试版，请勿用于正式账户。</BannerTitle>
            </Banner>
          )}
          {/* Status & feedback banners */}
          <div className="flex flex-col gap-2 empty:hidden">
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
          </div>

          {page === "home" && wizard && (
            <SetupWizard
              state={state}
              busy={busy || unavailable}
              onRecheck={() => void act("check-updates")}
              awaitingLogin={awaitingLogin}
              onBack={() => {
                setAwaitingLogin(false);
                setSetupFirst(undefined);
                setSetupNext(undefined);
              }}
              payer={state?.authorized ? [state.workspace?.label, state.accountLabel].filter(Boolean).join(" · ") || "账户待确认" : ""}
              onSwitchPayer={(picked: Agent[]) => void act("switch-account", picked[0] ?? "claude")}
              onStart={(picked: Agent[]) => {
                const [first, second] = picked;
                setSetupFirst(first);
                setSetupNext(second);
                if (!state?.authorized) setAwaitingLogin(true);
                void act(state?.authorized ? "connect" : "switch-account", first);
              }}
              onInstallOnly={async (picked: Agent[]) => {
                setSetupFirst(undefined);
                setSetupNext(undefined);
                for (const agent of picked) await act("install-suite", agent);
              }}
              onReopenLogin={() => void act("switch-account", setupFirst ?? "claude")}
            />
          )}

          {page === "home" && !wizard && (
            <>
              <div className="flex flex-col gap-1.5">
                {focusedAlert ? (
                  <Banner status={focusedAlert.status} contrast="low" size="compact">{focusedAlert.node}</Banner>
                ) : (
                  <div className="flex items-center gap-3.5">
                    <span className={cn("flex size-10 shrink-0 items-center justify-center rounded-full", allGood ? "bg-success/12 text-success-ink" : rowNeedsUser ? "bg-warning/12 text-warning-ink" : "bg-surface-3 text-muted-foreground")}>
                      {!state ? <Loader2 size={20} className="animate-spin" aria-hidden="true" /> : allGood ? <CheckCircle2 size={22} aria-hidden="true" /> : <Info size={20} aria-hidden="true" />}
                    </span>
                    <div className="min-w-0">
                      <h1 className={cn(typeClass("title"), "m-0 text-[22px] leading-[30px] text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                        {homeHeadline[0]}
                      </h1>
                      {homeHeadline[1] && <p className={cn(typeClass("body"), "m-0 text-muted-foreground")}>{homeHeadline[1]}</p>}
                    </div>
                  </div>
                )}
                {otherAlerts.length > 0 && (
                  <p className={cn(typeClass("caption"), "m-0 flex flex-wrap items-center gap-x-2 gap-y-1 px-1 text-muted-foreground")}>
                    {focusedAlert ? `另有 ${otherAlerts.length} 项提醒：` : "提醒："}
                    {otherAlerts.map(a => (
                      <button key={a.id} type="button" className="action-link text-foreground underline-offset-2 hover:underline" onClick={() => focusAlert(a.id)}>
                        {a.label} ›
                      </button>
                    ))}
                  </p>
                )}
              </div>

              <Elevated offset={2} shadowLevel={1} className="rounded-xl">
                <Card role="region" aria-label="助手" className="flex flex-col rounded-xl p-0">
                  <div className="flex items-center justify-between gap-3 border-b border-border/70 px-5 py-2.5">
                    <h2 className={cn(typeClass("body"), "m-0 text-muted-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>我的助手</h2>
                    {toolUpdatesReady.length > 0 ? (
                      <Tooltip
                        content={toolUpdatesReady.map(t => `${shortName(t.agent)} → ${t.target || "新版"}`).join(" · ")}
                        side="bottom"
                      >
                        <Button variant="ghost" size="compact" leadingIcon={RefreshCw} disabled={busy || unavailable || installing} onClick={() => void updateAll()}>
                          {batchLabel}
                        </Button>
                      </Tooltip>
                    ) : (
                      <Button
                        variant="ghost"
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
                  <div className="flex flex-col divide-y divide-border/70">
                    {agents.map((item) => (
                      <AssistantCard
                        key={item.agent}
                        {...assistantProps(item)}
                        emphasize={!alertOwnsPrimary && emphasized === item.agent}
                        showPayer={separateAccounts}
                        payerDetail={payerDetail}
                        recommended={neitherInstalled && item.agent === "claude"}
                        demotePrimary={neitherInstalled && item.agent === "codex"}
                      />
                    ))}
                  </div>
                  {state?.toolUpdates?.error && (
                    <p className={cn(typeClass("caption"), "m-0 border-t border-border/70 px-5 py-2 text-muted-foreground")} role="status">
                      {state.toolUpdates.error}
                    </p>
                  )}
                </Card>
              </Elevated>

              {(anyConnected || localAvailable || state?.authorized) && (
                <Elevated offset={2} shadowLevel={1} className="rounded-xl">
                  <Card aria-label="账户余额" role="region" className="flex flex-col rounded-xl p-0">
                    <div className="flex flex-wrap items-end justify-between gap-4 px-5 py-4">
                      <div className="min-w-0">
                        <span className={cn(typeClass("body"), "inline-flex items-center gap-1.5 text-muted-foreground")}>
                          <Wallet size={14} aria-hidden="true" />
                          {walletLabel ? `${separateAccounts ? `当前查看：${[walletLabel, payerDetail ? state?.accountLabel : ""].filter(Boolean).join(" · ")}` : walletLabel} 余额` : "账户余额"}
                          {balanceSeverity === "out"
                            ? <Badge variant="solid" color="red" size="compact">{state?.balance?.text?.startsWith("欠") ? "欠费" : "已用完"}</Badge>
                            : state?.balance?.low && <Badge variant="solid" color="amber" size="compact">偏低</Badge>}
                        </span>
                        <div className="mt-0.5 flex items-center gap-1.5">
                          {/* The amount is big; the words around it stay body text. */}
                          {balanceAmount ? (
                            <p className={cn("m-0 text-[26px] leading-[34px] tabular-nums",
                              balanceSeverity === "out" ? "text-destructive" : state?.balance?.low ? "text-warning-ink" : "text-foreground")}
                              style={{ fontVariationSettings: fontWeights.semibold }}>
                              {/* Screen readers hear the engine's full wording; the eye sees the amount. */}
                              <span className="sr-only">{state?.balance?.text}</span>
                              <span aria-hidden="true">{state?.balance?.text?.startsWith("欠") ? `欠 ${balanceAmount}` : balanceAmount}</span>
                            </p>
                          ) : (
                            <p className={cn(typeClass("body"), "m-0 text-muted-foreground")}>
                              {state?.balance?.text ?? (state?.authorized ? "余额暂不可用" : "接上后查看余额")}
                            </p>
                          )}
                          <Tooltip content="刷新余额" side="top">
                            <Button variant="ghost" size="compact" aria-label="刷新余额" disabled={balanceLoading || unavailable} onClick={() => void refreshBalance()}>
                              <RefreshCw size={14} aria-hidden="true" className={balanceLoading ? "animate-spin" : undefined} />
                            </Button>
                          </Tooltip>
                        </div>
                        {(state?.balance?.hint || (balanceAmount && state?.balance?.text?.startsWith("欠"))) && (
                          <small className={cn(typeClass("caption"), "block", state?.balance?.red ? "text-destructive" : "text-muted-foreground")}>
                            {state?.balance?.hint || state?.balance?.text?.replace(/^欠\s?¥\s?[\d,]+(?:\.\d+)?[，,]?\s*/, "")}
                          </small>
                        )}
                        {separateAccounts && (
                          <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>两个助手分别付费，见各自名称旁的标签。</p>
                        )}
                        {balanceError && <small role="status" className={cn(typeClass("caption"), "block text-muted-foreground")}>{balanceError}</small>}
                      </div>
                      <div className="flex flex-col items-end gap-1.5">
                        {anyConnected && (
                          <span className={cn(typeClass("body"), "tabular-nums text-muted-foreground")} aria-label="今日用量概览">
                            {state?.today
                              ? <>近 24 小时花了 <strong className="text-foreground" style={{ fontVariationSettings: fontWeights.semibold }}>¥{state.today.costCny}</strong></>
                              : "暂时读不到花费"}
                          </span>
                        )}
                        <div className="flex items-center gap-1.5">
                          <Button
                            variant={state?.balance?.low ? "secondary" : "tertiary"}
                            size="compact"
                            trailingIcon={ArrowUpRight}
                            disabled={busy || unavailable || !state?.workspace}
                            onClick={() => void act("recharge")}
                          >
                            {rechargeLabel}
                          </Button>
                          {anyConnected && (
                            <Button variant="ghost" size="compact" trailingIcon={ChevronRight} onClick={() => go("usage")}>
                              花费明细
                            </Button>
                          )}
                        </div>
                      </div>
                    </div>
                    {tierAgents.length > 0 && (() => {
                      // Same tier everywhere: say what it means once, not per assistant.
                      const tierOf = (x: (typeof tierAgents)[number]) => x.tier || state?.catalogs?.[x.agent]?.tier;
                      const sameTier = tierAgents.every(x => tierOf(x) === tierOf(tierAgents[0]) && !tierFeedback(x.agent));
                      const shared = sameTier ? tierHint(tierOf(tierAgents[0]), tierAgents[0].tiers) : "";
                      const sharedLabel = sameTier ? tierLabel(tierOf(tierAgents[0]), tierAgents[0].tiers) : "";
                      return (
                        <div className="flex flex-col gap-3 border-t border-border/70 px-5 py-4">
                          <div className="flex items-center justify-between gap-2">
                            <h2 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>速度与价格</h2>
                            <Button variant="ghost" size="compact" trailingIcon={ArrowUpRight} disabled={busy || unavailable} onClick={() => void act("open-pricing")}>
                              比较价格
                            </Button>
                          </div>
                          {tierAgents.map(s => (
                            <TierSelector
                              key={s.agent}
                              agent={s.agent}
                              name={s.name}
                              title={shortName(s.agent)}
                              tier={tierOf(s)}
                              tiers={s.tiers}
                              tierLocked={s.tierLocked}
                              tierLockReason={s.tierLockReason}
                              hideHint={sameTier && !!shared}
                              disabled={tierDisabled(s.agent)}
                              feedback={tierFeedback(s.agent)}
                              onRetry={() => switches.retry(s.agent)}
                              recoveryDisabled={busy || unavailable}
                              onSwitchTier={(agent, tier) => void switches.run(agent, { kind: "tier", tier })}
                            />
                          ))}
                          <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>
                            {shared ? `${sharedLabel}：${shared}。` : ""}
                            {tierAgents.length > 1 ? "每个助手单独设置，只影响这个助手之后的花费。" : "切换只影响之后的花费。"}
                          </p>
                        </div>
                      );
                    })()}
                  </Card>
                </Elevated>
              )}
            </>
          )}

          {page === "models" && (
            <section aria-label="助手详情" className="flex flex-col gap-4">
              <Button variant="ghost" size="compact" leadingIcon={ChevronLeft} className="-ml-2 self-start" onClick={() => go("home")}>首页</Button>
              <div className="flex flex-wrap items-center gap-3">
                <span className="flex size-10 items-center justify-center rounded-xl bg-surface-2 ring-1 ring-border"><BrandIcon agent={panelAgent} size={22} /></span>
                <div className="min-w-0">
                  <h1 className={cn(typeClass("title"), "m-0 text-[22px] leading-[30px] text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                    {shortName(panelAgent)}
                  </h1>
                  <div className="flex flex-wrap items-center gap-2">
                    {detailStatus?.configured ? <PayerPill s={detailStatus} state={state} detail={payerDetail} /> : (
                      <span className={cn(typeClass("caption"), "text-muted-foreground")}>还没接上</span>
                    )}
                  </div>
                </div>
                <div className="ml-auto">
                  <AgentTabs value={panelAgent} busy={busy || (detailTab === "models" && catalogLoading)} onChange={(a) => { setPanelAgent(a); lastCatalogKeyRef.current = ""; }} />
                </div>
              </div>
              <div
                role="tablist"
                aria-label="助手详情"
                className="flex items-center gap-5 border-b border-border"
                onKeyDown={(event) => {
                  // Arrow keys move between tabs, as in any tab list.
                  const order: DetailTab[] = ["models", "versions", "connection"];
                  const step = event.key === "ArrowRight" ? 1 : event.key === "ArrowLeft" ? -1 : 0;
                  const index = event.key === "Home" ? 0 : event.key === "End" ? order.length - 1 : (order.indexOf(detailTab) + step + order.length) % order.length;
                  if (!step && event.key !== "Home" && event.key !== "End") return;
                  event.preventDefault();
                  setDetailTab(order[index]);
                  document.getElementById(`detail-tab-${order[index]}`)?.focus();
                }}
              >
                {([["models", "模型与价格"], ["versions", "版本与组件"], ["connection", "连接与排障"]] as const).map(([tab, text]) => (
                  <button
                    key={tab}
                    id={`detail-tab-${tab}`}
                    type="button"
                    role="tab"
                    aria-selected={detailTab === tab}
                    aria-controls="detail-panel"
                    tabIndex={detailTab === tab ? 0 : -1}
                    onClick={() => setDetailTab(tab)}
                    className={cn(typeClass("body"), "-mb-px border-b-2 py-2 transition-colors", detailTab === tab ? "border-foreground text-foreground" : "border-transparent text-muted-foreground hover:text-foreground")}
                    style={{ fontVariationSettings: detailTab === tab ? fontWeights.semibold : fontWeights.normal }}
                  >
                    {text}
                  </button>
                ))}
              </div>
              <Elevated offset={2} shadowLevel={1} className="rounded-xl">
                <Card id="detail-panel" role="tabpanel" aria-labelledby={`detail-tab-${detailTab}`} className="rounded-xl p-0 empty:hidden">
                  <AssistantDetail
                    key={`${panelAgent}-${detailTab}`}
                    {...assistantProps(detailAgent)}
                    tab={detailTab}
                  />
                </Card>
              </Elevated>
            </section>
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
                walletLabel={walletLabel}
                modelNames={Object.fromEntries(Object.values(state?.catalogs ?? {})
                  .flatMap(c => c?.models ?? []).filter(m => m.display_name).map(m => [m.id, m.display_name!]))}
              />
            )}
            {page === "models" && detailTab === "models" && (() => {
              const panelStatus = state?.statuses?.find((s) => s.agent === panelAgent);
              return (
                <>
                <div className="mt-1">
                  <h2 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>本档全部模型</h2>
                  <p className={cn(typeClass("caption"), "m-0 mt-0.5 text-muted-foreground")}>
                    {panelAgent === "claude"
                      ? "「设为默认」改命令行用的模型，「设为桌面默认」改桌面版用的模型。价格按每百万 Token 计。"
                      : "「设为默认」改 Codex 用的模型。价格按每百万 Token 计。"}
                  </p>
                </div>
                <ModelsPage
                  key={panelAgent}
                  agent={panelAgent}
                  catalog={state?.catalogs?.[panelAgent]}
                  tool={state?.tools?.find(t => t.agent === panelAgent)}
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
                </>
              );
            })()}
            {((page === "skills" && state?.skillsUnavailable) || (page === "mcp" && state?.mcpUnavailable)) && (
              <div role="alert" className="flex items-center gap-2 text-sm">
                <span>本地列表太大，暂时无法完整显示。原文件已保留。</span>
                <Button variant="tertiary" size="compact" disabled={busy} onClick={() => void loadPanel(page, panelAgent)}>重新读取</Button>
              </div>
            )}
            {page === "skills" && !state?.skillsUnavailable && (
              <SkillsPanel
                key={panelAgent}
                agent={panelAgent}
                skills={state?.skills?.[panelAgent] ?? []}
                busy={busy}
                run={runSkill}
                catalog={skillCatalog}
                catalogLoading={skillCatalogLoading}
                catalogError={skillCatalogError}
                connected={anyConnected}
                onRefreshCatalog={() => void loadSkillCatalog(panelAgent)}
                onRecharge={() => void act("recharge", skillCatalog?.accountAgent ?? panelAgent)}
                onGoHome={() => go("home")}
              />
            )}
            {page === "mcp" && !state?.mcpUnavailable && (
              <McpPanel
                key={panelAgent}
                agent={panelAgent}
                servers={state?.mcp?.[panelAgent] ?? []}
                readDetail={(id) => desktopMcpDetail(panelAgent, id)}
                busy={busy}
                claudeRunning={panelAgent === "claude" && !!state?.statuses?.find((s) => s.agent === "claude")?.running}
                run={runMcp}
              />
            )}
            {page === "prompts" && (
              <PromptsPanel
                key={panelAgent}
                drafts={promptDrafts.current}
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
                availableNotes={availableUpdate?.notes}
                clientChecking={clientChecking}
                clientUpdating={clientUpdating}
                installing={installing}
                disabled={busy || unavailable}
                reportCopied={copied === "诊断信息"}
                onClientUpdate={() => (availableVersion ? openAvailableUpdate() : void checkClientUpdate())}
                onToolUpdates={() => void act("check-updates")}
                onUpdateAll={toolUpdatesReady.length ? () => void updateAll() : undefined}
                updateAllLabel={batchLabel}
                onCopyReport={() => void copy("copy-report", "诊断信息")}
                onSupport={state?.support ? () => void act("support") : undefined}
                onRestore={(agent) => void act("restore", agent)}
                onSignOut={() => void act("sign-out")}
                workDir={state?.workDir}
                recentDirs={recentDirs}
                onPickWorkDir={() => void act("pick-work-dir")}
                onSelectWorkDir={(dir) => void selectWorkDir(dir)}
                trayPrefs={trayPrefs}
                trayAvailable={trayAvailable}
                onTrayPrefs={(next) => void updateTrayPrefs(next)}
                onCopyFirstPrompt={() => void copy("copy-first-prompt", "首句提示词")}
                firstPromptCopied={copied === "首句提示词"}
                diagnosticsOpen={diagnosticsOpen}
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
          onRefresh={() => {
            setTestTarget(undefined);
            void act("refresh");
          }}
          onSend={() => {
            setTestTarget(undefined);
            const proof = stateRef.current?.statuses.find(item => item.agent === testTarget.agent)?.testProof;
            if (proof && testMessageIdentity(stateRef.current, testTarget.agent) === testTarget.identity) {
              void runAction("test-chat", testTarget.agent, true, undefined, proof);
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
          <DialogDescription>通过网页授权后只更改所选助手，另一个仍使用原来的账户和余额。请在网页确认付费账户。</DialogDescription>
          {configured.map(s => (
            <Button key={s.agent} variant="secondary" disabled={busy || installing || !!launching[s.agent]} onClick={() => {
              setSwitchOpen(false);
              void act("switch-account", s.agent);
            }}>切换 {s.name} · {[s.workspaceLabel, s.accountLabel].filter(Boolean).join(" · ") || "付费账户待确认"}</Button>
          ))}
          <Button variant="tertiary" disabled={busy || installing || !!launching.claude || !!launching.codex} onClick={() => {
            setSwitchOpen(false);
            setSwitchBoth({ before: claudePayer(), confirmed: false });
            go("home");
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
