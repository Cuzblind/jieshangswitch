import { SwitchMessage, SwitchLabel } from "./SwitchFeedback";
import { type SwitchFeedback, switchPending } from "@/hooks/use-assistant-switches";
import { useMemo, useState } from "react";
import { Check, Copy, ExternalLink, RefreshCw, Search, Sparkles } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Banner, BannerAction, BannerActions, BannerDescription, BannerTitle } from "@/components/ui/banner";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import type { Agent, CatalogModel, CatalogSnapshot } from "@/lib/desktop";

const VENDOR_ORDER = ["Anthropic", "OpenAI", "Google", "DeepSeek", "Zhipu", "智谱 GLM", "Moonshot", "月之暗面 Kimi"];

const VENDOR_LABEL: Record<string, string> = {
  Anthropic: "Anthropic · Claude",
  OpenAI: "OpenAI · GPT",
  Google: "Google · Gemini",
  DeepSeek: "DeepSeek · 深度求索",
  Zhipu: "Zhipu · 智谱 GLM",
  "智谱 GLM": "Zhipu · 智谱 GLM",
  Moonshot: "Moonshot · Kimi",
  "月之暗面 Kimi": "Moonshot · Kimi",
};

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

function formatContextWindow(tokens?: number): string {
  if (!tokens || tokens <= 0) return "";
  if (tokens >= 1_000_000) return `${(tokens / 1_000_000).toFixed(tokens % 1_000_000 === 0 ? 0 : 1)}M 上下文`;
  return `${Math.round(tokens / 1_000)}K 上下文`;
}

function normalizeVendor(raw?: string): string {
  const v = (raw ?? "").trim();
  if (!v) return "其他模型";
  const found = VENDOR_ORDER.find((known) => known.toLowerCase() === v.toLowerCase());
  return found ?? v;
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
  tierLocked = false,
  tierLockReason,
  onRefresh,
  onGoHome,
  onOpenPricing,
  onSelectModel,
}: {
  agent: Agent;
  catalog?: CatalogSnapshot;
  connected: boolean;
  loading: boolean;
  busy?: boolean;
  feedback?: SwitchFeedback;
  onRetry?: () => void;
  activeTier?: string;
  tierLocked?: boolean;
  tierLockReason?: string;
  onRefresh: () => void;
  onGoHome: () => void;
  onOpenPricing?: () => void;
  onSelectModel?: (model: string, mode?: "native" | "cn") => void;
}) {
  const switching = switchPending(feedback);
  const recovering = feedback?.phase !== "done" && (feedback?.operation === "check-tier" || feedback?.operation === "sync-catalog");
  const target = feedback?.choice.kind === "model" ? feedback.choice : undefined;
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
    const byVendor = new Map<string, CatalogModel[]>();
    for (const model of list) {
      const vendor = normalizeVendor(model.vendor);
      const bucket = byVendor.get(vendor) ?? [];
      bucket.push(model);
      byVendor.set(vendor, bucket);
    }
    const keys = Array.from(byVendor.keys()).sort((a, b) => {
      const ia = VENDOR_ORDER.indexOf(a);
      const ib = VENDOR_ORDER.indexOf(b);
      if (ia !== -1 && ib !== -1) return ia - ib;
      if (ia !== -1) return -1;
      if (ib !== -1) return 1;
      return a.localeCompare(b);
    });
    return keys.map((vendor) => ({
      vendor,
      label: VENDOR_LABEL[vendor] ?? vendor,
      models: byVendor.get(vendor) ?? [],
    }));
  }, [catalog?.models, query, effectiveFilterMode]);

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
  const tierShortLabel = formatTierShortLabel(catalog?.tier ?? activeTier, catalog?.tier_label);

  return (
    <div className="flex flex-col gap-4">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="solid" color="gray" size="compact">
            共 {totalModels} 个可用模型
          </Badge>
          {feedback && !targetInList && <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={busy} />}
          {tierShortLabel && !(recovering && feedback?.operation === "check-tier") && (
            <Badge variant="solid" color="blue" size="compact">
              当前线路 · {tierShortLabel}
            </Badge>
          )}
          {tierLocked ? (
            <Badge variant="solid" color="gray" size="compact" title={tierLockReason || "团队已锁定默认线路，如需调整请联系管理员。"}>
              团队已锁定
            </Badge>
          ) : (
            <Button variant="ghost" size="compact" onClick={onGoHome}>
              去首页切线路
            </Button>
          )}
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
            <Button
              variant="ghost"
              size="compact"
              trailingIcon={ExternalLink}
              onClick={onOpenPricing}
            >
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
                  ? "border-primary bg-primary text-primary-foreground"
                  : "border-border bg-surface-1 text-muted-foreground hover:text-foreground",
              )}
            >
              {tab.label}
            </button>
          ))}
        </div>
      )}

      {activeModel && (
        <Banner status="info" contrast="low" size="compact" icon={Sparkles}>
          <BannerTitle>
            当前默认主模型：{activeModel}
            {agent === "claude" && catalog?.claude_mode === "cn" ? "（国产省钱模式）" : ""}
          </BannerTitle>
          <BannerDescription>
            在 {agentTitle} 中无需手动改文件即可直接开聊；点击下方任意模型卡片的「设为默认」可一键切换，或复制模型 ID 临时使用。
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
                  const ctx = formatContextWindow(m.context_window);
                  return (
                    <Elevated key={m.id} offset={2} shadowLevel={1} className="rounded-xl">
                      <Card className="flex flex-col gap-2 rounded-xl p-3.5">
                        <div className="flex items-start justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-1.5 min-w-0">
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
                                loading={feedback?.phase === "slow" && target?.model === m.id}
                                aria-busy={switching && target?.model === m.id || undefined}
                                title={
                                  agent === "claude" && m.is_cn_alternative
                                    ? "设为默认后将自动切换为国产省钱模式（四槽位统一使用此模型）"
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
                              {feedback?.phase === "slow" && target?.model === m.id ? <span role="status">{feedback.message}</span> : m.id}
                            </code>
                            <button
                              type="button"
                              aria-label={`复制模型 ID ${m.id}`}
                              onClick={() => void copyModelId(m.id)}
                              className="inline-flex size-6 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-hover hover:text-foreground"
                            >
                              {copiedId === m.id ? <Check size={12} className="text-success" aria-hidden="true" /> : <Copy size={12} aria-hidden="true" />}
                            </button>
                          </div>
                          <div className="flex shrink-0 items-center gap-2 tabular-nums">
                            {m.price_label && (
                              <span className={cn(typeClass("micro"), "font-medium text-foreground")}>
                                {m.price_label}
                              </span>
                            )}
                            {ctx && (
                              <span className={cn(typeClass("micro"), "text-muted-foreground")}>
                                {ctx}
                              </span>
                            )}
                          </div>
                        </div>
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
