import { versionWarnings } from "@/lib/tool-versions";
import { installFeedback, needsDesktopReview, needsSetupRecheck } from "@/lib/install-feedback";
import { ToolVersions } from "./ToolVersions";
import { DesktopModelPicker } from "./DesktopModelPicker";
import { SwitchLabel, SwitchMessage } from "./SwitchFeedback";
import { switchPending, type SwitchFeedback } from "@/hooks/use-assistant-switches";
import { useEffect, useRef, useState } from "react";
import { getDesktopCompatibleModels } from "@/lib/model-catalog";
import {
  Activity,
  AlertCircle,
  ArrowUpRight,
  CheckCircle2,
  Copy,
  Cpu,
  Download,
  LifeBuoy,
  Loader2,
  MessageSquare,
  Monitor,
  MoreHorizontal,
  PanelRight,
  Play,
  RefreshCw,
  RotateCcw,
  SquareTerminal,
  UserRound,
  Wrench,
} from "lucide-react";
import { Badge, type BadgeColor } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "@/components/ui/dropdown";
import { MenuItem } from "@/components/ui/menu-item";
import { FluidHoverHighlight } from "@/components/fluid-hover-highlight";
import { BrandIcon } from "@/components/BrandIcon";
import { InstallSteps } from "@/components/InstallSteps";
import { useFluidHover } from "@/hooks/use-fluid-hover";
import { fontWeights } from "@/lib/font-weight";
import type { IconComponent } from "@/lib/icon-context";
import { useShape } from "@/lib/shape-context";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import { formatToolUpdateTarget, hasLocalConnection, type Action, type UpdateMode, type Agent, type DesktopState } from "@/lib/desktop";

const SpinningLoader: IconComponent = ({ className, ...props }) => (
  <Loader2 {...props} className={cn(className, "animate-spin")} />
);

type Tool = NonNullable<DesktopState["tools"]>[number];
export type DetailTab = "models" | "versions" | "connection";

/** Short product name shown on buttons ("打开 Claude"). */
export function shortName(agent: Agent) {
  return agent === "claude" ? "Claude" : "Codex";
}

const TIER_HINTS: Record<string, string> = {
  economy: "价格最低，适合日常问答与轻度任务",
  balanced: "价格和速度都不错，大多数人用这个",
  stable: "很少卡顿，适合赶时间或重要复杂任务",
  省钱: "价格最低，适合日常问答与轻度任务",
  均衡: "价格和速度都不错，大多数人用这个",
  优选: "很少卡顿，适合赶时间或重要复杂任务",
  稳定: "很少卡顿，适合赶时间或重要复杂任务",
};

// Nothing is missing before the engine has finished its first probe.
export function missingTool(tool: Tool | undefined): boolean {
  return (
    !!tool &&
    tool.inspected !== false &&
    ((!tool.cliInstalled && !tool.cliProbeFailed) || (tool.guiAvailable && !tool.guiProbeFailed && tool.guiInspected !== false && !tool.guiInstalled))
  );
}

function ComponentRow({
  icon: Icon,
  label,
  installed,
  version,
  registrationIssue,
  probeFailed,
  available = true,
  pending = false,
  installing = false,
  install,
}: {
  icon: typeof Monitor;
  label: string;
  installed: boolean;
  version?: string;
  registrationIssue?: boolean;
  probeFailed?: boolean;
  available?: boolean;
  pending?: boolean;
  installing?: boolean;
  // Shown in place of "待安装" when this component can be installed on its own.
  install?: { name: string; disabled: boolean; onClick: () => void };
}) {
  return (
    <li className="flex min-h-11 items-center justify-between gap-3 border-b border-border/60 py-2 last:border-b-0">
      <div className="flex items-center gap-2 text-muted-foreground">
        <Icon size={15} strokeWidth={1.75} aria-hidden="true" className={installed && !pending ? "text-foreground" : ""} />
        <span className={cn(typeClass("body"), installed && !pending ? "text-foreground" : "text-muted-foreground")}>
          {label}
        </span>
      </div>
      <div className="flex items-center">
        {probeFailed ? (
          <Badge variant="ghost" color="amber" size="compact">
            {installed && version && `${version} · `}暂未确认
          </Badge>
        ) : pending ? (
          <span aria-label="检测中" className="inline-block h-4 w-16 animate-pulse rounded bg-hover" />
        ) : installed ? (
          <Badge variant="ghost" color={registrationIssue ? "amber" : "green"} size="compact">
            {version || "已安装"}{registrationIssue && " · 注册异常"}
          </Badge>
        ) : installing ? (
          <Badge variant="ghost" color="amber" size="compact">
            安装中…
          </Badge>
        ) : install ? (
          <Button variant="tertiary" size="compact" leadingIcon={Download} disabled={install.disabled} onClick={install.onClick}>
            安装{label}
            <span className="sr-only"> · {install.name}</span>
          </Button>
        ) : (
          <Badge variant="ghost" color="gray" size="compact">
            {available ? "待安装" : "暂不支持"}
          </Badge>
        )}
      </div>
    </li>
  );
}

const TIER_SHORT_LABELS: Record<string, string> = {
  vip: "省钱",
  default: "均衡",
  svip: "优选",
  economy: "省钱",
  balanced: "均衡",
  stable: "优选",
  省钱: "省钱",
  均衡: "均衡",
  优选: "优选",
  稳定: "优选",
};

/** The plain-language hint for a tier, e.g. "价格和速度都不错，大多数人用这个". */
export function tierHint(tier?: string, tiers?: NonNullable<NonNullable<DesktopState["statuses"]>[number]["tiers"]>) {
  const active = tiers?.find((t) => t.name === tier);
  return active ? active.hint || TIER_HINTS[active.label] || TIER_HINTS[active.name] || "" : tier ? TIER_HINTS[tier] || "" : "";
}

export function tierLabel(tier?: string, tiers?: NonNullable<NonNullable<DesktopState["statuses"]>[number]["tiers"]>) {
  const label = tiers?.find((t) => t.name === tier)?.label;
  return label === "稳定" ? "优选" : label || (tier ? TIER_SHORT_LABELS[tier] ?? tier : "");
}

export function TierSelector({
  agent,
  name,
  title = "当前档位",
  tier,
  tiers,
  tierLocked = false,
  tierLockReason,
  disabled,
  feedback,
  onRetry,
  recoveryDisabled,
  onSwitchTier,
  hideHint = false,
}: {
  /** The page shows one shared hint instead (both assistants on the same tier). */
  hideHint?: boolean;
  agent: Agent;
  name: string;
  /** Leading label, e.g. the assistant's name when several are listed together. */
  title?: string;
  tier?: string;
  tiers?: NonNullable<NonNullable<DesktopState["statuses"]>[number]["tiers"]>;
  tierLocked?: boolean;
  tierLockReason?: string;
  disabled: boolean;
  feedback?: SwitchFeedback;
  onRetry?: () => void;
  recoveryDisabled: boolean;
  onSwitchTier?: (agent: Agent, tier: string) => void;
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const hover = useFluidHover(containerRef, { axis: "x" });
  const shape = useShape();
  const list = tiers ?? [];
  const unknown = feedback?.operation === "check-tier" && feedback.phase !== "done";
  const activeTier = unknown ? undefined : list.find((t) => t.name === tier);
  const activeLabel = activeTier?.label === "稳定"
    ? "优选"
    : activeTier?.label || (tier ? (TIER_SHORT_LABELS[tier] ?? tier) : "");
  const hint = activeTier
    ? activeTier.hint || TIER_HINTS[activeTier.label] || TIER_HINTS[activeTier.name] || ""
    : tier
      ? TIER_HINTS[tier] || ""
      : "";
  const heading = (
    <span className={cn(typeClass("body"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
      {title}
    </span>
  );

  if (tierLocked) {
    return (
      <div data-tier-locked className="flex flex-col gap-1">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            {heading}
            <span className={cn(typeClass("body"), "text-foreground")}>
              {activeLabel ? `当前档位 · ${activeLabel}` : "当前档位"}
            </span>
            {activeTier?.discount && (
              <span className={cn(typeClass("micro"), "rounded bg-surface-2 px-1.5 py-0.5 tabular-nums text-muted-foreground ring-1 ring-border/70")}>
                {activeTier.discount}
              </span>
            )}
          </div>
          <Badge variant="solid" color="gray" size="compact">
            团队已锁定
          </Badge>
        </div>
        <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>
          {tierLockReason || "团队已锁定档位，如需调整请联系管理员。"}
        </p>
        {feedback && <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={recoveryDisabled} />}
      </div>
    );
  }

  if (list.length <= 1 || !onSwitchTier) {
    return activeLabel ? (
      <div className="flex items-center justify-between gap-2">
        {heading}
        <span className={cn(typeClass("body"), "text-foreground")}>当前档位 · {activeLabel}</span>
      </div>
    ) : null;
  }

  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          {heading}
          {activeTier?.discount && (
            <span className={cn(typeClass("micro"), "rounded bg-surface-2 px-1.5 py-0.5 tabular-nums text-muted-foreground ring-1 ring-border/70")}>
              {activeTier.discount}
            </span>
          )}
        </div>
        <div
          ref={containerRef}
          role="group"
          aria-label={`${name} 线路档位`}
          className="relative flex items-center gap-0.5 rounded-lg bg-surface-2 p-0.5 ring-1 ring-border/70"
          {...hover.handlers}
        >
          <FluidHoverHighlight hover={hover} className={cn(shape.bg, "z-0")} />
          {list.map((t, index) => {
            const active = !unknown && t.name === tier;
            const target = feedback?.choice.kind === "tier" && feedback.choice.tier === t.name && feedback.operation === "apply";
            return (
              <button
                key={t.name}
                ref={(el) => hover.registerItem(index, el)}
                type="button"
                aria-pressed={active}
                aria-busy={target && switchPending(feedback) || undefined}
                disabled={disabled}
                onClick={() => {
                  if (!active) onSwitchTier(agent, t.name);
                }}
                className={cn(
                  "relative z-10 flex h-7 min-w-14 items-center justify-center rounded-md px-3 whitespace-nowrap active:scale-[0.97] aria-busy:ring-1 aria-busy:ring-primary disabled:not-aria-busy:opacity-50",
                  typeClass("caption"),
                  active ? "choice-active" : "choice-idle",
                )}
                style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
              >
                <SwitchLabel spin={target && feedback?.phase === "slow"}>{t.label}</SwitchLabel>
                {t.recommended && (
                  <span title="推荐" aria-hidden="true" className="absolute -top-0.5 -right-0.5 size-1.5 rounded-full bg-[var(--cta)]" />
                )}
              </button>
            );
          })}
        </div>
      </div>
      {(!hideHint || feedback || unknown) && (
        <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={recoveryDisabled} fallback={unknown ? "正在确认当前档位" : hideHint ? undefined : hint} />
      )}
    </div>
  );
}

export type AssistantProps = {
  agent: Agent;
  name: string;
  description: string;
  state?: DesktopState;
  busy: boolean;
  feedback?: SwitchFeedback;
  onRetry?: () => void;
  unavailable: boolean;
  cancelling: boolean;
  recommended?: boolean;
  demotePrimary?: boolean;
  /** Whether this row's open button is the page's single solid primary action. */
  emphasize?: boolean;
  /** Show who pays for this assistant (only when the two assistants pay separately). */
  showPayer?: boolean;
  payerDetail?: boolean;
  act: (action: Action, agent?: Agent, mode?: UpdateMode) => void;
  cancelInstall: (agent?: Agent) => void;
  onSwitchTier?: (agent: Agent, tier: string) => void;
  onSelectModel?: (agent: Agent, opts: { model?: string; mode?: "native" | "cn" | "desktop"; tier?: string }) => void;
  onOpenModels?: (agent: Agent) => void;
  onOpenDetail?: (agent: Agent, tab: DetailTab) => void;
  onCopyReport?: () => void;
  /** Opens the detailed diagnostics in Settings. */
  onOpenDiagnostics?: () => void;
};

type Tone = "ok" | "idle" | "warn" | "bad";
/**
 * What the status means for the user, shared by the home headline, the rows,
 * the tray and notifications:
 * - ready: works; advisory: works, with a heads-up; local: opens, messages need the network
 * - action: the user must do something first; blocked: stopped or disabled by the account
 * - setup: not connected yet; busy: installing; checking: still finding out
 */
export type StatusKind = "ready" | "advisory" | "local" | "action" | "blocked" | "setup" | "busy" | "checking";

function desktopSyncPrompt(issue?: string) {
  switch (issue) {
    case "switch": return { message: "Claude 正在使用其他配置，请确认是否切换", action: "查看并确认" };
    case "managed": return { message: "设备策略限制了 Claude 的配置，请联系管理员", action: "重新检查" };
    case "ambiguous": return { message: "找不到唯一的 Claude 配置目录，请检查自定义路径或多版本安装", action: "重新检查" };
    case "path": return { message: "无法访问 Claude 配置目录，请检查权限和目录链接", action: "重试同步并打开" };
    case "config": return { message: "Claude 桌面配置未写入，请检查文件和权限", action: "重试同步并打开" };
    case "changed": return { message: "配置刚刚发生变化，请完全退出 Claude 再同步", action: "已退出，同步并打开" };
    case "running": return { message: "请保存任务，从右下角托盘退出 Claude，再同步打开", action: "已退出，同步并打开" };
    default: return { message: "桌面设置还差一步：完全退出 Claude 后同步", action: "已退出，同步并打开" };
  }
}

// One place derives what an assistant can do. The home row, the detail page
// and the home headline render different slices of it, so all of them agree.
export function deriveAssistant(props: AssistantProps) {
  const { agent, state, busy, feedback, unavailable } = props;
  const s = state?.statuses?.find((item) => item.agent === agent);
  const tool = state?.tools?.find((item) => item.agent === agent);
  const install = installFeedback(tool, state?.installTasks?.find((item) => item.agent === agent));
  const { task, rawError, errorCode, retryUpdate, retryMode } = install;
  const switching = switchPending(feedback);
  const recovering = feedback?.phase !== "done" && (feedback?.operation === "check-tier" || feedback?.operation === "sync-catalog");
  const currentCatalog = state?.catalogs?.[agent];
  // A confirmed tier with only a pending GUI write can finish syncing at launch.
  // This is also where the engine can ask before replacing an old configuration.
  const blockDesktop = recovering && !(feedback.operation === "sync-catalog" && currentCatalog?.gui_model_pending);
  const unknownTier = blockDesktop && feedback?.choice.kind === "tier";
  const catalog = unknownTier ? undefined : currentCatalog ?? (switching ? feedback?.previousCatalog : undefined);
  const desktopModels = agent === "claude" ? getDesktopCompatibleModels(catalog) : [];
  const catalogTier = catalog?.tier_label || s?.tiers?.find(t => t.name === catalog?.tier)?.label || TIER_SHORT_LABELS[catalog?.tier || ""];
  const appliedModel = feedback?.choice.kind === "model" && feedback.operation === "apply" ? feedback : undefined;
  const desktopFeedback = appliedModel?.choice.kind === "model" && appliedModel.choice.mode === "desktop" ? appliedModel : undefined;
  const modelFeedback = desktopFeedback ? undefined : appliedModel;
  const modelChoice = modelFeedback?.choice.kind === "model" ? modelFeedback.choice : undefined;
  const retryDisabled = busy || unavailable || !!task?.busy;
  const cliUnconfirmed = !!tool?.cliProbeFailed && !tool.cliInstalled;
  const checking = tool?.inspected === false && !tool.cliProbeFailed;
  // The desktop-app check finishes seconds after the CLI one.
  const windowsClaude = agent === "claude" && !!state?.os?.toLowerCase().startsWith("windows");
  const guiChecking = !tool || (!tool.guiProbeFailed && (tool.guiInspected === false || (checking && !tool.guiInstalled)));
  const needsInstall = !cliUnconfirmed && missingTool(tool) && !tool?.cliInstalled && !tool?.guiInstalled;
  const needsDesktop = !guiChecking && !!tool?.cliInstalled && tool.guiAvailable && !tool.guiInstalled && !tool.guiProbeFailed;
  const ready = s?.state === "ok";
  const local = hasLocalConnection(s);
  const canLaunch = ready || local;
  const checkFirst = needsSetupRecheck(tool) || (cliUnconfirmed && canLaunch);
  const missing = !cliUnconfirmed && s?.state === "nocli" && !local && !tool?.guiInstalled;
  const cliReady = canLaunch && !checking && (tool?.cliInstalled ?? s?.installed ?? ready);
  const verify = s?.state === "withdrawn";
  const disabled = s?.state === "disabled";
  const expired = s?.state === "expired";
  const stopped = s?.state === "stopped";
  const needsRepair = !local && ["broken", "offline", "conflict"].includes(s?.state ?? "");
  const action: Action =
    expired ? "switch-account" : stopped ? "open-web" : verify ? "refresh" : disabled ? "support" : checkFirst ? "check-updates" : needsInstall || missing || (canLaunch && !cliReady)
      ? "install-suite"
      : canLaunch
        ? "launch"
        : needsRepair
          ? "repair"
          : state?.authorized
            ? "connect"
            : "switch-account";
  const cliUsableWhileGuiInstalls = cliReady && !!task?.busy && tool?.cliInstall?.status !== "running";
  const label = expired ? "重新登录" : stopped ? "查看账户" : verify ? "重新检查权限" : task?.busy && !cliUsableWhileGuiInstalls
    ? "正在安装…"
    : checking
      ? "正在检测"
      : disabled
        ? "联系客服"
        : checkFirst ? "重新检查"
        : tool?.guiProbeFailed && (needsInstall || missing)
          ? "安装命令行"
        : needsInstall
          ? "安装应用"
          : canLaunch
            ? cliReady ? "用命令行打开" : "安装命令行"
            : missing
              ? "安装助手"
              : needsRepair
                ? "一键修复"
                : state?.authorized
                  ? `接上 ${shortName(agent)}`
                  : "登录并接上";
  const running = tool?.guiInstall?.status === "running" ? tool.guiInstall : tool?.cliInstall;
  const off = busy || unavailable || !!switching;
  const updatingOnlyCLI = tool?.cliInstall?.status === "running" && tool.guiInstall?.status !== "running";
  const desktopReady = canLaunch && !guiChecking && !!tool?.guiInstalled;
  const desktopInstallPrimary = canLaunch && needsDesktop && !task?.busy;
  const pending = !tool || checking;
  const showCheck = !verify && !!s && !missing && !needsInstall && s.state !== "none";
  const primaryBusy = !!task?.busy && !cliUsableWhileGuiInstalls;
  const primaryLeadingIcon = action === "check-updates" ? RefreshCw : primaryBusy || checking
    ? SpinningLoader
    : canLaunch
      ? SquareTerminal
      : missing || needsInstall
        ? Download
        : needsRepair
          ? Wrench
          : disabled
            ? LifeBuoy
            : ArrowUpRight;
  // The connection flow installs missing components and configures the model.
  // Keep standalone installation available, including when a repair is pending.
  const firstInstall = action === "install-suite" && !s?.configured &&
    !task?.busy && !checking && !disabled && (missing || s?.state === "none");
  const retryConnection = firstInstall && !!state?.authorized && !!(task?.error || task?.cancelled);
  const summaryModel = agent === "claude" ? catalog?.desktop_model : catalog?.active_model || catalog?.default_model;
  const summaryModelName = (catalog?.models ?? []).find(m => m.id === summaryModel)?.display_name || summaryModel;
  const warnings: ReturnType<typeof versionWarnings> = tool
    ? versionWarnings(tool, catalog)
    : { gui: undefined, cli: undefined, guiOther: undefined, otherModel: undefined };
  const registrationIssue = !!tool?.guiRegistrationIssue;
  const repairWindows = !!tool?.guiInstalled && !tool.guiExternal && !install.aliasDenied && (install.registration || registrationIssue) && !!state?.os?.toLowerCase().startsWith("windows");
  const pathNotice = task && !task.busy && !task.cancelled && !task.component?.startsWith("update") && task.component !== "gui" &&
    tool?.cliInstalled && !tool.cliExternal && tool.cliInstall?.status === "ready" &&
    tool.cliInstall.phase === "path" && tool.cliInstall.notice;
  const offerCLI = cliReady && desktopReady && (!!warnings.gui || needsDesktopReview(tool) || !!pathNotice) && !catalog?.needs_replacement;
  const needsPick = agent === "claude" && !!catalog && !catalog.desktop_model && !blockDesktop;
  const canPick = ready && needsPick && desktopModels.length > 0 && !!props.onSelectModel;
  const noCompatible = needsPick && desktopModels.length === 0;
  const syncPrompt = desktopSyncPrompt(catalog?.gui_model_issue);
  const launch = agent === "claude" && state?.view.agent === agent ? state.view.claudeLaunch : undefined;
  const pendingSync = ready && agent === "claude" && !!catalog?.gui_model_pending && feedback?.operation !== "sync-catalog";
  const workspaceBlocked = windowsClaude && !!tool?.guiInstalled && !!tool?.workspace && tool.workspace.state !== "ready";
  const showErrorCode = !!errorCode && !rawError.toUpperCase().includes(errorCode.toUpperCase());

  const updateFailed = !!rawError && retryUpdate && (desktopReady || cliReady);
  const partialInstall = !!rawError && !retryUpdate &&
    ((install.failedPart === "gui" && cliReady) || (install.failedPart === "cli" && desktopReady));
  const replacing = ready && agent === "codex" && !!catalog?.needs_replacement;
  const status: { tone: Tone; text: string; kind: StatusKind } = (() => {
    // The steps below carry the detailed progress line.
    if (task?.busy) return { tone: "idle", kind: "busy", text: cliUsableWhileGuiInstalls ? "正在安装桌面版 · 命令行可以先用" : "正在安装，请保持接上AI 打开" };
    if (checking && !s?.configured) return { tone: "idle", kind: "checking", text: "正在检测…" };
    if (!s) return { tone: "idle", kind: "checking", text: "正在检测…" };
    if (disabled) return { tone: "bad", kind: "blocked", text: s.note || "账户暂不可用，请联系客服" };
    if (stopped) return { tone: "bad", kind: "blocked", text: "这台设备的连接已停用，原配置仍保留" };
    if (expired) return { tone: "warn", kind: "action", text: "授权已过期，请重新登录" };
    if (verify) return { tone: "warn", kind: "action", text: "账户权限有变化，请重新检查" };
    if (checkFirst && !rawError) return desktopReady
      ? { tone: "warn", kind: "advisory", text: "命令行状态待确认 · 可以先打开桌面版" }
      : { tone: "warn", kind: "action", text: "暂时查不到命令行版本，请重新检查" };
    if (rawError && !registrationIssue && !updateFailed && !partialInstall) return { tone: "bad", kind: "action", text: retryUpdate ? "上次更新没有完成" : "上次安装没有完成" };
    if (needsRepair) return { tone: "warn", kind: "action", text: s.state === "conflict" ? "本机的官方账号和接上AI 冲突" : s.note || "连接需要修复" };
    if (tool?.guiProbeFailed && (missing || needsInstall)) return { tone: "warn", kind: "action", text: "暂时查不到桌面版 · 命令行未安装" };
    // Missing apps come first: a saved connection cannot open an app that is gone.
    if (missing || needsInstall) return s.configured
      ? { tone: "warn", kind: "action", text: "本机配置还在，应用需要重新安装" }
      : { tone: "idle", kind: "setup", text: "还没安装" };
    if (local) return { tone: "idle", kind: "local", text: s.state === "checking" ? "正在确认网络 · 本机配置已保存，可以先打开" : "本机配置已保存，可以打开 · 发消息需要联网" };
    if (!ready) {
      if (s.state === "checking") return { tone: "idle", kind: "checking", text: "正在检查连接…" };
      return { tone: "idle", kind: "setup", text: tool?.guiInstalled ? "还没接上 · 已装好桌面版，不用重装" : tool?.cliInstalled ? "还没接上 · 已装好命令行，不用重装" : "还没接上" };
    }
    // Never green while the tier or the desktop menu is still being settled.
    if (feedback?.operation === "check-tier" && feedback.phase !== "done") return { tone: "idle", kind: "checking", text: "正在确认当前档位" };
    if (feedback?.operation === "sync-catalog" && feedback.phase !== "done")
      return feedback.phase === "error"
        ? { tone: "warn", kind: "action", text: "桌面模型还没同步，请重试同步" }
        : { tone: "idle", kind: "checking", text: "正在同步桌面模型…" };
    if (replacing) return { tone: "warn", kind: "action", text: "当前档位不支持所选模型，需要换个模型" };
    if (pendingSync) return { tone: "warn", kind: "action", text: syncPrompt.message };
    if (launch === "checking") return { tone: "idle", kind: "checking", text: "正在核对 Claude 是否加载了模型…" };
    if (launch === "failed") return { tone: "warn", kind: "action", text: "Claude 桌面版启动或模型加载异常，请按提示重试" };
    if (launch === "unknown") return { tone: "warn", kind: "action", text: "暂未确认模型加载，请在 Claude 中查看模型列表" };
    if (noCompatible) return { tone: "warn", kind: "action", text: "当前档位暂无桌面可用模型" };
    if (canPick) return { tone: "warn", kind: "action", text: "先选一个桌面默认模型就能用" };
    if (registrationIssue) return { tone: "warn", kind: "action", text: cliReady ? "桌面版注册异常 · 可以先用命令行" : "Windows 报告桌面版注册异常" };
    if (tool?.cliProbeFailed && !tool.guiProbeFailed && !rawError) return { tone: "warn", kind: "advisory", text: "命令行版本待确认 · 原来的入口已保留" };
    if (tool?.guiProbeFailed) return { tone: "warn", kind: "advisory", text: cliReady ? "桌面版状态待确认 · 可以先用命令行" : "桌面版状态待确认" };
    if (warnings.gui && !(agent === "codex" && tool?.runtimeAt)) return { tone: "warn", kind: "action", text: "桌面版需要更新才能用当前模型" };
    if (warnings.cli && !desktopReady) return { tone: "warn", kind: "action", text: "命令行需要更新才能用当前模型" };
    if (partialInstall) return { tone: "warn", kind: "advisory", text: install.failedPart === "gui" ? "命令行可以使用 · 桌面版未装好" : "桌面版可以打开 · 命令行未装好" };
    if (updateFailed) return { tone: "idle", kind: "advisory", text: "已检测到原版本 · 上次更新未完成" };
    if (desktopReady && (warnings.gui || warnings.cli)) return { tone: "idle", kind: "advisory", text: "可以先打开桌面版" };
    const model = summaryModelName ? (agent === "claude" ? `桌面版用 ${summaryModelName}` : summaryModelName) : "";
    const usable = ["可以使用", model].filter(Boolean).join(" · ");
    if (warnings.guiOther) return { tone: "ok", kind: "advisory", text: usable };
    if (workspaceBlocked) return { tone: "warn", kind: "advisory", text: "可以使用 · Claude 运行组件未就绪，本机文件夹功能可能受限" };
    if (needsDesktop) return { tone: "ok", kind: "ready", text: "命令行可以使用 · 还可以安装桌面版" };
    // Chosen but not yet written: the next open writes it, so this is not an error.
    if (agent === "claude" && catalog?.desktop_model && !catalog.gui_model_synced)
      return { tone: "idle", kind: "ready", text: `打开 Claude 时会写入桌面模型 ${summaryModelName}` };
    return { tone: "ok", kind: "ready", text: usable };
  })();

  return {
    ...props, s, tool, task, switching, recovering, catalog, blockDesktop, unknownTier, desktopModels, catalogTier,
    desktopFeedback, modelFeedback, modelChoice, retryDisabled, checking, windowsClaude, guiChecking, needsInstall,
    needsDesktop, ready, local, canLaunch, missing, cliReady, verify, disabled, expired, stopped, needsRepair, action,
    cliUsableWhileGuiInstalls, label, running, off, updatingOnlyCLI, desktopReady, desktopInstallPrimary, pending,
    showCheck, primaryBusy, primaryLeadingIcon, firstInstall, retryConnection, retryMode, retryUpdate, rawError,
    errorCode, showErrorCode, summaryModel, summaryModelName, warnings, offerCLI, pathNotice, canPick, noCompatible, pendingSync,
    workspaceBlocked, updateFailed, partialInstall, repairWindows, registrationIssue, install, replacing, status, syncPrompt, launch,
  };
}

function useAssistant(props: AssistantProps) {
  const [desktopPickerOpen, setDesktopPickerOpen] = useState(false);
  const derived = deriveAssistant(props);
  const tier = derived.catalog?.tier;
  useEffect(() => {
    setDesktopPickerOpen(false);
  }, [tier]);
  return { ...derived, desktopPickerOpen, setDesktopPickerOpen };
}
type AssistantModel = ReturnType<typeof useAssistant>;

const toneDot: Record<Tone, string> = {
  ok: "bg-success",
  idle: "bg-muted-foreground/50",
  warn: "bg-warning",
  bad: "bg-destructive",
};

function statusBadgeColor(tone: Tone): BadgeColor {
  return tone === "ok" ? "green" : tone === "warn" ? "amber" : tone === "bad" ? "red" : "gray";
}

export function PayerPill({ s, state, detail = false }: {
  s?: NonNullable<DesktopState["statuses"]>[number];
  state?: DesktopState;
  /** Add the masked account, e.g. when two payers share a workspace name. */
  detail?: boolean;
}) {
  if (!s?.configured) return null;
  // The workspace kind is only known for the wallet the client is viewing.
  const team = s.workspaceLabel === state?.workspace?.label && state?.workspace?.kind === "team";
  const label = detail ? [s.workspaceLabel, s.accountLabel].filter(Boolean).join(" · ") : s.workspaceLabel || s.accountLabel;
  if (!label) return <Badge variant="ghost" color="gray" size="compact">付费账户待确认</Badge>;
  return (
    <Badge variant="ghost" color={team ? "blue" : "gray"} size="compact">
      {label} 付费
    </Badge>
  );
}

function ErrorBox({ m }: { m: AssistantModel }) {
  const localIssue = m.registrationIssue || m.tool?.guiProbeFailed;
  if (!m.rawError && !(localIssue && !m.task?.busy)) return null;
  const advisory = m.updateFailed || m.partialInstall || (localIssue && (m.cliReady || m.desktopReady));
  return (
    <div role={advisory ? "status" : "alert"} className={cn("flex flex-col gap-2 rounded-lg px-3 py-2.5 ring-1",
      advisory ? "bg-surface-2 text-muted-foreground ring-border/70" : "bg-destructive-light text-destructive ring-destructive/20")}>
      <div className="flex items-start gap-2">
        <AlertCircle size={15} strokeWidth={1.75} className="mt-0.5 shrink-0" aria-hidden="true" />
        <div className="min-w-0 flex-1">
          <p className={cn(typeClass(advisory ? "caption" : "body"), "m-0")}>
            {m.rawError || (m.tool?.guiProbeFailed ? "暂时无法确认桌面版的安装状态，请稍后重新检查，无需重复安装。" : "Windows 报告桌面版注册异常。")}
          </p>
          {!advisory && m.task?.line && <p className={cn(typeClass("caption"), "mt-0.5 mb-0")}>{m.task.line}</p>}
          {m.repairWindows && <p className={cn(typeClass("caption"), "mt-0.5 mb-0")}>
            如果打不开，先检查启动项。也可以
            <button type="button" className="mx-0.5 cursor-pointer underline underline-offset-2 disabled:opacity-50"
              disabled={m.off} onClick={() => m.act("open-app-repair", m.agent)}>打开 Windows 应用设置</button>
            选择「修复」，请勿重置。
          </p>}
          {m.showErrorCode && (
            <p className={cn(typeClass("caption"), "mt-0.5 mb-0 font-mono")}>错误码：{m.errorCode}</p>
          )}
        </div>
      </div>
      <div className="flex flex-wrap items-center justify-end gap-1.5 border-t border-border/60 pt-2">
        {m.repairWindows && (
          <Button variant="secondary" size="compact" disabled={m.off || !!m.task?.busy} onClick={() => m.act("check-registration", m.agent)}>检查启动项</Button>
        )}
        <Button variant="ghost" size="compact" disabled={m.off} onClick={() => m.act("support")}>
          联系客服
        </Button>
        {m.onCopyReport && (
          <Button variant="ghost" size="compact" leadingIcon={Copy} disabled={m.off} onClick={m.onCopyReport}>
            复制问题报告
          </Button>
        )}
        {m.install.originalChannel ? (
          <Button variant="ghost" size="compact" disabled={m.off} onClick={() => m.act("update-tool", m.agent, "guide-gui")}>查看官方更新方式</Button>
        ) : m.install.checkFirst ? (
          <Button variant="ghost" size="compact" disabled={m.off || m.state?.toolUpdates?.checking} onClick={() => m.act("check-updates")}>重新检查更新</Button>
        ) : m.rawError && !m.retryConnection && (
          <Button variant={advisory ? "ghost" : m.emphasize ? "primary" : "secondary"} size="compact" disabled={m.off} onClick={() => m.act(m.retryUpdate ? "update-tool" : "install-suite", m.agent, m.retryMode)}>
            {m.install.aliasDenied ? "权限处理后重试" : m.retryUpdate ? "重试更新" : "重试安装"}
          </Button>
        )}
      </div>
    </div>
  );
}

function TaskStatus({ m }: { m: AssistantModel }) {
  const { task } = m;
  if (!task || task.busy || m.rawError) return null;
  return (
    <div
      role="status"
      className={cn("flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70", typeClass("caption"), "text-muted-foreground")}
    >
      <span className="inline-flex min-w-0 flex-1 items-center gap-1.5">
        {!task.cancelled && <CheckCircle2 size={14} className="shrink-0 text-success-ink" aria-hidden="true" />}
        <span className="min-w-0">
          {task.line}
          {m.pathNotice && <span className="block text-warning-ink">{m.pathNotice}</span>}
        </span>
      </span>
      {task.cancelled && !m.retryConnection && !m.install.checkFirst && (
        <Button variant={m.canLaunch ? "ghost" : m.emphasize ? "primary" : "secondary"} size="compact" disabled={m.off} onClick={() => m.act(m.retryUpdate ? "update-tool" : "install-suite", m.agent, m.retryMode)}>
          {m.retryUpdate ? "重试更新" : "重试安装"}
        </Button>
      )}
    </div>
  );
}

function Installing({ m }: { m: AssistantModel }) {
  if (!m.task?.busy) return null;
  return (
    <InstallSteps
      busy
      phase={m.running?.phase}
      source={m.running?.source}
      notice={m.running?.notice}
      line={m.task.line}
      action={
        <Button variant="ghost" size="compact" disabled={m.cancelling} onClick={() => m.cancelInstall(m.agent)}>
          取消安装
        </Button>
      }
    />
  );
}

function DesktopPicker({ m, inline, bare = false }: { m: AssistantModel; inline: boolean; bare?: boolean }) {
  const { catalog } = m;
  if (!(m.ready && m.agent === "claude" && catalog && m.onSelectModel)) return null;
  const picker = (
    <DesktopModelPicker
      key={catalog.tier}
      bare={bare}
      catalog={catalog}
      tool={m.tool}
      tierLabel={m.catalogTier}
      disabled={m.off || !!m.unknownTier || !!m.task?.busy}
      open={m.desktopPickerOpen}
      onOpenChange={m.setDesktopPickerOpen}
      pendingSyncAction={
        m.feedback?.operation !== "sync-catalog" && catalog.gui_model_pending
          ? {
              label: catalog.desktop_model ? m.syncPrompt.action : "重试同步",
              disabled: m.off || m.retryDisabled,
              onClick: () => m.act(catalog.desktop_model ? "launch-gui" : "sync-catalog", m.agent),
              // On the home row the row's own button does this already.
              showButton: !(inline && catalog.desktop_model),
            }
          : undefined
      }
      feedback={m.desktopFeedback}
      onRetry={m.onRetry}
      recoveryDisabled={m.retryDisabled}
      onSelect={(model) => m.onSelectModel?.(m.agent, { mode: "desktop", model, tier: catalog.tier })}
    />
  );
  // On the home row the picker is only needed when the user must act on it.
  if (inline && !(m.pendingSync || m.canPick || m.noCompatible || m.desktopFeedback || m.desktopPickerOpen)) {
    return <div className="hidden">{picker}</div>;
  }
  return picker;
}

function CodexReplacement({ m }: { m: AssistantModel }) {
  if (!(m.ready && m.agent === "codex" && m.catalog?.needs_replacement)) return null;
  return (
    <div role="status" className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-2 px-3 py-2.5 ring-1 ring-warning/40">
      <span className={cn(typeClass("body"), "inline-flex min-w-0 flex-1 items-center gap-1.5 text-foreground")}>
        <AlertCircle size={14} className="shrink-0 text-warning-ink" aria-hidden="true" />
        当前档位的 GLM 暂不支持 Codex
      </span>
      {m.onOpenModels && (
        <Button type="button" variant={m.emphasize ? "primary" : "secondary"} size="compact" disabled={m.busy || m.unavailable} onClick={() => m.onOpenModels?.("codex")}>
          选择替代模型
        </Button>
      )}
    </div>
  );
}

function WindowsWorkspace({ m, always }: { m: AssistantModel; always: boolean }) {
  const { tool } = m;
  if (!(m.windowsClaude && tool?.guiInstalled && !m.task?.busy)) return null;
  if (!always && !m.workspaceBlocked) return null;
  return (
    <div className="flex flex-col gap-2 rounded-lg bg-surface-2 px-3 py-2.5 ring-1 ring-border/70">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className={cn(typeClass("body"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
          Claude 运行组件
        </span>
        <Button variant="tertiary" size="compact" disabled={m.off} onClick={() => m.act("check-workspace", m.agent)}>检查工作区</Button>
      </div>
      {tool.workspace && <p role="status" className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>{tool.workspace.detail}</p>}
      {["disabled", "services"].includes(tool.workspace?.state ?? "") && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>仅在本机文件夹里工作时需要。启用可能需要管理员权限和重启，可稍后设置。</p>
          <Button variant="secondary" size="compact" disabled={m.off} onClick={() => m.act("enable-workspace", m.agent)}>启用工作区组件</Button>
        </div>
      )}
    </div>
  );
}

function FirstInstallInfo({ m }: { m: AssistantModel }) {
  if (m.canLaunch || m.expired || m.stopped || m.verify || m.checking || m.needsInstall || m.missing || m.needsRepair || m.disabled || m.task?.busy || m.rawError) return null;
  return (
    <ul className={cn(typeClass("caption"), "m-0 flex flex-col gap-0.5 pl-4 text-muted-foreground")}>
      <li>使用当前账户的余额，发送消息按用量计费</li>
      <li>自动配置模型和密钥，不用手动填写</li>
      <li>原有官方设置自动备份，随时可以还原</li>
    </ul>
  );
}

/** One assistant on the home page: status, one primary action, and a "⋯" menu. */
export function AssistantCard(props: AssistantProps) {
  const m = useAssistant(props);
  const { agent, name, s, catalog } = m;
  const short = shortName(agent);
  const versions = m.tool && !m.task?.busy && (m.tool.cliInstalled || m.tool.guiInstalled) ? (
    <ToolVersions tool={m.tool} catalog={catalog} disabled={m.off}
      windows={!!m.state?.os?.toLowerCase().startsWith("windows")}
      onUpdate={mode => m.act("update-tool", agent, mode)} />
  ) : null;
  const openDetail = (tab: DetailTab) => m.onOpenDetail?.(agent, tab);
  const actionCta = !m.desktopReady && !m.desktopInstallPrimary && !m.firstInstall;
  // A model the tier no longer serves must be replaced before either app opens.
  const { replacing } = m;
  const menuItems: { label: string; icon: IconComponent; run: () => void; disabled?: boolean; destructive?: boolean; sep?: boolean }[] = [];
  if (m.onOpenDetail) menuItems.push({ label: "助手详情", icon: PanelRight, run: () => openDetail("models") });
  // Changing the model goes straight to the chooser: Claude's desktop picker,
  // or Codex's model list.
  if (m.ready && agent === "claude" && catalog && m.desktopModels.length > 0 && m.onSelectModel) {
    menuItems.push({ label: "更换桌面模型", icon: Cpu, run: () => m.setDesktopPickerOpen(true), disabled: m.off || !!m.unknownTier || !!m.task?.busy });
  } else if (m.ready && m.onOpenModels) {
    menuItems.push({ label: "更换模型", icon: Cpu, run: () => m.onOpenModels?.(agent), disabled: m.busy || m.unavailable });
  }
  if (m.cliReady && !(actionCta && m.action === "launch") && !m.offerCLI) {
    menuItems.push({ label: "在命令行中打开", icon: SquareTerminal, run: () => m.act("launch", agent), disabled: m.off || m.checking || (m.primaryBusy && !m.cliUsableWhileGuiInstalls) || replacing });
  } else if (m.tool?.cliProbeFailed && !actionCta) {
    menuItems.push({ label: "重新检查版本", icon: RefreshCw, run: () => m.act("check-updates"), disabled: m.off || !!m.task?.busy });
  } else if (m.canLaunch && !m.cliReady && !m.checking && !actionCta) {
    menuItems.push({ label: "安装命令行", icon: Download, run: () => m.act("install-suite", agent), disabled: m.off || !!m.task?.busy });
  }
  if (m.showCheck && !m.disabled) {
    menuItems.push({ sep: true, label: "检查连接（免费）", icon: Activity, run: () => (m.local ? m.act("refresh") : m.act("check", agent)), disabled: m.off || (!!m.task?.busy && !m.cliUsableWhileGuiInstalls) });
  }
  if (m.ready && !m.disabled) {
    menuItems.push({ label: "测试模型回复（按量计费）", icon: MessageSquare, run: () => m.act("test-chat", agent), disabled: m.off || (!!m.task?.busy && !m.cliUsableWhileGuiInstalls) });
  }
  if (m.onOpenDetail && m.tool && (m.tool.cliInstalled || m.tool.guiInstalled)) menuItems.push({ label: "版本与组件", icon: RefreshCw, run: () => openDetail("versions") });
  if (m.tool?.guiInstalled && !m.tool.guiExternal && m.state?.os?.toLowerCase().startsWith("windows") && !m.repairWindows) {
    menuItems.push({ label: "检查桌面版启动项", icon: Wrench, run: () => m.act("check-registration", agent), disabled: m.off || !!m.task?.busy });
  }
  if (s?.configured) menuItems.push({ sep: true, label: `仅还原 ${short} 的设置…`, icon: RotateCcw, run: () => m.act("restore", agent), disabled: m.off || !!m.task?.busy, destructive: true });

  // The page has one solid button; its class lets tests and styles find it.
  const solid = (want: boolean) => (want && !!m.emphasize && !m.demotePrimary
    ? { variant: "primary" as const, className: "primary" }
    : { variant: "secondary" as const });
  const attention = m.status.tone === "warn" || m.status.tone === "bad";

  return (
    <article aria-label={name} className="flex flex-col gap-3 px-5 py-3.5">
      <div className="flex flex-wrap items-center gap-3">
        <div className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-surface-2 ring-1 ring-border">
          <BrandIcon agent={agent} size={22} />
        </div>
        <div className="min-w-0 flex-1 basis-48">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className={cn(typeClass("title"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
              {short}
            </h3>
            {m.recommended && (
              <Badge variant="solid" color="accent" size="compact">推荐先装</Badge>
            )}
            {m.showPayer && <PayerPill s={s} state={m.state} detail={m.payerDetail} />}
          </div>
          <p className={cn(typeClass("body"), "m-0 mt-0.5 flex items-start gap-1.5 text-muted-foreground")}>
            <span className={cn("mt-[0.45em] size-1.5 shrink-0 rounded-full", toneDot[m.status.tone])} aria-hidden="true" />
            <span className="sr-only">{m.status.tone === "ok" ? "正常" : m.status.tone === "warn" ? "需要处理" : m.status.tone === "bad" ? "暂时用不了" : "提示"}：</span>
            <span className="min-w-0 break-words">{m.status.text}</span>
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          {m.firstInstall && (
            <>
              <Button
                {...solid(true)}
                leadingIcon={m.state?.authorized ? Download : ArrowUpRight}
                disabled={m.off}
                onClick={() => m.act(m.state?.authorized ? "connect" : "switch-account", agent)}
              >
                {m.retryConnection ? "重试安装并接上" : m.state?.authorized ? "安装并接上" : "登录并安装"}
                <span className="sr-only"> · {name}</span>
              </Button>
              <Button variant="ghost" leadingIcon={Download} disabled={m.off} onClick={() => m.act("install-suite", agent)}>
                仅安装<span className="sr-only"> · {name}</span>
              </Button>
            </>
          )}
          {m.desktopReady && (replacing && m.onOpenModels ? (
            <Button {...solid(true)} leadingIcon={Cpu} className={cn("min-w-[7.5rem]", solid(true).className)}
              disabled={m.busy || m.unavailable} onClick={() => m.onOpenModels?.(agent)}>
              选择其他模型<span className="sr-only"> · {name}</span>
            </Button>
          ) : m.pendingSync && catalog?.desktop_model ? (
            <Button
              {...solid(true)}
              leadingIcon={RefreshCw}
              disabled={m.off || m.retryDisabled}
              onClick={() => m.act("launch-gui", agent)}
            >
              {m.syncPrompt.action}<span className="sr-only"> · {name}</span>
            </Button>
          ) : (
            <Button
              {...solid(m.canPick || (!!m.emphasize && !attention))}
              className={cn("min-w-[7.5rem]", solid(m.canPick || (!!m.emphasize && !attention)).className)}
              leadingIcon={Play}
              title={m.noCompatible ? "当前档位暂无兼容的桌面模型，请先换个档位或用命令行打开" : undefined}
              disabled={m.off || m.launch === "checking" || (!!m.task?.busy && !m.updatingOnlyCLI) || (agent === "claude" && (m.blockDesktop || m.noCompatible))}
              onClick={() => (m.canPick ? m.setDesktopPickerOpen(true) : m.act("launch-gui", agent))}
            >
              {m.launch === "checking" ? "正在核对模型…" : m.canPick ? "先选桌面模型" : m.launch === "failed" || m.launch === "unknown" ? "重新打开 Claude" : `打开 ${short}`}
              <span className="sr-only"> · {name}</span>
            </Button>
          ))}
          {m.desktopInstallPrimary && !m.rawError && (
            <Button {...solid(!!m.emphasize)} leadingIcon={Download} disabled={m.off || !!m.task?.busy} onClick={() => m.act("install-suite", agent)}>
              安装桌面版<span className="sr-only"> · {name}</span>
            </Button>
          )}
          {(actionCta || m.offerCLI || (m.desktopInstallPrimary && m.cliReady)) && (
            <Button
              {...(actionCta && !m.canLaunch ? solid(true) : actionCta ? solid(!!m.emphasize) : { variant: (m.offerCLI ? "ghost" : "secondary") as "ghost" | "secondary" })}
              aria-busy={m.primaryBusy || undefined}
              leadingIcon={m.primaryLeadingIcon}
              disabled={m.off || m.checking || m.primaryBusy || !s || (s.state === "checking" && !m.local)}
              onClick={() => m.act(m.action, agent)}
            >
              {m.label}
              <span className="sr-only"> · {name}</span>
            </Button>
          )}
          {menuItems.length > 0 && (
            <DropdownMenu size="compact">
              <DropdownTrigger
                render={
                  <Button variant="ghost" size="compact" aria-label={`更多操作 · ${name}`}>
                    <MoreHorizontal size={16} aria-hidden="true" />
                  </Button>
                }
              />
              <DropdownContent align="end" sideOffset={6} className="w-60">
                {menuItems.map((item, index) => (
                  <div key={item.label} className="contents">
                    {item.sep && index > 0 && <DropdownSeparator />}
                    <MenuItem index={index} icon={item.icon} label={item.label} disabled={item.disabled} destructive={item.destructive} onSelect={item.run} />
                  </div>
                ))}
              </DropdownContent>
            </DropdownMenu>
          )}
        </div>
      </div>

      {m.firstInstall && (
        <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>
          {(m.state?.authorized ? "" : "先在浏览器登录，返回后") + "自动安装缺少的组件并备份原设置。系统可能会请求安装权限。"}
        </p>
      )}
      {!m.firstInstall && <FirstInstallInfo m={m} />}
      {agent === "codex" && m.desktopReady && /mac|darwin/i.test(m.state?.os ?? "") && !attention && m.status.tone !== "ok" && (
        <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>若从程序坞打开提示缺少密钥，请从这里打开。</p>
      )}
      <Installing m={m} />
      <ErrorBox m={m} />
      <TaskStatus m={m} />
      {versions}
      <DesktopPicker m={m} inline />
      {m.feedback?.operation === "sync-catalog" && (
        <div className="rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70">
          <SwitchMessage feedback={m.feedback} onRetry={m.onRetry} disabled={m.retryDisabled} />
        </div>
      )}
      {m.modelFeedback && (
        <div className="rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70">
          <SwitchMessage feedback={m.modelFeedback} onRetry={m.onRetry} disabled={m.retryDisabled} />
        </div>
      )}
      <WindowsWorkspace m={m} always={false} />
    </article>
  );
}

function Section({ title, note, action, children }: { title: string; note?: string; action?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <section aria-label={title} className="flex flex-col gap-2.5 border-b border-border/70 px-5 py-4 last:border-b-0">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <h3 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>{title}</h3>
          {note && <p className={cn(typeClass("caption"), "m-0 mt-0.5 text-muted-foreground")}>{note}</p>}
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}

/** The readable name of a model, falling back to its id. */
function modelName(catalog: AssistantModel["catalog"], id?: string) {
  return (catalog?.models ?? []).find(model => model.id === id)?.display_name || id || "";
}

function ClaudeCliModel({ m }: { m: AssistantModel }) {
  const { catalog, onSelectModel } = m;
  if (!(m.ready && m.agent === "claude" && catalog?.enabled && onSelectModel)) return null;
  const cnAlts = catalog.cn_alternatives ?? [];
  const activeModel = catalog.active_model || catalog.default_model;
  const isCn = catalog.claude_mode === "cn";
  const choiceDisabled = m.off || !!m.task?.busy || m.disabled || m.recovering;
  if (!cnAlts.length) {
    if (!activeModel) return null;
    return (
      <Section title="命令行" note="自动使用当前档位最新的 Claude 主力模型">
        <span className={cn(typeClass("body"), "truncate text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }} title={activeModel}>{modelName(catalog, activeModel)}</span>
        <SwitchMessage feedback={m.modelFeedback} onRetry={m.onRetry} disabled={m.retryDisabled} />
      </Section>
    );
  }
  return (
    <Section
      title="命令行"
      note={isCn ? `所有任务都用 ${modelName(catalog, activeModel)}，更省钱` : "按任务自动选用 Sonnet / Opus / Haiku"}
      action={
        <div data-claude-mode-switcher role="group" aria-label="Claude Code 模型模式" className="flex items-center gap-0.5 rounded-lg bg-surface-2 p-0.5 ring-1 ring-border/70">
          {([["native", "原版 Claude"], ["cn", "国产省钱"]] as const).map(([mode, text]) => {
            const active = mode === "cn" ? isCn : !isCn;
            const target = m.modelChoice?.mode === mode && (mode === "native" || !isCn);
            return (
              <button
                key={mode}
                type="button"
                aria-pressed={active}
                aria-busy={m.switching && target || undefined}
                disabled={choiceDisabled}
                onClick={() => {
                  if (active) return;
                  onSelectModel("claude", mode === "cn" ? { mode: "cn", model: cnAlts[0].id } : { mode: "native" });
                }}
                className={cn(
                  "flex h-7 items-center justify-center rounded-md px-3 whitespace-nowrap active:scale-[0.97] aria-busy:ring-1 aria-busy:ring-primary disabled:not-aria-busy:opacity-50",
                  typeClass("caption"),
                  active ? "choice-active" : "choice-idle",
                )}
                style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
              >
                <SwitchLabel spin={m.modelFeedback?.phase === "slow" && target}>{text}</SwitchLabel>
              </button>
            );
          })}
        </div>
      }
    >
      <SwitchMessage feedback={m.modelFeedback} onRetry={m.onRetry} disabled={m.retryDisabled} />
      {isCn && cnAlts.length > 1 && (
        <div className="flex flex-wrap items-center gap-1" aria-label="选择国产平替模型">
          {cnAlts.slice(0, 4).map((alt) => {
            const picked = alt.id === activeModel;
            return (
              <button
                key={alt.id}
                type="button"
                aria-pressed={picked}
                aria-busy={m.switching && m.modelChoice?.model === alt.id || undefined}
                disabled={choiceDisabled}
                onClick={() => {
                  if (!picked) onSelectModel("claude", { mode: "cn", model: alt.id });
                }}
                className={cn(
                  "rounded-md border px-2 py-0.5 active:scale-[0.97] aria-busy:ring-1 aria-busy:ring-primary disabled:not-aria-busy:opacity-50",
                  typeClass("caption"),
                  picked ? "choice-active" : "border-[var(--control-border)] choice-idle",
                )}
              >
                <SwitchLabel spin={m.modelFeedback?.phase === "slow" && m.modelChoice?.model === alt.id}>{alt.display_name || alt.id}</SwitchLabel>
              </button>
            );
          })}
        </div>
      )}
    </Section>
  );
}

/**
 * The parts of an assistant that used to crowd the home card: models,
 * components and versions, connection checks, account and restore.
 */
export function AssistantDetail(props: AssistantProps & { tab: DetailTab; onSwitchAccount?: () => void }) {
  const m = useAssistant(props);
  const { agent, name, s, tool, catalog } = m;
  const { tab } = props;
  const short = shortName(agent);

  if (tab === "models") {
    return (
      <div className="flex flex-col">
        <div className="border-b border-border/70 px-5 pt-4 pb-1">
          <h3 className={cn(typeClass("caption"), "m-0 text-muted-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>默认模型</h3>
        </div>
        {m.ready && agent === "claude" && catalog && m.onSelectModel && (
          <Section title="桌面版" note="每个档位分别记住你的选择，高价模型第一次打开前会确认价格">
            <DesktopPicker m={m} inline={false} bare />
          </Section>
        )}
        <ClaudeCliModel m={m} />
        {m.ready && agent === "codex" && catalog?.enabled && (catalog.active_model || catalog.default_model) && (
          <Section title="默认模型" note="在下方清单里更换；所选模型在当前档位可用时会一直保留">
            <span className={cn(typeClass("body"), "truncate text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}
              title={catalog.active_model || catalog.default_model}>{modelName(catalog, catalog.active_model || catalog.default_model)}</span>
            <SwitchMessage feedback={m.modelFeedback} onRetry={m.onRetry} disabled={m.retryDisabled} />
          </Section>
        )}
        {m.ready && agent === "codex" && catalog?.needs_replacement && (
          <div className="px-5 py-3"><CodexReplacement m={{ ...m, onOpenModels: undefined }} /></div>
        )}
        {!m.ready && (
          <p className={cn(typeClass("body"), "m-0 px-5 py-4 text-muted-foreground")}>接上 {short} 后，这里会显示它正在用的模型。</p>
        )}
      </div>
    );
  }

  if (tab === "versions") {
    const checkingUpdates = !!m.state?.toolUpdates?.checking;
    return (
      <div className="flex flex-col">
        <Section
          title="组件"
          note="桌面版、命令行分别安装和更新，互不影响。"
          action={
            <Button variant="tertiary" size="compact" loading={checkingUpdates} leadingIcon={checkingUpdates ? undefined : RefreshCw}
              disabled={m.busy || m.unavailable || checkingUpdates} onClick={() => m.act("check-updates")}>
              {checkingUpdates ? "正在检查" : "检查更新"}
            </Button>
          }
        >
          <ul className="m-0 flex list-none flex-col p-0" aria-label={`${name} 组件`}>
            <ComponentRow
              icon={Monitor}
              label="桌面版"
              installed={!!tool?.guiInstalled}
              version={tool?.guiVersion}
              registrationIssue={tool?.guiRegistrationIssue}
              probeFailed={tool?.guiProbeFailed}
              available={tool?.guiAvailable ?? true}
              pending={!tool || m.guiChecking}
              installing={!!m.task?.busy && !tool?.guiInstalled}
              install={m.needsDesktop && !m.task?.busy && !m.rawError ? { name, disabled: m.off, onClick: () => m.act("install-suite", agent) } : undefined}
            />
            <ComponentRow
              icon={SquareTerminal}
              label="命令行"
              installed={!!tool?.cliInstalled}
              version={tool?.cliVersion}
              probeFailed={tool?.cliProbeFailed}
              pending={m.pending}
              installing={!!m.task?.busy && !tool?.cliInstalled}
              install={m.canLaunch && !m.cliReady && !tool?.cliProbeFailed && !m.checking && !m.task?.busy ? { name, disabled: m.off, onClick: () => m.act("install-suite", agent) } : undefined}
            />
          </ul>
          {tool?.updateAvailable && (
            <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>{["可升级", formatToolUpdateTarget(tool)].filter(Boolean).join(" ")}</p>
          )}
          {tool && !m.task?.busy && (tool.cliInstalled || tool.guiInstalled) && (
            <ToolVersions tool={tool} catalog={catalog} disabled={m.off} details
              windows={!!m.state?.os?.toLowerCase().startsWith("windows")}
              onUpdate={mode => m.act("update-tool", agent, mode)} />
          )}
          <Installing m={m} />
          <ErrorBox m={m} />
          <TaskStatus m={m} />
          {m.retryConnection && (
            <div className="flex justify-end">
              <Button variant="primary" size="compact" leadingIcon={Download} disabled={m.off} onClick={() => m.act("connect", agent)}>
                重试安装并接上<span className="sr-only"> · {name}</span>
              </Button>
            </div>
          )}
        </Section>
        {m.windowsClaude && tool?.guiInstalled && (
          <div className="px-5 py-4"><WindowsWorkspace m={m} always /></div>
        )}
      </div>
    );
  }

  const accountLine = s?.configured
    ? (s.accountLabel || s.workspaceLabel ? [s.workspaceLabel, s.accountLabel, s.balanceText].filter(Boolean).join(" · ") : "付费账户待确认")
    : "还没接上";
  return (
    <div className="flex flex-col">
      <Section title="付费账户" note={accountLine}
        action={
          <Button variant="tertiary" size="compact" leadingIcon={UserRound} disabled={m.off || !!m.task?.busy}
            onClick={() => (props.onSwitchAccount ? props.onSwitchAccount() : m.act("switch-account", agent))}>
            只切换 {short} 的账号
          </Button>
        }
      />
      {m.showCheck && (
        <Section title="检查连接" note="只检查登录和网络，不发送消息，不扣费。"
          action={
            <Button variant="tertiary" size="compact" leadingIcon={Activity}
              title="只检查登录和网络，不扣费"
              disabled={m.off || (!!m.task?.busy && !m.cliUsableWhileGuiInstalls) || m.disabled}
              onClick={() => (m.local ? m.act("refresh") : m.act("check", agent))}>
              免费检查<span className="sr-only"> · {name}</span>
            </Button>
          }
        />
      )}
      {m.ready && (
        <Section title="测试模型回复"
          note={agent === "claude" ? "用命令行模型发一条短消息，确认后按实际用量计费。不能确认桌面版是否已加载模型。" : "发一条极短的真实对话验证模型响应，确认后按实际用量计费。"}
          action={
            <Button variant="tertiary" size="compact" leadingIcon={MessageSquare}
              disabled={m.off || (!!m.task?.busy && !m.cliUsableWhileGuiInstalls) || m.disabled}
              onClick={() => m.act("test-chat", agent)}>
              发送测试消息…<span className="sr-only"> · {name}</span>
            </Button>
          }
        />
      )}
      {s && !m.ready && !m.firstInstall && (
        <Section title="当前状态" note={m.status.text}
          action={
            <Button variant="primary" size="compact" leadingIcon={m.primaryLeadingIcon}
              disabled={m.off || m.checking || m.primaryBusy || (s.state === "checking" && !m.local)}
              onClick={() => m.act(m.action, agent)}>
              {m.label}<span className="sr-only"> · {name}</span>
            </Button>
          }
        >
          <Badge variant="dot" color={statusBadgeColor(m.status.tone)} size="compact">{s.badge}</Badge>
        </Section>
      )}
      <Section title="遇到问题" note="可以直接联系客服，或把问题报告复制给客服。"
        action={
          <div className="flex flex-wrap gap-1.5">
            <Button variant="tertiary" size="compact" leadingIcon={LifeBuoy} disabled={m.busy || m.unavailable} onClick={() => m.act("support")}>联系客服</Button>
            {m.onCopyReport && <Button variant="tertiary" size="compact" leadingIcon={Copy} disabled={m.busy || m.unavailable} onClick={m.onCopyReport}>复制问题报告</Button>}
            {m.onOpenDiagnostics && <Button variant="ghost" size="compact" onClick={m.onOpenDiagnostics}>查看详细诊断</Button>}
          </div>
        }
      />
      {s?.configured && (
        <Section title={`仅还原 ${short}`} note={`恢复接上AI 之前的设置，另一个助手和本机登录不受影响。`}
          action={
            <Button variant="tertiary" size="compact" leadingIcon={RotateCcw} disabled={m.off || !!m.task?.busy} onClick={() => m.act("restore", agent)}>
              仅还原 {short}
            </Button>
          }
        />
      )}
    </div>
  );
}
