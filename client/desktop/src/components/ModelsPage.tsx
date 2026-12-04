import { SwitchMessage, SwitchLabel } from "./SwitchFeedback";
import { type SwitchFeedback, switchPending } from "@/hooks/use-assistant-switches";
import { useMemo, useState } from "react";
import { Check, Copy, ExternalLink, Monitor, RefreshCw, Search, Sparkles } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Banner, BannerAction, BannerActions, BannerDescription, BannerTitle } from "@/components/ui/banner";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import {
  formatContextWindow,
  getDesktopCompatibleModels,
  groupModelsByVendor,
  isDesktopCompatibleModel,
} from "@/lib/model-catalog";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import type { Agent, Assistant, CatalogSnapshot } from "@/lib/desktop";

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

export function ModelsPage({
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
}: {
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
}) {
  const switching = switchPending(feedback);
  const recovering =
    feedback?.phase !== "done" && (feedback?.operation === "check-tier" || feedback?.operation === "sync-catalog");
  const target = feedback?.choice.kind === "model" ? feedback.choice : undefined;
  const targetTier = feedback?.choice.kind === "tier" ? feedback.choice.tier : undefined;
  if (recovering && feedback?.choice.kind === "tier") catalog = undefined;
  else if (switching) catalog ??= feedback?.previousCatalog;
  const agentTitle = agent === "codex" ? "Codex" : "Claude Code";
  const [query, setQuery] = useState("");
  const [filterMode, setFilterMode] = useState<"all" | "native" | "cn">("all");
  const [copiedId, setCopiedId] = useState("");

  const hasCnModels = useMemo(() => (catalog?.models ?? []).some((m) => m.is_cn_alternative), [catalog?.models]);
  const effectiveFilterMode: "all" | "native" | "cn" = agent === "claude" && hasCnModels ? filterMode : "all";

  const groups = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = (catalog?.models ?? []).filter((m) => {
      if (effectiveFilterMode === "cn" && !m.is_cn_alternative) return false;
      if (effectiveFilterMode === "native" && m.is_cn_alternative) return false;
      if (!q) return true;
      return `${m.id} ${m.display_name ?? ""} ${m.vendor ?? ""} ${m.role_label ?? ""}`.toLowerCase().includes(q);
    });
    return groupModelsByVendor(list);
  }, [catalog?.models, query, effectiveFilterMode]);

  const desktopModels = useMemo(
    () => (agent === "claude" ? getDesktopCompatibleModels(catalog) : []),
    [agent, catalog],
  );
  const desktopModel =
    agent === "claude" && catalog?.desktop_model
      ? desktopModels.find((m) => m.id === catalog.desktop_model)?.display_name || catalog.desktop_model
      : "";

  async function copyModelId(id: string) {
    try {
      await navigator.clipboard?.writeText(id);
      setCopiedId(id);
      window.setTimeout(() => setCopiedId((cur) => (cur === id ? "" : cur)), 2000);
    } catch {
      /* Clipboard may be blocked in tests or restricted environments */
    }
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

  const targetInList = !!target?.model && groups.some((group) => group.models.some((m) => m.id === target.model));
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

      {agent === "claude" && hasCnModels && totalModels > 0 && (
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
      ) : groups.length === 0 ? (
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
              }}
            >
              清除筛选
            </Button>
          </Card>
        </Elevated>
      ) : (
        <div className="flex flex-col gap-5">
          {groups.map((group) => (
            <section key={group.vendor} className="flex flex-col gap-2.5" aria-label={group.label}>
              <div className="flex items-center gap-2">
                <h2 className={cn(typeClass("caption"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                  {group.label}
                </h2>
                <Badge variant="solid" color="gray" size="compact">
                  {group.models.length}
                </Badge>
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                {group.models.map((m) => {
                  const isDefault = !!activeModel && m.id === activeModel;
                  const desktopCompatible = agent === "claude" && isDesktopCompatibleModel(m);
                  const isDesktopDefault = desktopCompatible && !!catalog?.desktop_model && m.id === catalog.desktop_model;
                  const isSettingCli = target?.model === m.id && target.mode !== "desktop";
                  const isSettingDesktop = target?.model === m.id && target.mode === "desktop";
                  const ctx = formatContextWindow(m.context_window);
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
                            {m.is_latest && (
                              <Badge variant="solid" color="accent" size="compact">
                                最新
                              </Badge>
                            )}
                            {m.role_label && (
                              <Badge variant="ghost" color="gray" size="compact">
                                {m.role_label}
                              </Badge>
                            )}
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
                              onClick={() => void copyModelId(m.id)}
                              className="inline-flex size-7 shrink-0 items-center justify-center rounded text-[color:var(--action-ink)] hover:bg-hover"
                            >
                              {copiedId === m.id ? (
                                <Check size={12} className="text-success" aria-hidden="true" />
                              ) : (
                                <Copy size={12} aria-hidden="true" />
                              )}
                            </button>
                          </div>
                          <div className="flex shrink-0 items-center gap-2 tabular-nums">
                            {m.price_label && (
                              <span className={cn(typeClass("micro"), "font-medium text-foreground")}>
                                {m.price_label}
                              </span>
                            )}
                            {ctx && <span className={cn(typeClass("micro"), "text-muted-foreground")}>{ctx}</span>}
                          </div>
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
    </div>
  );
}
