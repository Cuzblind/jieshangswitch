import { formatCompactTokens } from "@/lib/format-tokens";
import { Fragment, memo, useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { ArrowDown, ArrowDownUp, ArrowUp, ChevronDown, Download, RefreshCw } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { DropdownContent, DropdownMenu, DropdownTrigger } from "@/components/ui/dropdown";
import { MenuItem } from "@/components/ui/menu-item";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableEmpty,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Tooltip, TooltipProvider } from "@/components/ui/tooltip";
import { FluidHoverHighlight } from "@/components/fluid-hover-highlight";
import { useFluidHover } from "@/hooks/use-fluid-hover";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import { useShape } from "@/lib/shape-context";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import type { UsageHeatmapDay, UsageLogRow, UsageRange, UsageSnapshot } from "@/lib/desktop";
import {
  analyzeUsage, DEFAULT_USAGE_LOG_SORT, selectUsageLogs, usageModelId,
  type UsageAnalytics, type UsageLogSort, type UsageLogSortKey,
} from "@/lib/usage-analytics";
import { exportUsage, type UsageExportFormat } from "@/lib/usage-export";

const RANGES: { value: UsageRange; label: string }[] = [
  { value: "24h", label: "24小时" },
  { value: "7d", label: "7天" },
  { value: "30d", label: "30天" },
  { value: "90d", label: "90天" },
];

function formatLogTime(unixSeconds: number): string {
  if (!unixSeconds) return "-";
  const d = new Date(unixSeconds * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function formatLatency(ms: number | null): string {
  if (ms === null || !Number.isFinite(ms) || ms <= 0) return "—";
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)}s`;
  return `${Math.round(ms)}ms`;
}

function localDateKey(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

interface HeatmapCell {
  date: string;
  month: number;
  dayOfMonth: number;
  requests: number;
  tokens: number;
  costCny: string;
  level: 0 | 1 | 2 | 3 | 4;
}

function buildHeatmapWeeks(days: UsageHeatmapDay[]): {
  weeks: HeatmapCell[][];
  monthMarkers: { weekIndex: number; label: string }[];
} {
  const byDate = new Map<string, UsageHeatmapDay>();
  let maxReqs = 0;
  for (const d of days) {
    byDate.set(d.date, d);
    if (d.requests > maxReqs) maxReqs = d.requests;
  }

  const today = new Date();
  today.setHours(0, 0, 0, 0);
  // Start 52 full weeks back aligned to Sunday so columns line up cleanly.
  const start = new Date(today);
  start.setDate(start.getDate() - 364 - start.getDay());

  const weeks: HeatmapCell[][] = [];
  const monthMarkers: { weekIndex: number; label: string }[] = [];
  let lastMonth = -1;

  const cursor = new Date(start);
  while (cursor <= today) {
    const week: HeatmapCell[] = [];
    const weekIndex = weeks.length;
    for (let dow = 0; dow < 7; dow++) {
      const date = localDateKey(cursor);
      const hit = byDate.get(date);
      const requests = hit?.requests ?? 0;
      let level: 0 | 1 | 2 | 3 | 4 = 0;
      if (requests > 0 && maxReqs > 0) {
        const ratio = requests / maxReqs;
        if (ratio <= 0.25) level = 1;
        else if (ratio <= 0.5) level = 2;
        else if (ratio <= 0.75) level = 3;
        else level = 4;
      }
      if (dow === 0) {
        const m = cursor.getMonth();
        const prevMarker = monthMarkers[monthMarkers.length - 1];
        if (m !== lastMonth && (!prevMarker || weekIndex - prevMarker.weekIndex >= 3)) {
          monthMarkers.push({ weekIndex, label: `${m + 1}月` });
          lastMonth = m;
        }
      }
      week.push({
        date,
        month: cursor.getMonth() + 1,
        dayOfMonth: cursor.getDate(),
        requests,
        tokens: hit?.tokens ?? 0,
        costCny: hit?.costCny ?? "0.00",
        level,
      });
      cursor.setDate(cursor.getDate() + 1);
    }
    weeks.push(week);
  }
  return { weeks, monthMarkers };
}

const HEATMAP_LEVEL_CLASS: Record<0 | 1 | 2 | 3 | 4, string> = {
  0: "bg-surface-3 ring-1 ring-inset ring-border/60",
  1: "bg-primary/25",
  2: "bg-primary/50",
  3: "bg-primary/75",
  4: "bg-primary",
};

function RangeTabs({
  value,
  disabled,
  onChange,
}: {
  value: UsageRange;
  disabled: boolean;
  onChange: (next: UsageRange) => void;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const hover = useFluidHover(ref, { axis: "x" });
  const shape = useShape();

  return (
    <div
      ref={ref}
      role="group"
      aria-label="统计时间范围"
      className="relative inline-flex items-center gap-0.5 rounded-lg bg-surface-2 p-0.5 ring-1 ring-border"
      {...hover.handlers}
    >
      <FluidHoverHighlight hover={hover} className={cn(shape.bg, "z-0")} />
      {RANGES.map((item, index) => {
        const active = item.value === value;
        return (
          <button
            key={item.value}
            ref={(el) => hover.registerItem(index, el)}
            type="button"
            aria-pressed={active}
            disabled={disabled}
            onClick={() => onChange(item.value)}
            className={cn(
              "relative z-10 inline-flex h-7 items-center rounded-md px-3 whitespace-nowrap transition-colors duration-80 disabled:opacity-50",
              typeClass("caption"),
              active ? "choice-active" : "choice-idle",
            )}
            style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
          >
            {item.label}
          </button>
        );
      })}
    </div>
  );
}

const ActivityHeatmap = memo(function ActivityHeatmap({ days }: { days?: UsageHeatmapDay[] }) {
  const { weeks, monthMarkers } = buildHeatmapWeeks(days ?? []);
  const scrollRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = scrollRef.current;
    if (el) el.scrollLeft = el.scrollWidth;
  }, [weeks.length]);
  return (
    <Elevated offset={2} shadowLevel={1} className="rounded-xl">
      <Card className="flex flex-col gap-3 rounded-xl p-4" aria-label="年度活跃度热力图" role="region">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className={cn(typeClass("caption"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
            近 365 天活跃度
          </span>
          <div className="flex items-center gap-1.5">
            <span className={cn(typeClass("micro"), "text-muted-foreground")}>少</span>
            {([0, 1, 2, 3, 4] as const).map((lvl) => (
              <span key={lvl} className={cn("size-[9px] rounded-[2px]", HEATMAP_LEVEL_CLASS[lvl])} aria-hidden="true" />
            ))}
            <span className={cn(typeClass("micro"), "text-muted-foreground")}>多</span>
          </div>
        </div>

        <div ref={scrollRef} className="overflow-x-auto pb-1">
          <TooltipProvider delayDuration={80} skipDelayDuration={250} disableHoverableContent>
            <div className="inline-flex flex-col gap-1.5 min-w-max">
              <div className="relative h-4">
                {monthMarkers.map((m) => (
                  <span
                    key={`${m.weekIndex}-${m.label}`}
                    className={cn(typeClass("micro"), "absolute text-muted-foreground")}
                    style={{ left: `${m.weekIndex * 11}px` }}
                  >
                    {m.label}
                  </span>
                ))}
              </div>
              <div
                role="grid"
                aria-label="近 365 天活跃度日历，使用方向键浏览日期"
                className="flex gap-[2px]"
                onKeyDown={(e) => {
                  const target = e.target as HTMLElement | null;
                  const idxAttr = target?.getAttribute("data-heatmap-idx");
                  if (idxAttr == null) return;
                  const cur = Number(idxAttr);
                  const total = weeks.reduce((sum, w) => sum + w.length, 0);
                  let next = cur;
                  if (e.key === "ArrowRight") next = Math.min(total - 1, cur + 7);
                  else if (e.key === "ArrowLeft") next = Math.max(0, cur - 7);
                  else if (e.key === "ArrowDown") next = Math.min(total - 1, cur + 1);
                  else if (e.key === "ArrowUp") next = Math.max(0, cur - 1);
                  else if (e.key === "Home") next = 0;
                  else if (e.key === "End") next = total - 1;
                  else return;
                  e.preventDefault();
                  const cellEl = e.currentTarget.querySelector<HTMLElement>(`[data-heatmap-idx="${next}"]`);
                  if (cellEl) {
                    target?.setAttribute("tabindex", "-1");
                    cellEl.setAttribute("tabindex", "0");
                    cellEl.focus();
                  }
                }}
              >
                {weeks.map((week, wi) => {
                  const baseIdx = wi * 7;
                  return (
                    <div key={wi} className="flex flex-col gap-[2px]">
                      {week.map((cell, di) => {
                        const flatIdx = baseIdx + di;
                        return (
                          <Tooltip
                            key={cell.date}
                            side="top"
                            content={
                              cell.requests > 0
                                ? `${cell.date} · ${cell.requests} 次请求 · ${formatCompactTokens(cell.tokens)} tokens · ¥${cell.costCny}`
                                : `${cell.date} · 暂无调用`
                            }
                          >
                            <span
                              tabIndex={flatIdx === 0 ? 0 : -1}
                              data-heatmap-idx={flatIdx}
                              aria-label={`${cell.date} ${cell.requests} 次请求`}
                              className={cn(
                                "block size-[9px] rounded-[2px] transition-opacity duration-80 hover:opacity-80 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
                                HEATMAP_LEVEL_CLASS[cell.level],
                              )}
                            />
                          </Tooltip>
                        );
                      })}
                    </div>
                  );
                })}
              </div>
            </div>
          </TooltipProvider>
        </div>
      </Card>
    </Elevated>
  );
});

export function UsagePage({
  usage,
  range,
  loading,
  anyConnected,
  onRangeChange,
  onRefresh,
  onGoHome,
  walletLabel,
  modelNames,
}: {
  /** Whose money this is, e.g. "个人账户". */
  walletLabel?: string;
  /** Readable names for model ids, e.g. claude-opus-5-5 → Opus 5.5. */
  modelNames?: Record<string, string>;
  usage?: UsageSnapshot;
  range: UsageRange;
  loading: boolean;
  anyConnected: boolean;
  onRangeChange: (next: UsageRange) => void;
  onRefresh: () => void;
  onGoHome: () => void;
}) {
  const rangeLabel = RANGES.find((r) => r.value === range)?.label ?? "24小时";
  // Analysis is for the curious; it stays folded until someone opens it once.
  const [showInsights, setShowInsights] = useState(() => {
    try {
      return localStorage.getItem("jieshangai:usage-analysis") === "1";
    } catch {
      return false;
    }
  });
  function toggleInsights() {
    setShowInsights((open) => {
      try {
        localStorage.setItem("jieshangai:usage-analysis", open ? "0" : "1");
      } catch {
        /* The choice then lasts for this session only. */
      }
      return !open;
    });
  }
  const currentUsage = usage?.range === range ? usage : undefined;
  const matched = !!currentUsage;

  if (!anyConnected) {
    return (
      <Elevated offset={2} shadowLevel={1} className="rounded-xl">
        <Card className="flex flex-col items-start gap-3 rounded-xl p-6">
          <h2 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
            接上助手后就能看到花费
          </h2>
          <p className={cn(typeClass("body"), "m-0 text-muted-foreground")}>
            这里会汇总当前账户实际扣了多少钱，以及每次请求的明细。
          </p>
          <Button variant="primary" size="compact" onClick={onGoHome}>
            前往首页接上
          </Button>
        </Card>
      </Elevated>
    );
  }

  const totalRequests = currentUsage?.requests ?? 0;
  const totalTokens = currentUsage?.tokens ?? 0;
  const promptTokens = currentUsage?.promptTokens ?? 0;
  const completionTokens = currentUsage?.completionTokens ?? 0;
  const costCny = currentUsage?.costCny ?? "—";

  return (
    <div className="flex flex-col gap-5">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <RangeTabs value={range} disabled={loading} onChange={onRangeChange} />
        <Button
          variant="tertiary"
          size="compact"
          leadingIcon={loading ? undefined : RefreshCw}
          loading={loading}
          disabled={loading}
          onClick={onRefresh}
        >
          {loading ? "正在读取" : "刷新数据"}
        </Button>
      </div>

      {/* Money first; volume figures are secondary. */}
      <Elevated offset={2} shadowLevel={1} className="rounded-xl">
        <Card role="region" aria-label="用量统计" className="flex flex-row flex-wrap items-end justify-between gap-4 rounded-xl px-5 py-4">
          <div className="min-w-0">
            <span className={cn(typeClass("body"), "text-muted-foreground")}>{rangeLabel}花费</span>
            <p className="m-0 text-[32px] leading-[40px] tabular-nums text-foreground" style={{ fontVariationSettings: fontWeights.semibold }}>
              {matched ? `¥${costCny}` : "—"}
            </p>
            <span className={cn(typeClass("caption"), "text-muted-foreground")}>
              {matched ? `${walletLabel || "当前账户"} 实际扣费` : loading ? "正在读取该周期数据……" : "该周期暂无可用数据"}
            </span>
          </div>
          <dl className={cn(typeClass("body"), "m-0 grid grid-cols-[auto_auto] gap-x-4 gap-y-1 text-right tabular-nums")}>
            <dt className="text-muted-foreground">请求</dt>
            <dd className="m-0 text-foreground">{matched ? `${totalRequests.toLocaleString("zh-CN")} 次` : "—"}</dd>
            <dt className="text-muted-foreground">用量</dt>
            <dd className="m-0 text-foreground" title={matched ? `输入 ${formatCompactTokens(promptTokens)} · 输出 ${formatCompactTokens(completionTokens)}` : undefined}>
              {matched ? `${formatCompactTokens(totalTokens)} Token` : "—"}
            </dd>
          </dl>
        </Card>
      </Elevated>

      {currentUsage ? (
        <UsageSample key={range} usage={currentUsage} showInsights={showInsights} heatmap={<ActivityHeatmap days={usage?.heatmap} />} modelNames={modelNames} />
      ) : (
        <Elevated offset={2} shadowLevel={1} className="order-1 rounded-xl">
          <Card className="flex flex-col gap-2 rounded-xl p-4" role="region" aria-label="花费明细">
            <h2 className={cn(typeClass("caption"), "m-0 font-semibold text-foreground")}>花费明细</h2>
            <p className={cn(typeClass("body"), "m-0 text-muted-foreground")} role="status">
              {loading ? "正在读取请求日志……" : "当前周期的日志数据不可用，请刷新重试。"}
            </p>
          </Card>
        </Elevated>
      )}

      {/* Flex order keeps: summary, request log, this toggle, then the analysis. */}
      <div className="order-2 flex justify-center">
        <Button variant="ghost" size="compact" trailingIcon={ChevronDown} aria-expanded={showInsights}
          className={showInsights ? "[&_svg]:rotate-180" : undefined} onClick={toggleInsights}>
          {showInsights ? "收起更多分析" : "查看更多分析（活跃度、模型占比、耗时）"}
        </Button>
      </div>
      {showInsights && !currentUsage && <div className="order-3"><ActivityHeatmap days={usage?.heatmap} /></div>}
    </div>
  );
}

const numberFormat = new Intl.NumberFormat("zh-CN");
const percentFormat = new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 2 });
const componentCostFormat = new Intl.NumberFormat("zh-CN", {
  minimumFractionDigits: 4, maximumFractionDigits: 8, useGrouping: false,
});

function modelLabel(id: string) {
  return id || "未知模型";
}

function SampleInsights({
  analytics,
  coverageLabel,
  modelFilter,
  onModelChange,
}: {
  analytics: UsageAnalytics;
  coverageLabel: string;
  modelFilter: string | null;
  onModelChange: (model: string | null) => void;
}) {
  const { cache, latency, legacyLatencyRows, modelBreakdown, sampleCostCny, sampleCostRoundsToZero, coverage } = analytics;
  return (
    <Elevated offset={2} shadowLevel={1} className="rounded-xl">
      <Card className="flex flex-col gap-4 rounded-xl p-4" role="region" aria-label="模型成本分布与性能洞察">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className={cn(typeClass("subtitle"), "m-0 font-semibold text-foreground")}>模型成本分布与性能洞察</h2>
          <Badge variant="solid" color="gray" size="compact">{coverageLabel}</Badge>
        </div>
        {coverage.recentRows === 0 ? (
          <p className={cn(typeClass("body"), "m-0 text-muted-foreground")}>暂无可分析的请求样本。</p>
        ) : (
          <>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="flex min-w-0 flex-col gap-1.5 rounded-lg bg-surface-2 p-3">
                <h3 className={cn(typeClass("caption"), "m-0 font-semibold text-foreground")}>输入 Token 缓存读取率</h3>
                <span className={cn(typeClass("subtitle"), "tabular-nums text-foreground")}>
                  {cache.readRatio !== null ? percentFormat.format(cache.readRatio) : "—"}
                </span>
                <span className={cn(typeClass("micro"), "text-muted-foreground")}>
                  {cache.readRatio !== null
                    ? `覆盖 ${cache.coveredRows} / ${coverage.recentRows} 条 · ${numberFormat.format(cache.readTokens)} / ${numberFormat.format(cache.eligibleInputTokens)} 输入 Token`
                    : `覆盖 0 / ${coverage.recentRows} 条 · 缺少可计算的缓存用量`}
                </span>
              </div>
              <div className="flex min-w-0 flex-col gap-1.5 rounded-lg bg-surface-2 p-3">
                <h3 className={cn(typeClass("caption"), "m-0 font-semibold text-foreground")}>请求耗时</h3>
                <div className="flex flex-wrap items-center gap-1.5 tabular-nums">
                  <Badge color="accent" size="compact">P50 {formatLatency(latency.p50)}</Badge>
                  <Badge color="accent" size="compact">P95 {formatLatency(latency.p95)}</Badge>
                </div>
                <span className={cn(typeClass("micro"), "text-muted-foreground")}>
                  {latency.sampleCount > 0
                    ? `有效耗时 ${latency.sampleCount} / ${coverage.recentRows} 条 · 平均 ${formatLatency(latency.avg)} · 最长 ${formatLatency(latency.max)}`
                    : `有效耗时 0 / ${coverage.recentRows} 条`}
                </span>
                {legacyLatencyRows > 0 && (
                  <span className={cn(typeClass("micro"), "text-muted-foreground")}>
                    {numberFormat.format(legacyLatencyRows)} 条旧记录耗时为 0 ms，已从耗时统计中排除。
                  </span>
                )}
              </div>
            </div>
            <div className="min-w-0">
              <div className="flex flex-wrap items-baseline justify-between gap-1.5 px-0.5">
                <h3 className={cn(typeClass("caption"), "m-0 font-semibold text-foreground")}>模型费用占比</h3>
                <span className={cn(typeClass("micro"), "tabular-nums text-muted-foreground")}>样本合计 ¥{sampleCostCny}</span>
              </div>
              {sampleCostRoundsToZero && (
                <p className={cn(typeClass("micro"), "mx-0.5 my-1 text-muted-foreground")}>
                  单条按分四舍五入，低于半分的消费仍计入周期总额。
                  {coverage.recentRows < coverage.periodRequests && "周期总额还包含样本之外的请求。"}
                </p>
              )}
              <div className="mt-1.5 flex max-h-64 flex-col gap-1 overflow-y-auto p-0.5">
                {modelBreakdown.map((item) => {
                  const selected = modelFilter === item.model;
                  const share = item.costSharePercent;
                  return (
                    <button
                      key={item.model}
                      type="button"
                      aria-pressed={selected}
                      onClick={() => onModelChange(selected ? null : item.model)}
                      className={cn(
                        "flex flex-col gap-1.5 rounded-lg px-2.5 py-2 text-left focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring",
                        selected ? "bg-surface-2 ring-1 ring-inset ring-border" : "hover:bg-hover",
                      )}
                    >
                      <span className="sr-only">筛选模型</span>
                      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-0.5">
                        <span className={cn(typeClass("caption"), "min-w-0 truncate font-mono text-foreground")}>
                          {`${modelLabel(item.model)} · ${numberFormat.format(item.requests)} 次`}
                        </span>
                        <span className={cn(typeClass("micro"), "tabular-nums text-muted-foreground")}>
                          ¥{item.costCny} · {share !== null ? percentFormat.format(share / 100) : "—"}
                        </span>
                      </div>
                      <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface-3" aria-hidden="true">
                        <div
                          className={cn("h-full rounded-full", selected ? "bg-fluid-accent" : "bg-primary/70")}
                          style={{ width: `${Math.min(100, Math.max(0, share ?? 0))}%` }}
                        />
                      </div>
                    </button>
                  );
                })}
              </div>
            </div>
          </>
        )}
      </Card>
    </Elevated>
  );
}

const SORT_COLUMNS: { key: UsageLogSortKey; label: string }[] = [
  { key: "time", label: "时间" },
  { key: "model", label: "模型" },
  { key: "tokens", label: "输入 / 输出" },
  { key: "latency", label: "耗时" },
  { key: "cost", label: "费用" },
];

function RequestDetails({ row, id }: { row: UsageLogRow; id: string }) {
  const billing = row.billing;
  const components = [
    { label: "输入 Token", tokens: row.promptTokens, cost: billing?.display_cny_input },
    { label: "输出 Token", tokens: row.completionTokens, cost: billing?.display_cny_output },
    ...(billing ? [
      { label: "缓存读取", tokens: billing.cache_tokens, cost: billing.display_cny_cache_read },
      { label: "缓存写入", tokens: billing.cache_write_tokens, cost: billing.display_cny_cache_write },
    ] : []),
  ];
  const hasWriteSplit = !!billing && (billing.cache_creation_tokens_5m > 0 || billing.cache_creation_tokens_1h > 0);

  return (
    <tr className="border-b border-border/60 bg-surface-2/70">
      <td colSpan={SORT_COLUMNS.length} className="px-3 py-3">
        <div id={id} role="group" aria-label={`请求 ${row.id} 的费用明细`} className="flex flex-col gap-2.5">
          <div className={cn(typeClass("caption"), "flex flex-wrap justify-between gap-2 text-foreground")}>
            <span>请求 #{row.id}</span>
            <span className="font-semibold tabular-nums">实扣 ¥{row.costCny}</span>
          </div>
          <dl className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            {components.map(({ label, tokens, cost }) => (
              <div key={label} className="rounded-md bg-background px-2.5 py-1.5 ring-1 ring-border/60">
                <dt className={cn(typeClass("micro"), "text-muted-foreground")}>{label}</dt>
                <dd className={cn(typeClass("caption"), "m-0 mt-0.5 flex flex-wrap items-baseline gap-x-1 tabular-nums text-foreground")}>
                  <span>{numberFormat.format(tokens)}</span>
                  <span className="text-muted-foreground">{cost != null ? `¥${componentCostFormat.format(cost)}` : "—"}</span>
                </dd>
              </div>
            ))}
          </dl>
          {billing ? (
            <div className={cn(typeClass("micro"), "flex flex-col gap-1 text-muted-foreground tabular-nums")}>
              <div className="flex flex-wrap gap-x-2">
                <span>缓存写入时长</span>
                <span>5 分钟 {billing.cache_creation_tokens_5m}</span>
                <span>1 小时 {billing.cache_creation_tokens_1h}</span>
              </div>
              {hasWriteSplit && (
                <span>费用以缓存写入合计显示。预先缓存长上下文会在首次写入时计费，后续对话可复用。</span>
              )}
              {billing.usage_semantic !== "anthropic" && billing.cache_tokens > 0 && (
                <span>输入 Token 已包含缓存读取量。</span>
              )}
              {components.some(({ cost }) => cost == null) && <span>— 表示该项费用未记录。</span>}
            </div>
          ) : (
            <span className={cn(typeClass("micro"), "text-muted-foreground")}>此请求未记录缓存用量及分项费用。</span>
          )}
        </div>
      </td>
    </tr>
  );
}

function UsageSample({ usage, showInsights, heatmap, modelNames }: {
  usage: UsageSnapshot;
  showInsights: boolean;
  heatmap: ReactNode;
  modelNames?: Record<string, string>;
}) {
  const [advanced, setAdvanced] = useState(false);
  const readable = (id: string) => modelNames?.[id] || modelLabel(id);
  const analytics = useMemo(() => analyzeUsage(usage), [usage]);
  const { coverage, modelBreakdown } = analytics;
  const coverageLabel = `基于最近 ${numberFormat.format(coverage.recentRows)} 条 / 周期共 ${numberFormat.format(coverage.periodRequests)} 条`;
  const [query, setQuery] = useState("");
  const [modelFilter, setModelFilter] = useState<string | null>(null);
  const [cacheHitOnly, setCacheHitOnly] = useState(false);
  const [nonZeroCostOnly, setNonZeroCostOnly] = useState(false);
  const [sort, setSort] = useState<UsageLogSort>(DEFAULT_USAGE_LOG_SORT);
  const [expandedLogId, setExpandedLogId] = useState<number | null>(null);
  const [exportStatus, setExportStatus] = useState<{
    format: UsageExportFormat;
    result: "pending" | "copied" | "downloading" | "failed";
  } | null>(null);
  const detailsPrefix = useId();
  const activeModel = modelBreakdown.some(({ model }) => model === modelFilter) ? modelFilter : null;
  const filteredLogs = useMemo(() => selectUsageLogs(usage.logs, {
    query, model: activeModel, cacheHitOnly, nonZeroCostOnly, sort,
  }), [usage.logs, query, activeModel, cacheHitOnly, nonZeroCostOnly, sort]);
  const filtersActive = Boolean(query.trim() || activeModel !== null || cacheHitOnly || nonZeroCostOnly);
  const hasLogs = coverage.recentRows > 0;

  async function handleExport(format: UsageExportFormat) {
    setExportStatus({ format, result: "pending" });
    try {
      setExportStatus({ format, result: await exportUsage(usage, format) });
    } catch {
      setExportStatus({ format, result: "failed" });
    }
  }

  const exportFormatLabel = exportStatus?.format.toUpperCase();
  const exportMessage = exportStatus && {
    pending: `正在导出 ${exportFormatLabel}……`,
    copied: `已复制 ${exportFormatLabel} 到剪贴板`,
    downloading: `已开始下载 ${exportFormatLabel}`,
    failed: `${exportFormatLabel} 导出失败，请重试。`,
  }[exportStatus.result];

  return (
    <>
      <Elevated offset={2} shadowLevel={1} className="rounded-xl order-1">
        <Card className="flex flex-col gap-3 rounded-xl p-4" aria-label="花费明细" role="region">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className={cn(typeClass("subtitle"), "m-0 font-semibold text-foreground")}>花费明细</h2>
              <Badge variant="solid" color="gray" size="compact">
                {coverage.periodRequests > coverage.recentRows
                  ? `共 ${numberFormat.format(coverage.periodRequests)} 次，以下显示最近 ${numberFormat.format(coverage.recentRows)} 次`
                  : `共 ${numberFormat.format(coverage.recentRows)} 次`}
              </Badge>
            </div>
            <DropdownMenu size="compact" disabled={exportStatus?.result === "pending"}>
              <DropdownTrigger
                render={
                  <Button variant="secondary" size="compact" leadingIcon={Download} trailingIcon={ChevronDown}>
                    导出
                  </Button>
                }
              />
              <DropdownContent align="end" sideOffset={6} className="w-56">
                <MenuItem index={0} label="导出 CSV（表格）" disabled={!hasLogs} onSelect={() => void handleExport("csv")} />
                <MenuItem index={1} label="导出 JSON（含分析）" onSelect={() => void handleExport("json")} />
              </DropdownContent>
            </DropdownMenu>
          </div>
          <div className="flex flex-wrap items-end gap-2" role="group" aria-label="筛选请求日志">
            <label className={cn(typeClass("micro"), "flex min-w-40 flex-1 flex-col gap-1 text-muted-foreground")}>
              搜索请求
              <Input type="search" size="compact" value={query} onChange={(event) => setQuery(event.target.value)} placeholder="模型或请求编号" disabled={!hasLogs} />
            </label>
            <label className={cn(typeClass("micro"), "flex min-w-36 max-w-full flex-col gap-1 text-muted-foreground")}>
              模型筛选
              <select
                className={cn(typeClass("caption"), "h-7 min-w-0 max-w-64 rounded-md border border-border bg-background px-2 text-foreground focus-visible:outline-ring disabled:opacity-50")}
                value={activeModel === null ? "" : `model:${activeModel}`}
                onChange={(event) => setModelFilter(event.target.value ? event.target.value.slice("model:".length) : null)}
                disabled={!hasLogs}
              >
                <option value="">所有模型</option>
                {modelBreakdown.map(({ model, requests }) => (
                  <option key={model} value={`model:${model}`}>{readable(model)}（{numberFormat.format(requests)} 次）</option>
                ))}
              </select>
            </label>
            <div className={cn(typeClass("caption"), "flex min-h-7 flex-wrap items-center gap-x-3 gap-y-1 text-foreground")}>
              <label className="inline-flex items-center gap-1.5 has-disabled:opacity-50">
                <input type="checkbox" checked={nonZeroCostOnly} onChange={(event) => setNonZeroCostOnly(event.target.checked)} disabled={!hasLogs} className="accent-primary" />
                只看有花费的记录
              </label>
              {/* Cache filtering is for checking a bill line by line. */}
              {advanced || cacheHitOnly ? (
                <label className="inline-flex items-center gap-1.5 has-disabled:opacity-50">
                  <input type="checkbox" checked={cacheHitOnly} onChange={(event) => setCacheHitOnly(event.target.checked)} disabled={!hasLogs} className="accent-primary" />
                  仅缓存命中
                </label>
              ) : (
                <button type="button" className="action-link text-muted-foreground hover:text-foreground disabled:opacity-50" disabled={!hasLogs} onClick={() => setAdvanced(true)}>
                  高级筛选
                </button>
              )}
            </div>
          </div>
          {filtersActive && (
            <p className={cn(typeClass("micro"), "m-0 text-muted-foreground")}>
              显示 {filteredLogs.length} 条 · 导出包含最近 {coverage.recentRows} 条
            </p>
          )}
          {exportMessage && (
            <p className={cn(typeClass("caption"), "m-0", exportStatus.result === "failed" ? "text-destructive" : "text-muted-foreground")} role={exportStatus.result === "failed" ? "alert" : "status"}>
              {exportMessage}
            </p>
          )}

          <Table size="compact">
            <TableHeader>
              <TableRow>
                {SORT_COLUMNS.map(({ key, label }) => {
                  const direction = sort.key === key ? sort.direction : undefined;
                  const Icon = direction === "ascending" ? ArrowUp : direction === "descending" ? ArrowDown : ArrowDownUp;
                  return (
                    <TableHead key={key} scope="col" aria-sort={direction} className={cn(key !== "time" && key !== "model" && "text-right")}>
                      <button
                        type="button"
                        title={key === "tokens" ? "按总 Token 排序，包含缓存用量" : undefined}
                        disabled={!hasLogs}
                        className="inline-flex items-center gap-1 whitespace-nowrap rounded px-0.5 font-medium focus-visible:outline-2 focus-visible:outline-ring enabled:hover:text-[color:var(--action-ink)]"
                        onClick={() => setSort((previous) => ({
                          key,
                          direction: previous.key === key
                            ? (previous.direction === "ascending" ? "descending" : "ascending")
                            : (key === "model" ? "ascending" : "descending"),
                        }))}
                      >
                        {label}
                        <Icon size={12} aria-hidden="true" className={cn(!direction && "text-muted-foreground")} />
                      </button>
                    </TableHead>
                  );
                })}
              </TableRow>
            </TableHeader>
            <TableBody>
              {filteredLogs.length === 0 ? (
                <TableEmpty
                  columns={SORT_COLUMNS.length}
                  title={hasLogs ? "没有符合筛选条件的请求" : "该时间段暂无请求记录"}
                  description={hasLogs ? "可调整搜索词或筛选条件。" : "发出对话后，这里会展示模型、Token 与费用明细。"}
                />
              ) : (
                filteredLogs.map((row, index) => {
                  const expanded = expandedLogId === row.id;
                  const detailsId = `${detailsPrefix}-${row.id}`;
                  const writeCost = row.billing?.display_cny_cache_write;
                  return (
                    <Fragment key={row.id}>
                      <TableRow index={index}>
                        <TableCell className="whitespace-nowrap tabular-nums">{formatLogTime(row.createdAt)}</TableCell>
                        <TableCell className="max-w-[240px] truncate text-foreground" title={modelLabel(usageModelId(row))}>
                          {readable(usageModelId(row))}
                        </TableCell>
                        <TableCell className="text-right whitespace-nowrap tabular-nums text-muted-foreground">
                          {formatCompactTokens(row.promptTokens)} / {formatCompactTokens(row.completionTokens)}
                        </TableCell>
                        <TableCell className="text-right whitespace-nowrap tabular-nums text-muted-foreground">{formatLatency(row.useTimeMs)}</TableCell>
                        <TableCell className="text-right whitespace-nowrap tabular-nums text-foreground">
                          <div className="inline-flex flex-col items-end gap-0.5">
                            <span>¥{row.costCny}</span>
                            <button
                              type="button"
                              aria-expanded={expanded}
                              aria-controls={expanded ? detailsId : undefined}
                              onClick={() => setExpandedLogId(expanded ? null : row.id)}
                              className={cn(
                                typeClass("micro"),
                                "inline-flex items-center gap-0.5 rounded px-1 py-0.5 text-[color:var(--action-ink)] hover:bg-hover focus-visible:outline-2 focus-visible:outline-ring",
                              )}
                            >
                              <span>{writeCost != null ? `缓存写入 ¥${writeCost.toFixed(2)}` : "费用明细"}</span>
                              <ChevronDown size={11} aria-hidden="true" className={cn("transition-transform duration-150", expanded && "rotate-180")} />
                            </button>
                          </div>
                        </TableCell>
                      </TableRow>
                      {expanded && <RequestDetails row={row} id={detailsId} />}
                    </Fragment>
                  );
                })
              )}
            </TableBody>
          </Table>
        </Card>
      </Elevated>
      {showInsights && (
        <div className="order-3 flex flex-col gap-5">
          {heatmap}
          <SampleInsights
            analytics={analytics}
            coverageLabel={coverageLabel}
            modelFilter={activeModel}
            onModelChange={setModelFilter}
          />
        </div>
      )}
    </>
  );
}
