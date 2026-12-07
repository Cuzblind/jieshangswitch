import type { UsageSnapshot } from "@/lib/desktop";
import { analyzeUsage } from "@/lib/usage-analytics";

export type UsageExportFormat = "csv" | "json";

const CSV_COLUMNS = [
  "range", "recent_rows", "period_requests", "request_id", "created_at_unix", "model", "cost_cny",
  "prompt_tokens", "completion_tokens", "use_time_ms", "usage_semantic", "cache_read_tokens",
  "cache_write_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens", "input_cost_cny",
  "output_cost_cny", "cache_read_cost_cny", "cache_write_cost_cny",
];

function csvCell(value: string | number | undefined): string {
  if (typeof value === "number") return Number.isFinite(value) ? String(value) : "";
  if (value === undefined) return "";

  const normalized = value.normalize("NFKC");
  const startsFormula = /^[\t\r\n]|^[\s\p{Cf}\p{Cc}]*[=+@-]/u.test(normalized);
  const safe = startsFormula ? `'${value}` : value;
  return /[",\t\r\n]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe;
}

export function buildUsageCsv(usage: UsageSnapshot): string {
  const lines = usage.logs.map((row) => {
    const { billing } = row;
    // Plain ledger decimals are safe as numeric cells, including a minus sign.
    const cost = row.costCny === row.costCny.trim() && /^-?\d+\.\d{2}$/.test(row.costCny)
      ? row.costCny
      : csvCell(row.costCny);
    return [
      csvCell(usage.range), usage.logs.length, csvCell(usage.requests), csvCell(row.id), csvCell(row.createdAt), csvCell(row.model), cost,
      csvCell(row.promptTokens), csvCell(row.completionTokens), csvCell(row.useTimeMs), csvCell(billing?.usage_semantic),
      csvCell(billing?.cache_tokens), csvCell(billing?.cache_write_tokens),
      csvCell(billing?.cache_creation_tokens_5m), csvCell(billing?.cache_creation_tokens_1h),
      csvCell(billing?.display_cny_input), csvCell(billing?.display_cny_output),
      csvCell(billing?.display_cny_cache_read), csvCell(billing?.display_cny_cache_write),
    ].join(",");
  });
  return [CSV_COLUMNS.join(","), ...lines].join("\r\n") + "\r\n";
}

export function buildUsageJson(usage: UsageSnapshot): string {
  return JSON.stringify({
    range: usage.range,
    ...analyzeUsage(usage),
    recentRows: usage.logs,
  }, null, 2);
}

export async function exportUsage(
  usage: UsageSnapshot,
  format: UsageExportFormat,
): Promise<"copied" | "downloading"> {
  const content = format === "csv" ? buildUsageCsv(usage) : buildUsageJson(usage);
  try {
    await navigator.clipboard.writeText(content);
    return "copied";
  } catch {
    // Desktop webviews can deny clipboard access.
  }

  const type = format === "csv" ? "text/csv;charset=utf-8" : "application/json";
  const urlApi = URL;
  const url = urlApi.createObjectURL(new Blob([content], { type }));
  const link = document.createElement("a");
  link.href = url;
  link.download = `jieshangai-usage-${usage.range}.${format}`;
  try {
    document.body.append(link);
    link.click();
    return "downloading";
  } finally {
    link.remove();
    window.setTimeout(() => urlApi.revokeObjectURL(url), 1000);
  }
}
