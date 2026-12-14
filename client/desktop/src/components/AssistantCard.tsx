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
  Download,
  Loader2,
  MessageSquare,
  Monitor,
  Play,
  SquareTerminal,
  Wrench,
} from "lucide-react";
import { Badge, type BadgeColor } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { FluidHoverHighlight } from "@/components/fluid-hover-highlight";
import { BrandIcon } from "@/components/BrandIcon";
import { InstallSteps } from "@/components/InstallSteps";
import { useFluidHover } from "@/hooks/use-fluid-hover";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import type { IconComponent } from "@/lib/icon-context";
import { useShape } from "@/lib/shape-context";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import { formatToolUpdateTarget, hasLocalConnection, type Action, type Agent, type DesktopState } from "@/lib/desktop";

const SpinningLoader: IconComponent = ({ className, ...props }) => (
  <Loader2 {...props} className={cn(className, "animate-spin")} />
);

type Tool = NonNullable<DesktopState["tools"]>[number];

const TIER_HINTS: Record<string, string> = {
  economy: "价格最低，适合日常问答与轻度任务",
  balanced: "价格和速度都不错，大多数人用这个",
  stable: "很少卡顿，适合赶时间或重要复杂任务",
  省钱: "价格最低，适合日常问答与轻度任务",
  均衡: "价格和速度都不错，大多数人用这个",
  优选: "很少卡顿，适合赶时间或重要复杂任务",
  稳定: "很少卡顿，适合赶时间或重要复杂任务",
};

function statusBadgeColor(state?: string, checking?: boolean): BadgeColor {
  if (checking) return "gray";
  switch (state) {
    case "ok":
      return "green";
    case "checking":
    case "expired":
    case "offline":
    case "conflict":
      return "amber";
    case "broken":
    case "disabled":
      return "red";
    default:
      return "gray";
  }
}

// Nothing is missing before the engine has finished its first probe.
export function missingTool(tool: Tool | undefined): boolean {
  return (
    !!tool &&
    tool.inspected !== false &&
    (!tool.cliInstalled || (tool.guiAvailable && tool.guiInspected !== false && !tool.guiInstalled))
  );
}

function ComponentRow({
  icon: Icon,
  label,
  installed,
  version,
  available = true,
  pending = false,
  installing = false,
  install,
}: {
  icon: typeof Monitor;
  label: string;
  installed: boolean;
  version?: string;
  available?: boolean;
  pending?: boolean;
  installing?: boolean;
  // Shown in place of "待安装" when this component can be installed on its own.
  install?: { name: string; disabled: boolean; onClick: () => void };
}) {
  return (
    <li className="flex min-h-9 items-center justify-between gap-3 border-b border-border/60 py-1.5 last:border-b-0">
      <div className="flex items-center gap-2 text-muted-foreground">
        <Icon size={14} strokeWidth={1.75} aria-hidden="true" className={installed && !pending ? "text-foreground" : ""} />
        <span className={cn(typeClass("body"), installed && !pending ? "text-foreground" : "text-muted-foreground")}>
          {label}
        </span>
      </div>
      <div className="flex items-center">
        {pending ? (
          <span
            aria-label="检测中"
            className="inline-block h-4 w-16 animate-pulse rounded bg-hover"
          />
        ) : installed ? (
          <Badge variant="ghost" color="green" size="compact">
            {version || "已安装"}
          </Badge>
        ) : installing ? (
          <Badge variant="ghost" color="amber" size="compact">
            安装中…
          </Badge>
        ) : install ? (
          <Button
            variant="ghost"
            size="compact"
            leadingIcon={Download}
            disabled={install.disabled}
            onClick={install.onClick}
          >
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

function TierSelector({
  agent,
  name,
  tier,
  tiers,
  tierLocked = false,
  tierLockReason,
  disabled,
  feedback,
  onRetry,
  recoveryDisabled,
  onSwitchTier,
}: {
  agent: Agent;
  name: string;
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

  if (tierLocked) {
    return (
      <div
        data-tier-locked
        className="flex flex-col gap-1.5 rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 min-w-0">
            <span className={cn(typeClass("caption"), "text-muted-foreground")}>
              当前线路{activeLabel ? ` · ${activeLabel}` : ""}
            </span>
            {activeTier?.discount && (
              <span className={cn(typeClass("micro"), "rounded bg-background px-1.5 py-0.5 tabular-nums text-muted-foreground ring-1 ring-border/70")}>
                {activeTier.discount}
              </span>
            )}
          </div>
          <Badge variant="solid" color="gray" size="compact">
            团队已锁定
          </Badge>
        </div>
        <p className={cn(typeClass("micro"), "m-0 text-muted-foreground")}>
          {tierLockReason || "团队已锁定默认线路，如需调整请联系管理员。"}
        </p>
        {feedback && <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={recoveryDisabled} />}
      </div>
    );
  }

  if (list.length <= 1 || !onSwitchTier) {
    return activeLabel ? <div className="flex items-center justify-between gap-2 rounded-lg bg-surface-2 px-3 py-2 text-xs"><span>当前线路</span><strong>{activeLabel}</strong></div> : null;
  }

  return (
    <div className="flex flex-col gap-1.5 rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 min-w-0">
          <span className={cn(typeClass("caption"), "text-muted-foreground")}>当前线路</span>
          {activeTier?.discount && (
            <span className={cn(typeClass("micro"), "rounded bg-background px-1.5 py-0.5 tabular-nums text-muted-foreground ring-1 ring-border/70")}>
              {activeTier.discount}
            </span>
          )}
        </div>
        {activeTier?.recommended && (
          <Badge variant="solid" color="accent" size="compact">
            推荐
          </Badge>
        )}
      </div>
      <div
        ref={containerRef}
        role="group"
        aria-label={`${name} 线路档位`}
        className="relative flex items-center gap-0.5 rounded-lg bg-background p-0.5 ring-1 ring-border/70"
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
                "relative z-10 flex h-7 flex-1 items-center justify-center rounded-md px-2 whitespace-nowrap active:scale-[0.97] aria-busy:ring-1 aria-busy:ring-primary disabled:not-aria-busy:opacity-50",
                typeClass("caption"),
                active
                  ? "choice-active"
                  : "choice-idle",
              )}
              style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
            >
              <SwitchLabel spin={target && feedback?.phase === "slow"}>{t.label}</SwitchLabel>
            </button>
          );
        })}
      </div>
      <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={recoveryDisabled} fallback={unknown ? "正在确认当前线路" : hint} />
      <p className={cn(typeClass("micro"), "m-0 text-muted-foreground")}>
        切换后，此助手的后续请求按新线路计费
      </p>
    </div>
  );
}

export function AssistantCard({
  agent,
  name,
  description,
  state,
  busy,
  feedback,
  onRetry,
  unavailable,
  cancelling,
  recommended = false,
  demotePrimary = false,
  act,
  cancelInstall,
  onSwitchTier,
  onSelectModel,
  onOpenModels,
}: {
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
  act: (action: Action, agent?: Agent) => void;
  cancelInstall: (agent?: Agent) => void;
  onSwitchTier?: (agent: Agent, tier: string) => void;
  onSelectModel?: (agent: Agent, opts: { model?: string; mode?: "native" | "cn" | "desktop"; tier?: string }) => void;
  onOpenModels?: (agent: Agent) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const [desktopPickerOpen, setDesktopPickerOpen] = useState(false);
  const s = state?.statuses?.find((item) => item.agent === agent);
  const tool = state?.tools?.find((item) => item.agent === agent);
  const task = state?.installTasks?.find((item) => item.agent === agent);
  const switching = switchPending(feedback);
  const recovering = feedback?.phase !== "done" && (feedback?.operation === "check-tier" || feedback?.operation === "sync-catalog");
  const currentCatalog = state?.catalogs?.[agent];
  // A confirmed tier with only a pending GUI write can finish syncing at launch.
  // This is also where the engine can ask before replacing an old configuration.
  const blockDesktop = recovering && !(feedback.operation === "sync-catalog" && currentCatalog?.gui_model_pending);
  const unknownTier = blockDesktop && feedback?.choice.kind === "tier";
  const catalog = unknownTier ? undefined : currentCatalog ?? (switching ? feedback?.previousCatalog : undefined);
  useEffect(() => {
    setDesktopPickerOpen(false);
  }, [catalog?.tier]);
  const desktopModels = agent === "claude" ? getDesktopCompatibleModels(catalog) : [];
  const catalogTier = catalog?.tier_label || s?.tiers?.find(t => t.name === catalog?.tier)?.label || TIER_SHORT_LABELS[catalog?.tier || ""];
  const appliedModel = feedback?.choice.kind === "model" && feedback.operation === "apply" ? feedback : undefined;
  const desktopFeedback = appliedModel?.choice.kind === "model" && appliedModel.choice.mode === "desktop" ? appliedModel : undefined;
  const modelFeedback = desktopFeedback ? undefined : appliedModel;
  const modelChoice = modelFeedback?.choice.kind === "model" ? modelFeedback.choice : undefined;
  const retryDisabled = busy || unavailable || !!task?.busy;
  const checking = tool?.inspected === false;
  // The desktop-app check finishes seconds after the CLI one.
  const windowsClaude = agent === "claude" && state?.os?.toLowerCase().startsWith("windows");
  const guiChecking = !tool || tool.guiInspected === false || (checking && !tool.guiInstalled);
  const needsInstall = missingTool(tool) && !tool?.cliInstalled && !tool?.guiInstalled;
  const needsDesktop = !guiChecking && !!tool?.cliInstalled && tool.guiAvailable && !tool.guiInstalled;
  const ready = s?.state === "ok";
  const local = hasLocalConnection(s);
  const canLaunch = ready || local;
  const missing = s?.state === "nocli" && !local && !tool?.guiInstalled;
  const cliReady = canLaunch && !checking && (tool?.cliInstalled ?? s?.installed ?? ready);
  const verify = s?.state === "withdrawn";
  const disabled = s?.state === "disabled";
  const expired = s?.state === "expired";
  const stopped = s?.state === "stopped";
  const needsRepair = !local && ["broken", "offline", "conflict"].includes(s?.state ?? "");
  // GUI-first: once connected on macOS/Windows, the primary CTA opens or installs
  // the official desktop app while keeping the CLI terminal one click away.
  const action: Action =
    expired ? "switch-account" : stopped ? "open-web" : verify ? "refresh" : needsInstall || missing || (canLaunch && !cliReady)
      ? "install-suite"
      : canLaunch
        ? "launch"
        : needsRepair
          ? "repair"
          : state?.authorized
            ? "connect"
            : "switch-account";
  const cliUsableWhileGuiInstalls = cliReady && !!task?.busy && tool?.cliInstall?.status !== "running";
  const label = expired ? "重新授权" : stopped ? "查看账户" : verify ? "重新检查权限" : task?.busy && !cliUsableWhileGuiInstalls
    ? "正在安装…"
    : checking
      ? "正在检测"
      : disabled
        ? "账户暂不可用"
        : needsInstall
          ? "安装应用"
          : canLaunch
            ? cliReady ? "打开命令行" : "安装命令行"
            : missing
              ? "安装助手"
              : needsRepair
                ? "一键修复"
                : state?.authorized
                  ? "接上助手"
                  : "登录并接上";
  const running = tool?.guiInstall?.status === "running" ? tool.guiInstall : tool?.cliInstall;
  const failure = tool?.cliInstall?.failure || tool?.guiInstall?.failure;
  const off = busy || unavailable || !!switching;
  const updatingOnlyCLI = tool?.cliInstall?.status === "running" && tool.guiInstall?.status !== "running";
  const desktopReady = canLaunch && !guiChecking && !!tool?.guiInstalled;
  const desktopInstallPrimary = canLaunch && needsDesktop && !task?.busy;
  const pending = !tool || checking;
  const showCheck = !verify && !!s && !missing && !needsInstall && s.state !== "none";
  const primaryBusy = !!task?.busy && !cliUsableWhileGuiInstalls;
  const primaryLeadingIcon = primaryBusy || checking
    ? SpinningLoader
    : canLaunch
      ? SquareTerminal
      : missing || needsInstall
        ? Download
        : needsRepair
          ? Wrench
          : ArrowUpRight;

  const isPrimaryCta = !desktopReady && !desktopInstallPrimary && !demotePrimary;
  // The connection flow installs missing components and configures the model.
  // Keep standalone installation available, including when a repair is pending.
  const firstInstall = action === "install-suite" && !s?.configured &&
    !task?.busy && !checking && !disabled && (missing || s?.state === "none");
  const retryConnection = firstInstall && !!state?.authorized && !!(task?.error || task?.cancelled);
  const retryUpdate = task?.component === "update";
  const rawError = !task?.busy ? (task?.error || failure?.message || "") : "";
  const errorCode = failure?.nativeCode || failure?.code || "";
  const summaryModel = agent === "claude" ? catalog?.desktop_model : catalog?.active_model || catalog?.default_model;
  const compact = desktopReady && ready && !task?.busy && !rawError && !task?.cancelled &&
    task?.component !== "sync-pending" && !recovering && !catalog?.needs_replacement &&
    !catalog?.gui_model_pending && !(agent === "claude" && catalog && (!summaryModel || !catalog.gui_model_synced)) &&
    !(windowsClaude && tool?.workspace && tool.workspace.state !== "ready");
  const showDetails = !compact || expanded || desktopPickerOpen || !!feedback;
  const showErrorCode = !!errorCode && !rawError.toUpperCase().includes(errorCode.toUpperCase());

  return (
    <Elevated offset={2} shadowLevel={2} className="flex flex-col rounded-xl">
      <article aria-label={name} className="flex h-full flex-col">
        <Card className="flex h-full flex-col gap-4 rounded-xl p-5">
          <CardHeader className="p-0">
            <div className="flex items-start justify-between gap-3">
              <div className="flex items-center gap-3 min-w-0">
                <div className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-surface-2 ring-1 ring-border">
                  <BrandIcon agent={agent} size={22} />
                </div>
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <CardTitle className={cn(typeClass("title"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                      {name}
                    </CardTitle>
                    {recommended && (
                      <Badge variant="solid" color="accent" size="compact">
                        推荐先装
                      </Badge>
                    )}
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-2">
                    <Badge variant="dot" color={statusBadgeColor(s?.state, checking)} size="compact">
                      {local && s?.state !== "offline" ? "已配置" : checking && !s?.configured ? "正在检测" : agent === "claude" && ready ? "账户已连接" : (s?.badge ?? "正在检测")}
                    </Badge>

                  </div>
                </div>
              </div>
            </div>
            <CardDescription className={cn(typeClass("body"), "mt-2 min-h-[2.4rem] text-muted-foreground")}>
              {s?.note || (expired ? "授权已过期，请在网页核对账号和工作区后重新授权。"
                : stopped ? "此连接已停用，原配置仍保留。可前往账户查看设备状态。"
                : firstInstall
                ? (state?.authorized ? "" : "先在浏览器登录，返回后") + "自动安装缺少的组件并备份原设置。系统可能会请求安装权限。"
                : s?.configured && canLaunch ? "配置已保存在本机，发送消息需要联网。" : description)}
              {agent === "codex" && desktopReady && /mac|darwin/i.test(state?.os ?? "") && " 若从程序坞打开提示缺少密钥，请从这里打开。"}
            </CardDescription>
            {s?.configured && (
              <div className={cn(typeClass("caption"), "break-words text-muted-foreground")}>
                {s.accountLabel || s.workspaceLabel
                  ? ["费用归属", s.workspaceLabel, s.accountLabel, s.balanceText].filter(Boolean).join(" · ")
                  : "费用归属待确认"}
              </div>
            )}
            {compact && !showDetails && tool?.updateAvailable && (
              <span className={cn(typeClass("caption"), "text-muted-foreground")}>
                {["可升级", formatToolUpdateTarget(tool)].filter(Boolean).join(" ")}
              </span>
            )}
            {compact && !showDetails && (summaryModel || catalogTier) && (
              <p className={cn(typeClass("caption"), "break-words text-muted-foreground")}>
                {[catalogTier, summaryModel].filter(Boolean).join(" · ")}
              </p>
            )}
          </CardHeader>
          <div className="flex flex-wrap items-center gap-2">
            {firstInstall && (
              <Button
                className={cn("flex-1", !demotePrimary && "primary")}
                variant={demotePrimary ? "tertiary" : "primary"}
                leadingIcon={state?.authorized ? Download : ArrowUpRight}
                disabled={off}
                onClick={() => act(state?.authorized ? "connect" : "switch-account", agent)}
              >
                {retryConnection ? "重试安装并接上" : state?.authorized ? "安装并接上" : "登录并安装"}
                <span className="sr-only"> · {name}</span>
              </Button>
            )}
            {desktopReady && (() => {
              const needsPick = agent === "claude" && !!catalog && !catalog.desktop_model && !blockDesktop;
              const canPick = ready && needsPick && desktopModels.length > 0 && !!onSelectModel;
              const noCompatible = needsPick && desktopModels.length === 0;
              return (
                <Button
                  className="primary flex-1"
                  variant="primary"
                  leadingIcon={Play}
                  title={noCompatible ? "当前线路暂无兼容的桌面模型，请先切换线路或打开命令行" : undefined}
                  disabled={off || (!!task?.busy && !updatingOnlyCLI) || (agent === "claude" && (blockDesktop || noCompatible))}
                  onClick={() => (canPick ? setDesktopPickerOpen(true) : act("launch-gui", agent))}
                >
                  {canPick ? "先选桌面模型" : "打开桌面版"}
                  <span className="sr-only"> · {name}</span>
                </Button>
              );
            })()}
            {desktopInstallPrimary && !task?.error && (
              <Button
                className="primary flex-1"
                variant="primary"
                leadingIcon={Download}
                disabled={off || !!task?.busy}
                onClick={() => act("install-suite", agent)}
              >
                安装桌面版
                <span className="sr-only"> · {name}</span>
              </Button>
            )}
            {compact && !feedback && (
              <Button variant="tertiary" aria-expanded={showDetails} onClick={() => setExpanded(!expanded)}>
                {showDetails ? "收起" : "更多"}<span className="sr-only"> · {name}</span>
              </Button>
            )}
            {showDetails && <Button
              className={cn(!firstInstall && "flex-1", !firstInstall && isPrimaryCta && "primary")}
              variant={firstInstall ? "ghost" : isPrimaryCta ? "primary" : "tertiary"}
              aria-busy={primaryBusy || undefined}
              leadingIcon={primaryLeadingIcon}
              disabled={off || checking || primaryBusy || !s || disabled || (s.state === "checking" && !local)}
              onClick={() => act(action, agent)}
            >
              {firstInstall ? "仅安装" : label}
              <span className="sr-only"> · {name}</span>
            </Button>}
          </div>

          {showDetails && <CardContent className="flex flex-1 flex-col gap-3 p-0">
            {!pending && !guiChecking && tool?.cliInstalled && (tool.guiInstalled || !tool.guiAvailable) && !task?.busy ? (
              <details className="group">
                <summary className={cn(typeClass("caption"), "cursor-pointer text-muted-foreground hover:text-foreground")}>
                  {tool.updateAvailable ? "版本与可用更新" : "版本与安装信息"}
                </summary>
              <div
                aria-label={`${name} 组件`}
                className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-2/70 px-3 py-2 ring-1 ring-border/60"
              >
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
                  <span className={cn(typeClass("micro"), "inline-flex items-center gap-1 tabular-nums")}>
                    <SquareTerminal size={12} aria-hidden="true" className="text-foreground" />
                    命令行 <span className="font-mono text-foreground">{tool.cliVersion || "已装"}</span>
                  </span>
                  {tool.guiAvailable && (
                    <span className={cn(typeClass("micro"), "inline-flex items-center gap-1 tabular-nums")}>
                      <Monitor size={12} aria-hidden="true" className="text-foreground" />
                      桌面版 <span className="font-mono text-foreground">{tool.guiVersion || "已装"}</span>
                    </span>
                  )}
                </div>
                {tool.updateAvailable ? (
                  <Badge variant="solid" color="accent" size="compact">
                    {formatToolUpdateTarget(tool) ? `可升级 ${formatToolUpdateTarget(tool)}` : "可升级"}
                  </Badge>
                ) : (
                  <span className={cn(typeClass("micro"), "inline-flex items-center gap-1 text-success")}>
                    <CheckCircle2 size={12} aria-hidden="true" />
                    {windowsClaude ? "应用已安装" : "组件已就绪"}
                  </span>
                )}
              </div>
              {(tool.guiExternal || tool.cliExternal) && <p className={typeClass("caption")}>
                {[tool.guiExternal && "桌面版", tool.cliExternal && "命令行"].filter(Boolean).join("和")}由外部安装，请使用原渠道更新。
              </p>}
              </details>
            ) : (
              <ul className="m-0 flex flex-col p-0 list-none" aria-label={`${name} 组件`}>
                <ComponentRow
                  icon={SquareTerminal}
                  label="命令行"
                  installed={!!tool?.cliInstalled}
                  version={tool?.cliVersion}
                  pending={pending}
                  installing={!!task?.busy && !tool?.cliInstalled}
                />
                <ComponentRow
                  icon={Monitor}
                  label="桌面版"
                  installed={!!tool?.guiInstalled}
                  version={tool?.guiVersion}
                  available={tool?.guiAvailable ?? true}
                  pending={!tool || guiChecking}
                  installing={!!task?.busy && !tool?.guiInstalled}
                  install={
                    needsDesktop && !desktopInstallPrimary && !task?.busy
                      ? { name, disabled: off, onClick: () => act("install-suite", agent) }
                      : undefined
                  }
                />
              </ul>
            )}

            {!canLaunch && !expired && !stopped && !verify && !checking && !needsInstall && !missing && !needsRepair && !disabled && !task?.busy && !rawError && (
              <div className="flex flex-col gap-1.5 rounded-lg bg-surface-2/70 px-3 py-2.5 ring-1 ring-border/60">
                <span className={cn(typeClass("caption"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                  一键接上后自动完成
                </span>
                <ul className={cn(typeClass("micro"), "m-0 flex flex-col gap-1 pl-4 text-muted-foreground")}>
                  <li>使用当前工作区的余额，发送消息按用量计费</li>
                  <li>自动配置模型和密钥，不用手动填写</li>
                  <li>原有官方设置自动备份，随时可在「设置」一键恢复</li>
                </ul>
              </div>
            )}

            {windowsClaude && tool?.guiInstalled && !task?.busy && (
              <div className="flex flex-col gap-2 rounded-lg bg-surface-2 px-3 py-2">
                {tool.workspace && <p role="status" className={typeClass("caption")}>{tool.workspace.detail}</p>}
                <div className="flex flex-wrap gap-2">
                  <Button variant="ghost" size="compact" disabled={off} onClick={() => act("check-workspace", agent)}>检查工作区</Button>
                  {["disabled", "services"].includes(tool.workspace?.state ?? "") && (
                    <>
                      <p className={typeClass("caption")}>仅使用本机工作区时需要。启用可能需要管理员权限和重启，可稍后设置。</p>
                      <Button variant="secondary" size="compact" disabled={off} onClick={() => act("enable-workspace", agent)}>启用工作区组件</Button>
                    </>
                  )}
                </div>
              </div>
            )}

            {task?.busy && (
              <InstallSteps
                busy
                phase={running?.phase}
                source={running?.source}
                notice={running?.notice}
                line={task.line}
                action={
                  <Button variant="ghost" size="compact" disabled={cancelling} onClick={() => cancelInstall(agent)}>
                    取消安装
                  </Button>
                }
              />
            )}

            {rawError && (
              <div
                role="alert"
                className="flex flex-col gap-2 rounded-lg bg-destructive-light px-3 py-2.5 ring-1 ring-destructive/20"
              >
                <div className="flex items-start gap-2 text-destructive">
                  <AlertCircle size={15} strokeWidth={1.75} className="mt-0.5 shrink-0" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <p className={cn(typeClass("caption"), "m-0 text-destructive")} style={{ fontVariationSettings: fontWeights.semibold }}>
                      {rawError}
                    </p>
                    {showErrorCode && (
                      <p className={cn(typeClass("micro"), "mt-0.5 mb-0 font-mono text-destructive/80")}>
                        错误码：{errorCode}
                      </p>
                    )}
                  </div>
                </div>
                <div className="flex flex-wrap items-center justify-end gap-1.5 border-t border-destructive/15 pt-2">
                  <Button variant="ghost" size="compact" disabled={off} onClick={() => act("support")}>
                    查看诊断
                  </Button>
                  {!retryConnection && (
                    <Button variant="primary" size="compact" disabled={off} onClick={() => act(retryUpdate ? "update-tool" : "install-suite", agent)}>
                      {retryUpdate ? "重试更新" : "重试安装"}
                    </Button>
                  )}
                </div>
              </div>
            )}

            {!task?.busy && !rawError && task && (
              <div
                role="status"
                className={cn(
                  "flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70",
                  typeClass("caption"),
                  "text-muted-foreground",
                )}
              >
                <span className="inline-flex min-w-0 flex-1 items-center gap-1.5">
                  {!task.cancelled && <CheckCircle2 size={14} className="shrink-0 text-success" aria-hidden="true" />}
                  <span className="min-w-0">{task.line}</span>
                </span>
                {task.cancelled && !retryConnection && (
                  <Button variant="primary" size="compact" disabled={off} onClick={() => act(retryUpdate ? "update-tool" : "install-suite", agent)}>
                    {retryUpdate ? "重试更新" : "重试安装"}
                  </Button>
                )}
              </div>
            )}

            {ready && s && (s.tier || catalog?.tier || s.tiers?.length || s.tierLocked) ? (
              <TierSelector
                agent={agent}
                name={name}
                tier={s.tier || catalog?.tier}
                tiers={s.tiers}
                tierLocked={s.tierLocked}
                tierLockReason={s.tierLockReason}
                disabled={off || !!task?.busy || disabled || (recovering && feedback?.operation === "check-tier")}
                feedback={feedback?.choice.kind === "tier" && feedback.operation !== "sync-catalog" ? feedback : undefined}
                onRetry={onRetry}
                recoveryDisabled={retryDisabled}
                onSwitchTier={onSwitchTier}
              />
            ) : null}

            {feedback?.operation === "sync-catalog" && (
              <div className="rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70">
                <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={retryDisabled} />
              </div>
            )}

            {ready && agent === "claude" && catalog && onSelectModel && (
              <DesktopModelPicker
                key={catalog.tier}
                catalog={catalog}
                tierLabel={catalogTier}
                disabled={off || !!unknownTier || !!task?.busy}
                open={desktopPickerOpen}
                onOpenChange={setDesktopPickerOpen}
                pendingSyncAction={
                  feedback?.operation !== "sync-catalog" && catalog.gui_model_pending
                    ? {
                        label: catalog.desktop_model ? "已退出，重新同步并打开" : "重试同步",
                        disabled: retryDisabled,
                        onClick: () => act(catalog.desktop_model ? "launch-gui" : "sync-catalog", agent),
                      }
                    : undefined
                }
                feedback={desktopFeedback}
                onRetry={onRetry}
                recoveryDisabled={retryDisabled}
                onSelect={(model) => onSelectModel(agent, { mode: "desktop", model, tier: catalog.tier })}
              />
            )}
            {ready && agent === "claude" && catalog?.enabled && onSelectModel && (() => {
              const cnAlts = catalog.cn_alternatives ?? [];
              const activeModel = catalog.active_model || catalog.default_model;
              const isCn = catalog.claude_mode === "cn";
              if (cnAlts.length > 0) {
                const defaultCn = cnAlts[0].id;
                return (
                  <div
                    data-claude-mode-switcher
                    className="flex flex-col gap-1.5 rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className={cn(typeClass("caption"), "text-muted-foreground")}>命令行模型</span>
                      <div className="flex items-center gap-2 min-w-0">
                        {activeModel && (
                          <span className={cn(typeClass("micro"), "truncate font-mono text-foreground")}>
                            {activeModel}
                          </span>
                        )}
                        {onOpenModels && (
                          <Button
                            type="button"
                            variant="tertiary"
                            size="compact"
                            disabled={busy || unavailable}
                            onClick={() => onOpenModels("claude")}
                          >
                            更换模型
                          </Button>
                        )}
                      </div>
                    </div>
                    <div
                      role="group"
                      aria-label="Claude Code 模型模式"
                      className="flex items-center gap-0.5 rounded-lg bg-background p-0.5 ring-1 ring-border/70"
                    >
                      <button
                        type="button"
                        aria-pressed={!isCn}
                        aria-busy={switching && modelChoice?.mode === "native" || undefined}
                        disabled={off || !!task?.busy || disabled || recovering}
                        onClick={() => {
                          if (isCn) onSelectModel("claude", { mode: "native" });
                        }}
                        className={cn(
                          "flex h-7 flex-1 items-center justify-center rounded-md px-2 whitespace-nowrap active:scale-[0.97] aria-busy:ring-1 aria-busy:ring-primary disabled:not-aria-busy:opacity-50",
                          typeClass("caption"),
                          !isCn ? "choice-active" : "choice-idle",
                        )}
                        style={{ fontVariationSettings: !isCn ? fontWeights.semibold : fontWeights.normal }}
                      >
                        <SwitchLabel spin={modelFeedback?.phase === "slow" && modelChoice?.mode === "native"}>原版 Claude</SwitchLabel>
                      </button>
                      <button
                        type="button"
                        aria-pressed={isCn}
                        aria-busy={switching && !isCn && modelChoice?.mode === "cn" || undefined}
                        disabled={off || !!task?.busy || disabled || recovering}
                        onClick={() => {
                          if (!isCn) onSelectModel("claude", { mode: "cn", model: defaultCn });
                        }}
                        className={cn(
                          "flex h-7 flex-1 items-center justify-center rounded-md px-2 whitespace-nowrap active:scale-[0.97] aria-busy:ring-1 aria-busy:ring-primary disabled:not-aria-busy:opacity-50",
                          typeClass("caption"),
                          isCn ? "choice-active" : "choice-idle",
                        )}
                        style={{ fontVariationSettings: isCn ? fontWeights.semibold : fontWeights.normal }}
                      >
                        <SwitchLabel spin={modelFeedback?.phase === "slow" && !isCn && modelChoice?.mode === "cn"}>国产省钱</SwitchLabel>
                      </button>
                    </div>
                    <SwitchMessage feedback={modelFeedback} onRetry={onRetry} disabled={retryDisabled} fallback={
                      isCn ? `命令行默认及各档位均使用 ${activeModel}` : "命令行自动使用本档 Sonnet / Opus / Haiku 三档"
                    } />
                    {isCn && cnAlts.length > 1 && (
                      <div className="flex flex-wrap items-center gap-1 pt-0.5" aria-label="选择国产平替模型">
                        {cnAlts.slice(0, 4).map((alt) => {
                          const picked = alt.id === activeModel;
                          return (
                            <button
                              key={alt.id}
                              type="button"
                              aria-pressed={picked}
                              aria-busy={switching && modelChoice?.model === alt.id || undefined}
                              disabled={off || !!task?.busy || disabled || recovering}
                              onClick={() => {
                                if (!picked) onSelectModel("claude", { mode: "cn", model: alt.id });
                              }}
                              className={cn(
                                "rounded-md border px-2 py-0.5 font-mono active:scale-[0.97] aria-busy:ring-1 aria-busy:ring-primary disabled:not-aria-busy:opacity-50",
                                typeClass("micro"),
                                picked
                                  ? "choice-active"
                                  : "border-[var(--control-border)] choice-idle",
                              )}
                            >
                              <SwitchLabel spin={modelFeedback?.phase === "slow" && modelChoice?.model === alt.id}>{alt.id}</SwitchLabel>
                            </button>
                          );
                        })}
                      </div>
                    )}
                  </div>
                );
              }
              if (!activeModel) return null;
              return (
                <div className="flex flex-col gap-1.5 rounded-lg bg-surface-2 px-3 py-2.5 ring-1 ring-border/70">
                  <div className="flex items-center justify-between gap-2">
                    <span className={cn(typeClass("caption"), "text-muted-foreground")}>命令行模型</span>
                    {onOpenModels && (
                      <Button
                        type="button"
                        variant="tertiary"
                        size="compact"
                        disabled={busy || unavailable}
                        onClick={() => onOpenModels("claude")}
                      >
                        更换模型
                      </Button>
                    )}
                  </div>
                  <span className={cn(typeClass("caption"), "truncate font-mono text-foreground")}>
                    {activeModel}
                  </span>
                  <SwitchMessage feedback={modelFeedback} onRetry={onRetry} disabled={retryDisabled} fallback="已自动同步本档最新 Claude 主力模型" />
                </div>
              );
            })()}

            {ready && agent === "codex" && catalog?.needs_replacement && (
              <div
                role="status"
                className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-2 px-3 py-2.5 ring-1 ring-warning/40"
              >
                <span className={cn(typeClass("caption"), "inline-flex min-w-0 flex-1 items-center gap-1.5 text-foreground")}>
                  <AlertCircle size={14} className="shrink-0 text-warning" aria-hidden="true" />
                  当前线路的 GLM 暂不支持 Codex
                </span>
                {onOpenModels && (
                  <Button
                    type="button"
                    variant="tertiary"
                    size="compact"
                    disabled={busy || unavailable}
                    onClick={() => onOpenModels("codex")}
                  >
                    选择替代模型
                  </Button>
                )}
              </div>
            )}

            {ready && agent === "codex" && catalog?.enabled && (catalog.active_model || catalog.default_model) && (
              <div className="flex flex-col gap-1.5 rounded-lg bg-surface-2 px-3 py-2.5 ring-1 ring-border/70">
                <div className="flex items-center justify-between gap-2">
                  <span className={cn(typeClass("caption"), "text-muted-foreground")}>当前默认模型</span>
                  {onOpenModels && (
                    <Button
                      type="button"
                      variant="tertiary"
                      size="compact"
                      disabled={busy || unavailable}
                      onClick={() => onOpenModels("codex")}
                    >
                      更换模型
                    </Button>
                  )}
                </div>
                <span className={cn(typeClass("caption"), "truncate font-mono text-foreground")}>
                  {catalog.active_model || catalog.default_model}
                </span>
                <SwitchMessage feedback={modelFeedback} onRetry={onRetry} disabled={retryDisabled} fallback="可在「可用模型」中更换，已选模型仍可用时会保留。" />
              </div>
            )}
          </CardContent>}

          {showDetails && showCheck && (
            <CardFooter className="flex flex-col items-stretch gap-2 p-0">
              <div className="flex items-center justify-end gap-1 border-t border-border/60 pt-2">
                <Button
                  variant="ghost"
                  size="compact"
                  leadingIcon={Activity}
                  title="仅检查凭据与线路连通性，0 推理扣费"
                  disabled={off || (!!task?.busy && !cliUsableWhileGuiInstalls) || disabled}
                  onClick={() => local ? act("refresh") : act("check", agent)}
                >
                  {local ? "重新检查连接" : "免费检查连接"}<span className="sr-only"> · {name}</span>
                </Button>
                {ready && (
                  <Button
                    variant="ghost"
                    size="compact"
                    leadingIcon={MessageSquare}
                    title={agent === "claude" ? "仅测试命令行模型的响应，按实际用量计费" : "发送一条极短真实对话验证模型响应（产生微量扣费）"}
                    disabled={off || (!!task?.busy && !cliUsableWhileGuiInstalls) || disabled}
                    onClick={() => act("test-chat", agent)}
                  >
                    测试对话<span className="text-muted-foreground"> · 按量计费</span><span className="sr-only"> · {name}</span>
                  </Button>
                )}
              </div>
            </CardFooter>
          )}
        </Card>
      </article>
    </Elevated>
  );
}
