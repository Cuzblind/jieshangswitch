import { SwitchMessage, SwitchLabel } from "./SwitchFeedback";
import { type SwitchFeedback, switchPending } from "@/hooks/use-assistant-switches";
import { useEffect, useId, useMemo, useRef, useState, type Ref } from "react";
import { Check, Copy, ExternalLink, GitCompareArrows, Monitor, RefreshCw, Search, Sparkles, Star, Terminal, X } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Banner, BannerAction, BannerActions, BannerDescription, BannerTitle } from "@/components/ui/banner";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import {
  formatContextWindow,
  formatModelPrice,
  getDesktopCompatibleModels,
  getModelTokenRates,
  groupModelsByVendor,
  isDesktopCompatibleModel,
  normalizeVendor,
  VENDOR_LABEL,
} from "@/lib/model-catalog";
import {
  buildModelCliCommand,
  estimateModelCost,
  loadPinnedModels,
  savePinnedModels,
  sortModels,
  togglePinnedModel,
  type ModelSort,
} from "@/lib/model-preferences";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import type { Agent, Assistant, CatalogModel, CatalogSnapshot } from "@/lib/desktop";

const TIER_LABEL: Record<string, string> = {
  economy: "省钱线路",
  balanced: "均衡线路",
  stable: "优选线路",
  省钱: "省钱线路",
  均衡: "均衡线路",
  优选: "优选线路",
  稳定: "优选线路",
};

function formatTierBadge(tier?: string, tierLabel?: string): string {
  const cleanLabel = (tierLabel ?? "").trim();
  if (cleanLabel) {
    if (cleanLabel === "稳定" || cleanLabel === "稳定线路") return "优选线路";
    return cleanLabel.endsWith("线路") ? cleanLabel : `${cleanLabel}线路`;
  }
  if (!tier) return "";
  return TIER_LABEL[tier] ?? tier;
}

function formatTierShortLabel(tier?: string, tierLabel?: string): string {
  return formatTierBadge(tier, tierLabel).replace(/线路$/, "");
}

const SORT_OPTIONS: Record<ModelSort, string> = {
  recommended: "推荐排序",
  "input-asc": "输入价从低到高",
  "output-asc": "输出价从低到高",
  "context-desc": "上下文从大到小",
  "name-asc": "名称排序",
};

const COMPARE_LIMIT = 3;
const TOKEN_PRESETS = [
  { label: "短对话", input: "4", output: "1" },
  { label: "长文档", input: "50", output: "4" },
  { label: "深度编码", input: "128", output: "16" },
];
const amountFormat = new Intl.NumberFormat("zh-CN", {
  minimumFractionDigits: 2,
  maximumFractionDigits: 6,
});

type CopyKind = "id" | "cli";
type CopyResult = { id: string; kind: CopyKind; ok: boolean };

type ModelsPageProps = {
  agent: Agent;
  catalog?: CatalogSnapshot;
  connected: boolean;
  loading: boolean;
  busy?: boolean;
  feedback?: SwitchFeedback;
  onRetry?: () => void;
  activeTier?: string;
  tiers?: Assistant["tiers"];
  tierLocked?: boolean;
  tierLockReason?: string;
  onRefresh: () => void;
  onGoHome: () => void;
  onOpenPricing?: () => void;
  onSwitchTier?: (tier: string) => void;
  onSelectModel?: (model: string, mode?: "native" | "cn") => void;
  onSelectDesktopModel?: (model: string, tier?: string) => void;
};

export function ModelsPage(props: ModelsPageProps) {
  const { agent, connected, feedback } = props;
  let { catalog } = props;
  const recovering =
    feedback?.phase !== "done" && (feedback?.operation === "check-tier" || feedback?.operation === "sync-catalog");
  if (recovering && feedback?.choice.kind === "tier") catalog = undefined;
  else if (switchPending(feedback)) catalog ??= feedback?.previousCatalog;

  const [pins, setPins] = useState(loadPinnedModels);
  function toggleFavorite(modelId: string) {
    const next = togglePinnedModel(pins[agent], modelId);
    setPins({ ...pins, [agent]: next });
    savePinnedModels(agent, next);
  }

  const catalogKey = JSON.stringify([
    agent,
    connected,
    catalog?.enabled,
    catalog?.source,
    catalog?.version,
    catalog?.tier,
    catalog?.models?.map((model) => [model.id, !!model.is_cn_alternative] as const).sort(),
  ]);
  return (
    <ModelsCatalogPage
      key={catalogKey}
      {...props}
      catalog={catalog}
      recovering={recovering}
      pinnedIds={pins[agent]}
      onToggleFavorite={toggleFavorite}
    />
  );
}

function ModelsCatalogPage({
  agent,
  catalog,
  connected,
  loading,
  busy = false,
  feedback,
  onRetry,
  activeTier,
  tiers,
  tierLocked = false,
  tierLockReason,
  onRefresh,
  onGoHome,
  onOpenPricing,
  onSwitchTier,
  onSelectModel,
  onSelectDesktopModel,
  recovering,
  pinnedIds,
  onToggleFavorite,
}: ModelsPageProps & {
  recovering: boolean;
  pinnedIds: readonly string[];
  onToggleFavorite: (id: string) => void;
}) {
  const switching = switchPending(feedback);
  const target = feedback?.choice.kind === "model" ? feedback.choice : undefined;
  const targetTier = feedback?.choice.kind === "tier" ? feedback.choice.tier : undefined;
  const agentTitle = agent === "codex" ? "Codex" : "Claude Code";
  const [query, setQuery] = useState("");
  const [filterMode, setFilterMode] = useState<"all" | "native" | "cn">("all");
  const [favoritesOnly, setFavoritesOnly] = useState(false);
  const [sort, setSort] = useState<ModelSort>("recommended");
  const [compareIds, setCompareIds] = useState<string[]>([]);
  const [copyResult, setCopyResult] = useState<CopyResult>();
  const copyAttempt = useRef(0);
  const comparePanel = useRef<HTMLElement>(null);

  const hasCnModels = useMemo(() => (catalog?.models ?? []).some((m) => m.is_cn_alternative), [catalog?.models]);
  const effectiveFilterMode: "all" | "native" | "cn" = agent === "claude" && hasCnModels ? filterMode : "all";

  const visibleModels = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = (catalog?.models ?? []).filter((m) => {
      if (effectiveFilterMode === "cn" && !m.is_cn_alternative) return false;
      if (effectiveFilterMode === "native" && m.is_cn_alternative) return false;
      if (favoritesOnly && !pinnedIds.includes(m.id)) return false;
      if (!q) return true;
      return `${m.id} ${m.display_name ?? ""} ${m.vendor ?? ""} ${m.role_label ?? ""}`.toLowerCase().includes(q);
    });
    return sortModels(list, sort);
  }, [catalog?.models, query, effectiveFilterMode, favoritesOnly, pinnedIds, sort]);
  const groups = sort === "recommended"
    ? groupModelsByVendor(visibleModels)
    : [{ vendor: "", label: "", models: visibleModels }];

  const compareModels = compareIds.flatMap((id) => {
    const model = catalog?.models?.find((candidate) => candidate.id === id);
    return model ? [model] : [];
  });

  function toggleComparison(id: string) {
    setCompareIds((ids) => {
      if (ids.includes(id)) return ids.filter((selected) => selected !== id);
      return ids.length < COMPARE_LIMIT ? [...ids, id] : ids;
    });
  }

  const desktopModels = useMemo(
    () => (agent === "claude" ? getDesktopCompatibleModels(catalog) : []),
    [agent, catalog],
  );
  const desktopModel =
    agent === "claude" && catalog?.desktop_model
      ? desktopModels.find((m) => m.id === catalog.desktop_model)?.display_name || catalog.desktop_model
      : "";

  useEffect(() => {
    if (!copyResult) return;
    const timeout = window.setTimeout(() => setCopyResult(undefined), 2000);
    return () => window.clearTimeout(timeout);
  }, [copyResult]);

  async function copyModelText(id: string, kind: CopyKind) {
    const attempt = ++copyAttempt.current;
    let ok = false;
    try {
      const shell = /Windows/i.test(navigator.userAgent) ? "powershell" : "posix";
      await navigator.clipboard.writeText(kind === "id" ? id : buildModelCliCommand(agent, id, shell));
      ok = true;
    } catch {
      // Clipboard access can be denied by the webview.
    }
    if (attempt === copyAttempt.current) setCopyResult({ id, kind, ok });
  }

  if (!connected) {
    return (
      <Elevated offset={2} shadowLevel={1} className="rounded-xl">
        <Card className="flex flex-col items-start gap-3 rounded-xl p-6">
          <h2 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
            先接上 {agentTitle}，即可查看已授权的模型清单
          </h2>
          <p className={cn(typeClass("body"), "m-0 text-muted-foreground")}>
            接上AI 会按你当前选择的线路自动同步可用模型（支持 Anthropic、OpenAI、Google、DeepSeek、智谱与 Kimi），并可在这里一键复制模型 ID。
          </p>
          <Button variant="primary" size="compact" onClick={onGoHome}>
            前往首页接上
          </Button>
        </Card>
      </Elevated>
    );
  }

  const targetInList = !!target?.model && visibleModels.some((m) => m.id === target.model);
  const totalModels = catalog?.models?.length ?? 0;
  const activeModel = catalog?.active_model || catalog?.default_model || "";
  const currentTier = activeTier || catalog?.tier;
  const tierShortLabel = formatTierShortLabel(currentTier, catalog?.tier_label);
  const tierList = tiers ?? [];
  const canSwitchTier = !tierLocked && tierList.length > 1 && !!onSwitchTier;
  const unknownTier = feedback?.operation === "check-tier" && feedback.phase !== "done";

  return (
    <div className="flex flex-col gap-4">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="solid" color="gray" size="compact">
            共 {totalModels} 个可用模型
          </Badge>
          {tierShortLabel && !(recovering && feedback?.operation === "check-tier") && (
            <Badge variant="solid" color="blue" size="compact">
              当前线路 · {tierShortLabel}
            </Badge>
          )}
          {tierLocked && (
            <Badge
              variant="solid"
              color="gray"
              size="compact"
              title={tierLockReason || "团队已锁定默认线路，如需调整请联系管理员。"}
            >
              团队已锁定
            </Badge>
          )}
          {feedback && !targetInList && <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={busy} />}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {totalModels > 0 && (
            <label className="relative flex items-center">
              <Search size={12} className="pointer-events-none absolute left-2.5 text-muted-foreground" aria-hidden="true" />
              <input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                aria-label="搜索可用模型"
                placeholder="搜模型名或厂商…"
                className="h-7 w-40 rounded-md border border-border bg-surface-1 pl-7 pr-2 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
              />
            </label>
          )}
          {onOpenPricing && (
            <Button variant="ghost" size="compact" trailingIcon={ExternalLink} onClick={onOpenPricing}>
              比较线路价格
            </Button>
          )}
          <Button
            variant="tertiary"
            size="compact"
            leadingIcon={loading ? undefined : RefreshCw}
            loading={loading}
            disabled={loading}
            onClick={onRefresh}
          >
            {loading ? "正在同步" : "刷新清单"}
          </Button>
        </div>
      </div>

      {/* Inline billing tier switcher with explicit billing disclosure */}
      {canSwitchTier && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70">
          <div className="flex flex-wrap items-center gap-2">
            <span className={cn(typeClass("caption"), "text-muted-foreground")}>计费线路</span>
            <div
              role="group"
              aria-label={`${agentTitle} 切换计费线路`}
              className="inline-flex items-center gap-0.5 rounded-md bg-background p-0.5 ring-1 ring-border/70"
            >
              {tierList.map((t) => {
                const active = !unknownTier && t.name === currentTier;
                const isTarget = targetTier === t.name && feedback?.operation === "apply";
                const label = t.label === "稳定" ? "优选" : t.label;
                return (
                  <button
                    key={t.name}
                    type="button"
                    aria-pressed={active}
                    aria-busy={(isTarget && switchPending(feedback)) || undefined}
                    disabled={busy || loading || switching || recovering}
                    onClick={() => {
                      if (!active) onSwitchTier(t.name);
                    }}
                    className={cn(
                      "inline-flex h-6 items-center justify-center rounded px-2.5 whitespace-nowrap active:scale-[0.97] aria-busy:ring-1 aria-busy:ring-primary disabled:not-aria-busy:opacity-50",
                      typeClass("caption"),
                      active ? "choice-active" : "choice-idle",
                    )}
                    style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
                  >
                    <SwitchLabel spin={isTarget && feedback?.phase === "slow"}>{label}</SwitchLabel>
                  </button>
                );
              })}
            </div>
          </div>
          <span className={cn(typeClass("micro"), "text-muted-foreground")}>
            切换后，{agentTitle} 的后续请求直接按新线路计费
          </span>
        </div>
      )}

      {totalModels > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          {agent === "claude" && hasCnModels && (
            <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="模型类别筛选">
              {(
                [
                  { id: "all", label: "全部模型" },
                  { id: "native", label: "原版主力" },
                  { id: "cn", label: "国产省钱平替" },
                ] as const
              ).map((tab) => (
                <button
                  key={tab.id}
                  type="button"
                  aria-pressed={effectiveFilterMode === tab.id}
                  onClick={() => setFilterMode(tab.id)}
                  className={cn(
                    "rounded-md border px-2.5 py-1 text-xs font-medium transition-none",
                    effectiveFilterMode === tab.id
                      ? "choice-active"
                      : "border-[var(--control-border)] choice-idle",
                  )}
                >
                  {tab.label}
                </button>
              ))}
            </div>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              variant="tertiary"
              size="compact"
              leadingIcon={Star}
              active={favoritesOnly}
              aria-pressed={favoritesOnly}
              className={cn(favoritesOnly && "text-[color:var(--action-ink)]")}
              onClick={() => setFavoritesOnly((current) => !current)}
            >
              仅看收藏
            </Button>
            <select
              aria-label="模型排序"
              value={sort}
              onChange={(event) => setSort(event.target.value as ModelSort)}
              className="h-7 rounded-md border border-[var(--control-border)] bg-card px-2 text-xs font-medium text-foreground"
            >
              {Object.entries(SORT_OPTIONS).map(([value, label]) => (
                <option key={value} value={value}>{label}</option>
              ))}
            </select>
          </div>
        </div>
      )}

      {(activeModel || desktopModel) && (
        <Banner status="info" contrast="low" size="compact" icon={Sparkles}>
          <BannerTitle>
            {agent === "claude" ? (
              <>
                命令行默认：{activeModel || "未设置"}
                {catalog?.claude_mode === "cn" ? "（国产省钱模式）" : ""}
                {desktopModels.length > 0 && ` · 桌面默认：${desktopModel || "未选择"}`}
              </>
            ) : (
              <>当前默认主模型：{activeModel}</>
            )}
          </BannerTitle>
          <BannerDescription>
            {agent === "claude"
              ? "命令行与 Claude 桌面版分别记忆默认模型；点击下方卡片可一键设为默认，或复制模型 ID 临时使用。"
              : `在 ${agentTitle} 中无需手动改文件即可直接开聊；点击下方任意模型卡片的「设为默认」可一键切换，或复制模型 ID 临时使用。`}
          </BannerDescription>
          {agent === "claude" && catalog?.claude_mode === "cn" && onSelectModel && (
            <BannerActions>
              <BannerAction
                variant="secondary"
                disabled={busy || loading || switching || recovering}
                onClick={() => onSelectModel("", "native")}
              >
                <SwitchLabel spin={feedback?.phase === "slow" && target?.mode === "native"}>切回原版 Claude 三档</SwitchLabel>
              </BannerAction>
            </BannerActions>
          )}
        </Banner>
      )}

      {compareModels.length > 0 && (
        <ModelComparison
          models={compareModels}
          panelRef={comparePanel}
          onRemove={toggleComparison}
          onClear={() => setCompareIds([])}
        />
      )}

      {recovering && totalModels === 0 ? null : totalModels === 0 ? (
        <Elevated offset={2} shadowLevel={1} className="rounded-xl">
          <Card className="flex flex-col items-start gap-2 rounded-xl p-6">
            <h2 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
              {loading ? "正在获取可用模型……" : "暂时没有展示的模型清单"}
            </h2>
            <p className={cn(typeClass("body"), "m-0 text-muted-foreground")}>
              {loading
                ? "请稍等片刻，正在从当前线路同步授权模型。"
                : "你仍可以直接打开助手使用默认模型，或点击右上角「刷新清单」重新同步。"}
            </p>
          </Card>
        </Elevated>
      ) : visibleModels.length === 0 ? (
        <Elevated offset={2} shadowLevel={1} className="rounded-xl">
          <Card className="flex flex-col items-start gap-3 rounded-xl p-6">
            <h2 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
              没有匹配的模型
            </h2>
            <p className={cn(typeClass("body"), "m-0 text-muted-foreground")}>
              当前搜索词或筛选条件下没有可用模型，清除筛选后即可查看本线路的全部授权模型。
            </p>
            <Button
              variant="tertiary"
              size="compact"
              onClick={() => {
                setQuery("");
                setFilterMode("all");
                setFavoritesOnly(false);
                setSort("recommended");
              }}
            >
              清除筛选
            </Button>
          </Card>
        </Elevated>
      ) : (
        <div className="flex flex-col gap-5">
          {groups.map((group) => (
            <section key={group.vendor} className="flex flex-col gap-2.5" aria-label={group.label || "已排序模型"}>
              {group.label && (
                <div className="flex items-center gap-2">
                  <h2 className={cn(typeClass("caption"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                    {group.label}
                  </h2>
                  <Badge variant="solid" color="gray" size="compact">
                    {group.models.length}
                  </Badge>
                </div>
              )}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                {group.models.map((m) => {
                  const isDefault = !!activeModel && m.id === activeModel;
                  const desktopCompatible = agent === "claude" && isDesktopCompatibleModel(m);
                  const isDesktopDefault = desktopCompatible && !!catalog?.desktop_model && m.id === catalog.desktop_model;
                  const isSettingCli = target?.model === m.id && target.mode !== "desktop";
                  const isSettingDesktop = target?.model === m.id && target.mode === "desktop";
                  const ctx = formatContextWindow(m.context_window);
                  const price = m.price_label || formatModelPrice(m);
                  const favorite = pinnedIds.includes(m.id);
                  const comparing = compareIds.includes(m.id);
                  const compareFull = !comparing && compareIds.length >= COMPARE_LIMIT;
                  const modelCopy = copyResult?.id === m.id ? copyResult : undefined;
                  const cliCopy = modelCopy?.kind === "cli" ? modelCopy : undefined;
                  const vendor = normalizeVendor(m.vendor);
                  return (
                    <Elevated key={m.id} offset={2} shadowLevel={1} className="rounded-xl">
                      <Card className="flex h-full flex-col gap-2 rounded-xl p-3.5">
                        <div className="flex items-start justify-between gap-2">
                          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                            <span
                              className={cn(typeClass("body"), "text-foreground")}
                              style={{ fontVariationSettings: fontWeights.semibold }}
                            >
                              {m.display_name || m.id}
                            </span>
                            {!group.label && (
                              <Badge variant="ghost" color="gray" size="compact">
                                {VENDOR_LABEL[vendor] ?? vendor}
                              </Badge>
                            )}
                            <ModelBadges model={m} />
                          </div>
                          <div className="flex shrink-0 items-center gap-1.5">
                            {isDefault ? (
                              <Badge variant="solid" color="green" size="compact">
                                默认
                              </Badge>
                            ) : onSelectModel ? (
                              <Button
                                variant="tertiary"
                                size="compact"
                                leadingIcon={Check}
                                loading={feedback?.phase === "slow" && isSettingCli}
                                aria-busy={(switching && isSettingCli) || undefined}
                                title={
                                  agent === "claude" && m.is_cn_alternative
                                    ? "设为默认后将切换为国产省钱模式，命令行各档位统一使用此模型"
                                    : undefined
                                }
                                disabled={busy || loading || switching || recovering}
                                onClick={() => onSelectModel(m.id)}
                              >
                                设为默认
                              </Button>
                            ) : null}
                          </div>
                        </div>
                        {feedback && target?.model === m.id && (feedback.phase === "error" || feedback.phase === "done") && (
                          <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={busy} />
                        )}
                        <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground">
                          <div className="flex min-w-0 items-center gap-1.5">
                            <code className={cn(typeClass("micro"), "truncate rounded bg-surface-2 px-1.5 py-0.5 font-mono text-foreground ring-1 ring-border/60")}>
                              {feedback?.phase === "slow" && target?.model === m.id ? (
                                <span role="status">{feedback.message}</span>
                              ) : (
                                m.id
                              )}
                            </code>
                            <button
                              type="button"
                              aria-label={`复制模型 ID ${m.id}`}
                              onClick={() => void copyModelText(m.id, "id")}
                              className="inline-flex size-7 shrink-0 items-center justify-center rounded text-[color:var(--action-ink)] hover:bg-hover"
                            >
                              {modelCopy?.kind === "id" && modelCopy.ok ? (
                                <Check size={12} className="text-success" aria-hidden="true" />
                              ) : (
                                <Copy size={12} aria-hidden="true" />
                              )}
                            </button>
                          </div>
                          <div className="flex shrink-0 items-center gap-2 tabular-nums">
                            {price && (
                              <span className={cn(typeClass("micro"), "font-medium text-foreground")}>
                                {price}
                              </span>
                            )}
                            {ctx && <span className={cn(typeClass("micro"), "text-muted-foreground")}>{ctx}</span>}
                          </div>
                        </div>
                        <div className="mt-auto flex flex-wrap items-center gap-1.5">
                          <Button
                            type="button"
                            variant="ghost"
                            size="compact"
                            leadingIcon={Star}
                            active={favorite}
                            aria-pressed={favorite}
                            aria-label={`收藏 ${m.id}`}
                            className={cn(favorite && "text-[color:var(--action-ink)] [&_svg]:fill-current")}
                            onClick={() => onToggleFavorite(m.id)}
                          >
                            {favorite ? "已收藏" : "收藏"}
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="compact"
                            leadingIcon={GitCompareArrows}
                            active={comparing}
                            aria-pressed={comparing}
                            aria-label={`对比 ${m.id}`}
                            className={cn(comparing && "text-[color:var(--action-ink)]")}
                            disabled={compareFull}
                            title={compareFull ? "最多对比 3 个模型" : undefined}
                            onClick={() => toggleComparison(m.id)}
                          >
                            {comparing ? "已加入对比" : "对比"}
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="compact"
                            leadingIcon={cliCopy?.ok ? Check : Terminal}
                            aria-label={`复制 CLI 命令 ${m.id}`}
                            className="text-[color:var(--action-ink)]"
                            onClick={() => void copyModelText(m.id, "cli")}
                          >
                            {cliCopy ? (cliCopy.ok ? "已复制 CLI 命令" : "复制失败，重试") : "复制 CLI 命令"}
                          </Button>
                          {modelCopy && (
                            <span role="status" className={modelCopy.kind === "id" && !modelCopy.ok ? "text-xs text-muted-foreground" : "sr-only"}>
                              {modelCopy.ok ? "已复制" : "复制失败，请重试"}
                            </span>
                          )}
                        </div>
                        {desktopCompatible && onSelectDesktopModel && (
                          <div className="mt-auto flex items-center justify-between gap-2 border-t border-border/60 pt-2">
                            <span className={cn(typeClass("micro"), "inline-flex items-center gap-1 text-muted-foreground")}>
                              <Monitor size={11} aria-hidden="true" />
                              支持 Claude 桌面版
                            </span>
                            {isDesktopDefault ? (
                              <Badge variant="solid" color="blue" size="compact">
                                桌面默认
                              </Badge>
                            ) : (
                              <Button
                                variant="ghost"
                                size="compact"
                                loading={feedback?.phase === "slow" && isSettingDesktop}
                                aria-busy={(switching && isSettingDesktop) || undefined}
                                disabled={busy || loading || switching || recovering}
                                aria-label={`将 ${m.display_name || m.id} 设为桌面默认`}
                                onClick={() => onSelectDesktopModel(m.id, catalog?.tier)}
                              >
                                设为桌面默认
                              </Button>
                            )}
                          </div>
                        )}
                      </Card>
                    </Elevated>
                  );
                })}
              </div>
            </section>
          ))}
        </div>
      )}
      {compareModels.length > 0 && (
        <div className="pointer-events-none sticky bottom-1 z-10 flex justify-end">
          <Button
            type="button"
            variant="primary"
            size="compact"
            leadingIcon={GitCompareArrows}
            className="pointer-events-auto shadow-md"
            onClick={() => {
              comparePanel.current?.scrollIntoView?.({ block: "start" });
              comparePanel.current?.focus({ preventScroll: true });
            }}
          >
            查看对比 · {compareModels.length}/{COMPARE_LIMIT}
          </Button>
        </div>
      )}
    </div>
  );
}

function ModelBadges({ model }: { model: CatalogModel }) {
  return (
    <>
      {model.is_latest && <Badge variant="solid" color="accent" size="compact">最新</Badge>}
      {model.is_recommended && <Badge variant="solid" color="blue" size="compact">推荐</Badge>}
      {model.role_label && <Badge variant="ghost" color="gray" size="compact">{model.role_label}</Badge>}
    </>
  );
}

function ModelComparison({
  models,
  panelRef,
  onRemove,
  onClear,
}: {
  models: readonly CatalogModel[];
  panelRef: Ref<HTMLElement>;
  onRemove: (id: string) => void;
  onClear: () => void;
}) {
  const headingId = useId();
  const [volumes, setVolumes] = useState({ input: TOKEN_PRESETS[0].input, output: TOKEN_PRESETS[0].output });
  const [inputTokens, outputTokens] = [volumes.input, volumes.output].map((value) => value.trim() ? Number(value) * 1000 : NaN);
  const validVolumes = [inputTokens, outputTokens].every((value) => Number.isFinite(value) && value >= 0);
  const columns = models.map((model) => ({
    model,
    rates: getModelTokenRates(model),
    estimate: validVolumes ? formatEstimatedCost(estimateModelCost(model, inputTokens, outputTokens)) : "—",
  }));
  const rows = [
    { label: "上下文窗口", values: columns.map(({ model }) => formatContextWindow(model.context_window) || "未提供") },
    { label: "输入单价 / 百万 token", values: columns.map(({ rates }) => formatTokenRate(rates.input)) },
    { label: "输出单价 / 百万 token", values: columns.map(({ rates }) => formatTokenRate(rates.output)) },
    { label: "预计费用（CNY）", values: columns.map(({ estimate }) => estimate), isEstimate: true },
  ];

  return (
    <section
      ref={panelRef}
      tabIndex={-1}
      aria-labelledby={headingId}
      className="scroll-mt-4 rounded-xl border border-border bg-card focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--focus-ring)]"
    >
      <div className="flex flex-col gap-3 rounded-t-xl bg-surface-2 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <GitCompareArrows size={16} aria-hidden="true" className="text-[color:var(--action-ink)]" />
            <h2 id={headingId} className={cn(typeClass("subtitle"), "m-0 font-semibold text-foreground")}>
              模型对比与费用估算
            </h2>
            <Badge variant="solid" color="gray" size="compact">
              {models.length}/{COMPARE_LIMIT}
            </Badge>
          </div>
          <Button type="button" variant="ghost" size="compact" onClick={onClear}>
            清空对比
          </Button>
        </div>
        <div role="group" aria-label="Token 用量预设" className="flex flex-wrap items-center gap-2">
          {TOKEN_PRESETS.map((preset) => {
            const selected = volumes.input === preset.input && volumes.output === preset.output;
            return (
              <Button
                key={preset.label}
                type="button"
                variant="tertiary"
                size="compact"
                active={selected}
                aria-pressed={selected}
                className={cn(selected && "text-[color:var(--action-ink)]")}
                onClick={() => setVolumes({ input: preset.input, output: preset.output })}
              >
                {preset.label} · {preset.input}K/{preset.output}K
              </Button>
            );
          })}
        </div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          {(["input", "output"] as const).map((field) => (
            <label key={field} className="flex items-center gap-2 text-xs font-medium text-foreground">
              {field === "input" ? "输入（K token）" : "输出（K token）"}
              <input
                type="number"
                min={0}
                step="any"
                value={volumes[field]}
                onChange={(event) => setVolumes({ ...volumes, [field]: event.target.value })}
                className="h-7 w-24 rounded-md border border-[var(--control-border)] bg-card px-2 tabular-nums focus:border-primary focus:outline-none"
              />
            </label>
          ))}
          <p className="m-0 text-xs text-muted-foreground">按当前线路单价估算，缓存另计。</p>
        </div>
      </div>
      <div className="overflow-x-auto">
        <table aria-label="模型规格与费用对比" className="w-full border-collapse text-left text-xs">
          <thead>
            <tr className="border-y border-border">
              <th scope="col" className="px-4 py-3 font-medium text-muted-foreground">规格与费用</th>
              {models.map((model) => {
                const name = model.display_name || model.id;
                const vendor = normalizeVendor(model.vendor);
                return (
                  <th key={model.id} scope="col" className="min-w-36 border-l border-border px-3 py-2 align-top">
                    <div className="flex items-start justify-between gap-1">
                      <div className="min-w-0 break-words">
                        <div className="font-semibold text-foreground">{name}</div>
                        <div className="mt-1 font-normal text-muted-foreground">{VENDOR_LABEL[vendor] ?? vendor}</div>
                      </div>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-compact"
                        aria-label={`从对比移除 ${model.id}`}
                        onClick={() => onRemove(model.id)}
                      >
                        <X size={14} aria-hidden="true" />
                      </Button>
                    </div>
                    <div className="mt-1 flex flex-wrap gap-1">
                      <ModelBadges model={model} />
                      {model.is_cn_alternative && <Badge variant="ghost" color="gray" size="compact">国产平替</Badge>}
                    </div>
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.label} className={cn("border-b border-border last:border-b-0", row.isEstimate && "bg-surface-2")}>
                <th scope="row" className={cn("px-4 py-2.5", row.isEstimate ? "font-semibold text-foreground" : "font-medium text-muted-foreground")}>
                  {row.label}
                </th>
                {row.values.map((value, index) => (
                  <td key={models[index].id} className={cn(
                    "border-l border-border px-3 py-2.5 tabular-nums",
                    row.isEstimate && "font-semibold text-[color:var(--action-ink)]",
                  )}>
                    {value}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function formatTokenRate(rate: number | null): string {
  if (rate == null) return "未提供";
  return rate === 0 ? "免费" : `¥${rate}`;
}

function formatEstimatedCost(cost: number | null): string {
  if (cost == null) return "无法估算";
  if (cost > 0 && cost < 0.000001) return "< ¥0.000001";
  return `¥${amountFormat.format(cost)}`;
}
