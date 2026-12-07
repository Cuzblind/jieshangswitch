import type { UsageLogRow, UsageSnapshot } from "@/lib/desktop";

type UsageTotals = Pick<UsageSnapshot, "costCny" | "requests" | "tokens" | "promptTokens" | "completionTokens">;

interface ModelTotals {
  model: string;
  requests: number;
  tokens: number;
  promptTokens: number;
  completionTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  cacheWrite5mTokens: number;
  cacheWrite1hTokens: number;
  billingRows: number;
}

export interface UsageModelBreakdown extends ModelTotals {
  costCny: string;
  costSharePercent: number | null;
}

export type UsageLogSortKey = "time" | "model" | "tokens" | "latency" | "cost";
export interface UsageLogSort {
  key: UsageLogSortKey;
  direction: "ascending" | "descending";
}

export const DEFAULT_USAGE_LOG_SORT: UsageLogSort = { key: "time", direction: "descending" };

// The ledger already supplies per-request amounts rounded to cents.
function parseCents(amount: string): bigint | null {
  const parts = /^([+-]?)(\d+)(?:\.(\d{1,2}))?$/.exec(amount.trim());
  if (!parts) return null;
  const [, sign, yuan, fraction = ""] = parts;
  const cents = BigInt(yuan) * 100n + BigInt(fraction.padEnd(2, "0"));
  return sign === "-" ? -cents : cents;
}

function formatCents(cents: bigint): string {
  const absolute = cents < 0n ? -cents : cents;
  return `${cents < 0n ? "-" : ""}${absolute / 100n}.${String(absolute % 100n).padStart(2, "0")}`;
}

export function usageModelId(row: UsageLogRow): string {
  // Keep case and suffixes from the gateway's model ID.
  return row.model.trim();
}

function tokenCount(value?: number): number | null {
  return value != null && Number.isSafeInteger(value) && value >= 0 ? value : null;
}

function inputTokens(row: UsageLogRow): number {
  const prompt = tokenCount(row.promptTokens) ?? 0;
  const billing = row.billing;
  return billing?.usage_semantic === "anthropic"
    ? prompt + (tokenCount(billing.cache_tokens) ?? 0) + (tokenCount(billing.cache_write_tokens) ?? 0)
    : prompt;
}

function latencyMs(row: UsageLogRow): number | null {
  return Number.isFinite(row.useTimeMs) && row.useTimeMs > 0 ? row.useTimeMs : null;
}

function compare<T extends number | bigint | string>(a: T, b: T): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

function summarizeLatency(samples: number[]) {
  samples.sort((a, b) => a - b);
  const sampleCount = samples.length;
  // Nearest rank returns an observed duration, including for small samples.
  return {
    sampleCount,
    avg: sampleCount ? samples.reduce((sum, ms) => sum + ms, 0) / sampleCount : null,
    p50: samples[Math.ceil(sampleCount * 0.5) - 1] ?? null,
    p95: samples[Math.ceil(sampleCount * 0.95) - 1] ?? null,
    max: samples[sampleCount - 1] ?? null,
  };
}

export function analyzeUsage(usage: UsageSnapshot) {
  const { costCny, requests, tokens, promptTokens, completionTokens, logs } = usage;
  const periodTotals: UsageTotals = { costCny, requests, tokens, promptTokens, completionTokens };
  const models = new Map<string, ModelTotals & { cents: bigint }>();
  const latencies: number[] = [];
  let sampleCents = 0n;
  let costRows = 0;
  let legacyLatencyRows = 0;
  let coveredRows = 0;
  let eligibleInputTokens = 0;
  let cacheReadTokens = 0;

  for (const row of logs) {
    const model = usageModelId(row);
    let totals = models.get(model);
    if (!totals) {
      totals = {
        model, cents: 0n, requests: 0, tokens: 0, promptTokens: 0, completionTokens: 0,
        cacheReadTokens: 0, cacheWriteTokens: 0, cacheWrite5mTokens: 0, cacheWrite1hTokens: 0, billingRows: 0,
      };
      models.set(model, totals);
    }
    const recordedCents = parseCents(row.costCny);
    const cents = recordedCents ?? 0n;
    if (recordedCents !== null) costRows += 1;
    const prompt = tokenCount(row.promptTokens);
    const completion = tokenCount(row.completionTokens) ?? 0;
    const input = inputTokens(row);
    totals.cents += cents;
    totals.requests += 1;
    totals.tokens += input + completion;
    totals.promptTokens += prompt ?? 0;
    totals.completionTokens += completion;
    sampleCents += cents;

    const elapsed = latencyMs(row);
    if (elapsed !== null) latencies.push(elapsed);
    else if (row.useTimeMs === 0) legacyLatencyRows += 1;

    const billing = row.billing;
    if (!billing) continue;
    const read = tokenCount(billing.cache_tokens);
    const write = tokenCount(billing.cache_write_tokens);
    totals.billingRows += 1;
    totals.cacheReadTokens += read ?? 0;
    totals.cacheWriteTokens += write ?? 0;
    totals.cacheWrite5mTokens += tokenCount(billing.cache_creation_tokens_5m) ?? 0;
    totals.cacheWrite1hTokens += tokenCount(billing.cache_creation_tokens_1h) ?? 0;

    if (prompt !== null && read !== null && input > 0 && read <= input &&
        (billing.usage_semantic !== "anthropic" || write !== null)) {
      coveredRows += 1;
      eligibleInputTokens += input;
      cacheReadTokens += read;
    }
  }

  const modelBreakdown: UsageModelBreakdown[] = Array.from(models.values())
    .sort((a, b) => compare(b.cents, a.cents) || b.requests - a.requests || compare(a.model, b.model))
    .map(({ cents, ...model }) => {
      const half = sampleCents / 2n;
      const scaledCents = cents * 10_000n + (cents < 0n ? -half : half);
      return {
        ...model,
        costCny: formatCents(cents),
        costSharePercent: sampleCents > 0n ? Number(scaledCents / sampleCents) / 100 : null,
      };
    });

  return {
    periodTotals,
    coverage: { recentRows: logs.length, periodRequests: requests },
    sampleCostCny: formatCents(sampleCents),
    sampleCostRoundsToZero: costRows > 0 && costRows === logs.length && sampleCents === 0n && (parseCents(costCny) ?? 0n) > 0n,
    legacyLatencyRows,
    modelBreakdown,
    cache: {
      coveredRows,
      eligibleInputTokens,
      readTokens: cacheReadTokens,
      readRatio: eligibleInputTokens > 0 ? cacheReadTokens / eligibleInputTokens : null,
    },
    latency: summarizeLatency(latencies),
  };
}

export type UsageAnalytics = ReturnType<typeof analyzeUsage>;

function sortValue(row: UsageLogRow, key: UsageLogSortKey) {
  switch (key) {
    case "time": return row.createdAt;
    case "model": return usageModelId(row);
    case "tokens": return inputTokens(row) + (tokenCount(row.completionTokens) ?? 0);
    case "latency": return latencyMs(row);
    case "cost": return parseCents(row.costCny);
  }
}

export function selectUsageLogs(
  logs: readonly UsageLogRow[],
  {
    query = "",
    model = null,
    cacheHitOnly = false,
    nonZeroCostOnly = false,
    sort = DEFAULT_USAGE_LOG_SORT,
  }: {
    query?: string;
    model?: string | null;
    cacheHitOnly?: boolean;
    nonZeroCostOnly?: boolean;
    sort?: UsageLogSort;
  } = {},
): UsageLogRow[] {
  const terms = query.toLowerCase().trim().split(/\s+/).filter(Boolean);
  const direction = sort.direction === "ascending" ? 1 : -1;
  return logs
    .filter((row) => {
      const id = usageModelId(row);
      if (model !== null && id !== model) return false;
      if (cacheHitOnly && (tokenCount(row.billing?.cache_tokens) ?? 0) === 0) return false;
      if (nonZeroCostOnly && (parseCents(row.costCny) ?? 0n) === 0n) return false;
      const searchable = `${id.toLowerCase()} ${row.id}`;
      return terms.every((term) => searchable.includes(term));
    })
    .map((row) => ({ row, value: sortValue(row, sort.key) }))
    .sort((a, b) => {
      const order = a.value === null || b.value === null
        ? Number(a.value === null) - Number(b.value === null)
        : direction * compare(a.value, b.value);
      return order || compare(b.row.createdAt, a.row.createdAt) || compare(b.row.id, a.row.id);
    })
    .map(({ row }) => row);
}
