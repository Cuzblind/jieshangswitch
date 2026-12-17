import type { ComponentProps } from "react";
import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { UsagePage } from "@/components/UsagePage";
import type { UsageLogRow, UsageSnapshot } from "@/lib/desktop";
import { analyzeUsage, selectUsageLogs } from "@/lib/usage-analytics";
import { buildUsageCsv, buildUsageJson } from "@/lib/usage-export";

function log(id: number, overrides: Partial<UsageLogRow> = {}): UsageLogRow {
  return {
    id,
    createdAt: 1796135400 + id,
    model: "claude-opus-4-8",
    promptTokens: 100,
    completionTokens: 10,
    costCny: "0.10",
    useTimeMs: 200,
    ...overrides,
  };
}

function billing(overrides: Partial<NonNullable<UsageLogRow["billing"]>> = {}) {
  return {
    cache_tokens: 0, cache_write_tokens: 0, cache_creation_tokens_5m: 0, cache_creation_tokens_1h: 0,
    ...overrides,
  };
}

function snapshot(logs: UsageLogRow[], overrides: Partial<UsageSnapshot> = {}): UsageSnapshot {
  return {
    range: "24h", requests: logs.length, costCny: "12.34", tokens: 1900,
    promptTokens: 1600, completionTokens: 300, heatmap: [], logs,
    ...overrides,
  };
}

function showUsage(overrides: Partial<ComponentProps<typeof UsagePage>> = {}) {
  return render(
    <UsagePage
      range="24h"
      loading={false}
      anyConnected
      onRangeChange={vi.fn()}
      onRefresh={vi.fn()}
      onGoHome={vi.fn()}
      {...overrides}
    />,
  );
}

const recentLogs = () => within(screen.getByRole("region", { name: "花费明细" }));
// Export sits in one menu: open it, then pick the format.
async function exportAs(user: ReturnType<typeof userEvent.setup>, format: "CSV" | "JSON") {
  await user.click(recentLogs().getByRole("button", { name: "导出" }));
  await user.click(await screen.findByRole("menuitem", { name: new RegExp(`导出 ${format}`) }));
}
const insights = () => within(screen.getByRole("region", { name: "模型成本分布与性能洞察" }));

beforeEach(() => {
  // These tests read the analysis; the folded default has its own test below.
  localStorage.setItem("jieshangai:usage-analysis", "1");
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe("usage page layout", () => {
  it("leads with money and keeps the analysis folded until asked for", async () => {
    localStorage.removeItem("jieshangai:usage-analysis");
    showUsage({ usage: snapshot([log(1), log(2)], { costCny: "12.34" }) });
    expect(within(screen.getByRole("region", { name: "用量统计" })).getByText("¥12.34")).toBeVisible();
    expect(screen.getByRole("region", { name: "花费明细" })).toBeVisible();
    expect(screen.queryByRole("region", { name: "模型成本分布与性能洞察" })).toBeNull();
    const toggle = screen.getByRole("button", { name: /查看更多分析/ });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    await userEvent.click(toggle);
    expect(screen.getByRole("region", { name: "模型成本分布与性能洞察" })).toBeVisible();
    expect(localStorage.getItem("jieshangai:usage-analysis")).toBe("1");
  });
});

describe("usage analytics", () => {
  it("adds exact cents per model and keeps full-period ledger totals separate", () => {
    const data = snapshot([
      log(1, { model: " vendor/opus-v1 ", costCny: "0.10" }),
      log(2, { model: "vendor/opus-v1", costCny: "0.20" }),
      log(3, { model: "vendor/opus-v1", costCny: "0.01" }),
      log(4, { model: "vendor/Opus-v1", costCny: "0.09" }),
    ], { requests: 240, costCny: "88.76" });
    const result = analyzeUsage(data);

    expect(result.periodTotals).toEqual({
      costCny: "88.76", requests: 240, tokens: 1900, promptTokens: 1600, completionTokens: 300,
    });
    expect(result.coverage).toEqual({ recentRows: 4, periodRequests: 240 });
    expect(result.sampleCostCny).toBe("0.40");
    expect(result.modelBreakdown).toMatchObject([
      { model: "vendor/opus-v1", requests: 3, costCny: "0.31", costSharePercent: 77.5, tokens: 330 },
      { model: "vendor/Opus-v1", requests: 1, costCny: "0.09", costSharePercent: 22.5, tokens: 110 },
    ]);
    expect(analyzeUsage(snapshot([
      log(1, { costCny: "900719925474099.99" }),
      log(2, { costCny: "0.01" }),
    ])).modelBreakdown[0].costCny).toBe("900719925474100.00");
    expect(analyzeUsage(snapshot([log(1, { costCny: "0.00" })])).modelBreakdown[0].costSharePercent).toBeNull();
  });

  it("weights cache reads by covered input, using stored Anthropic and inclusive semantics", () => {
    const anthropic = log(1, {
      billing: billing({
        usage_semantic: "anthropic",
        cache_tokens: 200, cache_write_tokens: 700, cache_creation_tokens_5m: 100, cache_creation_tokens_1h: 600,
      }),
    });
    const inclusive = log(2, {
      model: "gpt",
      promptTokens: 1000,
      billing: billing({ cache_tokens: 300, cache_write_tokens: 800 }),
    });
    const noHit = log(3, { model: "gpt", promptTokens: 500, billing: billing({ display_cny_input: 0.1 }) });
    const missing = log(4, { model: "gpt", promptTokens: 9000 });
    const noInput = log(5, { promptTokens: 0, billing: billing() });
    const result = analyzeUsage(snapshot([anthropic, inclusive, noHit, missing, noInput]));

    expect(result.cache).toEqual({ coveredRows: 3, eligibleInputTokens: 2500, readTokens: 500, readRatio: 0.2 });
    expect(result.modelBreakdown).toContainEqual(expect.objectContaining({
      model: "claude-opus-4-8", requests: 2, tokens: 1020, promptTokens: 100, completionTokens: 20,
      billingRows: 2, cacheReadTokens: 200, cacheWriteTokens: 700, cacheWrite5mTokens: 100, cacheWrite1hTokens: 600,
    }));
    expect(result.modelBreakdown).toContainEqual(expect.objectContaining({
      model: "gpt", requests: 3, tokens: 10530, promptTokens: 10500, billingRows: 2,
    }));
    expect(analyzeUsage(snapshot([missing, noInput])).cache).toEqual({
      coveredRows: 0, eligibleInputTokens: 0, readTokens: 0, readRatio: null,
    });
    expect(analyzeUsage(snapshot([
      log(1, { promptTokens: 0, billing: billing({ usage_semantic: "anthropic", cache_tokens: 400 }) }),
    ])).cache.readRatio).toBe(1);
  });

  it("calculates nearest-rank percentiles from finite positive duration samples", () => {
    const rows = Array.from({ length: 20 }, (_, index) => log(index + 1, { useTimeMs: 200 - index * 10 }));
    const invalid = [0, -1, NaN, Infinity].map((useTimeMs, index) => log(21 + index, { useTimeMs }));
    expect(analyzeUsage(snapshot([...rows, ...invalid])).latency).toEqual({
      sampleCount: 20, avg: 105, p50: 100, p95: 190, max: 200,
    });
    expect(analyzeUsage(snapshot(invalid)).latency).toEqual({
      sampleCount: 0, avg: null, p50: null, p95: null, max: null,
    });
  });

  it("tracks legacy zero durations and recognizes a rounded-zero sample with positive period cost", () => {
    const rows = [
      log(1, { costCny: "0.00", useTimeMs: 0 }), log(2, { costCny: "0.00", useTimeMs: 0 }),
      log(3, { costCny: "0.00", useTimeMs: -1 }), log(4, { costCny: "0.00", useTimeMs: 150 }),
    ];
    expect(analyzeUsage(snapshot(rows, { costCny: "0.01" }))).toMatchObject({
      legacyLatencyRows: 2, latency: { sampleCount: 1, p50: 150 }, sampleCostCny: "0.00", sampleCostRoundsToZero: true,
    });
    expect(analyzeUsage(snapshot(rows, { costCny: "0.00" })).sampleCostRoundsToZero).toBe(false);
    expect(analyzeUsage(snapshot([])).sampleCostRoundsToZero).toBe(false);
    expect(analyzeUsage(snapshot([log(5, { costCny: "unknown" })])).sampleCostRoundsToZero).toBe(false);
  });

  it("combines search and filters and breaks sort ties by newest time and ID", () => {
    const sameTime = 1796135405;
    const rows = [
      log(10, { model: "gpt", createdAt: sameTime, costCny: "1.00", useTimeMs: 0 }),
      log(12, { model: "claude", createdAt: sameTime, billing: billing({ cache_tokens: 10 }) }),
      log(13, {
        model: "claude", createdAt: sameTime, costCny: "0.00", useTimeMs: 10,
        billing: billing({ usage_semantic: "anthropic", cache_tokens: 200 }),
      }),
      log(9, { model: "claude", createdAt: sameTime - 1 }),
    ];
    const ids = (options?: Parameters<typeof selectUsageLogs>[1]) => selectUsageLogs(rows, options).map(({ id }) => id);
    expect(ids()).toEqual([13, 12, 10, 9]);
    expect(ids({ query: " CLAUDE  12 ", model: "claude", cacheHitOnly: true, nonZeroCostOnly: true })).toEqual([12]);
    expect(ids({ model: "claude", cacheHitOnly: true })).toEqual([13, 12]);
    expect(ids({ sort: { key: "cost", direction: "ascending" } })).toEqual([13, 12, 9, 10]);
    expect(ids({ sort: { key: "latency", direction: "descending" } })).toEqual([12, 9, 13, 10]);
    expect(ids({ sort: { key: "tokens", direction: "descending" } })).toEqual([13, 12, 10, 9]);
    expect(ids({ sort: { key: "model", direction: "ascending" } })).toEqual([13, 12, 9, 10]);
    expect(rows.map(({ id }) => id)).toEqual([10, 12, 13, 9]);
  });
});

describe("usage serialization", () => {
  it("serializes scoped CSV cells with CRLF, RFC-4180 escaping and formula protection", () => {
    const data = snapshot([
      log(1, { model: '  =SUM(1,2),"quoted"\r\nnext', costCny: "-0.10" }),
      log(2, { model: "＋123", billing: billing({ usage_semantic: "@formula" }) }),
      log(3, { model: '\tordinary', costCny: "-0.10\n" }),
      log(4, { model: 'vendor,"model"' }),
    ], { range: "7d", requests: 350 });

    const csv = buildUsageCsv(data);
    expect(csv).toMatch(/^range,recent_rows,period_requests,request_id.*\r\n7d,4,350,1,/);
    expect(csv).toContain(`,"'  =SUM(1,2),""quoted""\r\nnext",-0.10,`);
    expect(csv).toContain(`,'＋123,0.10,100,10,200,'@formula,`);
    expect(csv).toContain(`,"'\tordinary","'-0.10\n",`);
    expect(csv).toContain(',"vendor,""model""",0.10,');
    expect(csv.endsWith("\r\n")).toBe(true);
  });

  it("exports structured JSON with ledger totals, sample metadata, analytics and untouched rows", () => {
    const rows = [
      log(1, { billing: billing({ display_cny_cache_read: 0.00001834 }) }),
      log(2, { model: " gpt " }),
    ];
    const json = JSON.parse(buildUsageJson(snapshot(rows, { requests: 300, range: "7d" })));
    expect(json).toMatchObject({
      range: "7d",
      coverage: { recentRows: 2, periodRequests: 300 },
      periodTotals: { costCny: "12.34", requests: 300, tokens: 1900 },
      sampleCostCny: "0.20",
      latency: { sampleCount: 2, p95: 200 },
      modelBreakdown: [{ model: "claude-opus-4-8", costCny: "0.10" }, { model: "gpt", costCny: "0.10" }],
      recentRows: rows,
    });
  });
});

describe("UsagePage", () => {
  it("explains excluded zero durations and why a rounded-zero sample can have a positive period total", () => {
    showUsage({ usage: snapshot([
      log(1, { costCny: "0.00", useTimeMs: 0 }), log(2, { costCny: "0.00", useTimeMs: 150 }),
    ], { requests: 100, costCny: "0.01" }) });

    expect(insights().getByText("基于最近 2 条 / 周期共 100 条")).toBeVisible();
    expect(insights().getByText("P50 150ms")).toBeVisible();
    expect(insights().getByText("1 条旧记录耗时为 0 ms，已从耗时统计中排除。")).toBeVisible();
    expect(insights().getByText("样本合计 ¥0.00")).toBeVisible();
    expect(insights().getByText("单条按分四舍五入，低于半分的消费仍计入周期总额。周期总额还包含样本之外的请求。")).toBeVisible();
    expect(within(screen.getByRole("region", { name: "用量统计" })).getByText("¥0.01")).toBeVisible();
  });

  it("shows period totals and clearly scopes the insights and logs to the recent 30 rows", () => {
    const logs = Array.from({ length: 30 }, (_, index) => log(index + 1, {
      billing: index < 2 ? billing({ cache_tokens: 50 }) : undefined,
    }));
    showUsage({ usage: snapshot(logs, { requests: 245, costCny: "67.20" }) });

    expect(within(screen.getByRole("region", { name: "用量统计" })).getByText("¥67.20")).toBeVisible();
    expect(insights().getByText("基于最近 30 条 / 周期共 245 条")).toBeVisible();
    expect(recentLogs().getByText("共 245 次，以下显示最近 30 次")).toBeVisible();
    expect(insights().getByText("样本合计 ¥3.00")).toBeVisible();
    expect(insights().getByText("50%")).toBeVisible();
    expect(insights().getByText(/覆盖 2 \/ 30 条/)).toBeVisible();
    expect(insights().getByText("P50 200ms")).toBeVisible();
    expect(insights().getByText("P95 200ms")).toBeVisible();
  });

  it("filters by search and model, toggles cache and cost filters, and exposes the active sort", async () => {
    const user = userEvent.setup();
    showUsage({ usage: snapshot([
      log(1, { model: "alpha", costCny: "0.40", billing: billing({ cache_tokens: 20 }) }),
      log(2, { model: "alpha", costCny: "0.00", billing: billing({ cache_tokens: 10 }) }),
      log(3, { model: "beta", costCny: "0.20" }),
    ]) });
    const logs = recentLogs();
    const visibleModels = () => logs.getAllByRole("row").slice(1).map((row) => within(row).getAllByRole("cell")[1].textContent);
    expect(visibleModels()).toEqual(["beta", "alpha", "alpha"]);
    expect(logs.getByRole("columnheader", { name: "时间" })).toHaveAttribute("aria-sort", "descending");

    const costSort = logs.getByRole("button", { name: "费用" });
    await user.click(costSort);
    expect(visibleModels()).toEqual(["alpha", "beta", "alpha"]);
    expect(logs.getByRole("columnheader", { name: "费用" })).toHaveAttribute("aria-sort", "descending");
    expect(logs.getByRole("columnheader", { name: "时间" })).not.toHaveAttribute("aria-sort");
    await user.click(costSort);
    expect(logs.getByRole("columnheader", { name: "费用" })).toHaveAttribute("aria-sort", "ascending");
    expect(logs.getAllByRole("row")[1]).toHaveTextContent("¥0.00");

    const model = logs.getByRole("combobox", { name: "模型筛选" });
    await user.selectOptions(model, "model:beta");
    expect(visibleModels()).toEqual(["beta"]);
    await user.click(insights().getByRole("button", { name: /^筛选模型 alpha/ }));
    expect(model).toHaveValue("model:alpha");
    expect(visibleModels()).toEqual(["alpha", "alpha"]);

    await user.click(logs.getByRole("checkbox", { name: "只看有花费的记录" }));
    await user.click(logs.getByRole("button", { name: "高级筛选" }));
    await user.click(logs.getByRole("checkbox", { name: "仅缓存命中" }));
    expect(visibleModels()).toEqual(["alpha"]);
    const search = logs.getByRole("searchbox", { name: "搜索请求" });
    fireEvent.change(search, { target: { value: "BETA" } });
    expect(logs.getByText("没有符合筛选条件的请求")).toBeVisible();
    fireEvent.change(search, { target: { value: "ALPHA 1" } });
    expect(visibleModels()).toEqual(["alpha"]);
    expect(logs.getByText("显示 1 条 · 导出包含最近 3 条")).toBeVisible();
  });

  it("expands keyboard-accessible details with stored fees and both write durations", async () => {
    const user = userEvent.setup();
    showUsage({ usage: snapshot([
      log(222, {
        costCny: "2.02", promptTokens: 5211, completionTokens: 207,
        billing: billing({
          usage_semantic: "anthropic", cache_tokens: 125, cache_write_tokens: 77789,
          cache_creation_tokens_5m: 10, cache_creation_tokens_1h: 77779,
          display_cny_input: 0.058, display_cny_output: 0.017,
          display_cny_cache_read: 0.0007, display_cny_cache_write: 1.9444874,
        }),
      }),
      log(223),
    ]) });
    const logs = recentLogs();
    const trigger = logs.getByRole("button", { name: "缓存写入 ¥1.94" });
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    trigger.focus();
    await user.keyboard("{Enter}");

    const detail = logs.getByRole("group", { name: "请求 222 的费用明细" });
    expect(trigger).toHaveAttribute("aria-controls", detail.id);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(within(detail).getByText("实扣 ¥2.02")).toBeVisible();
    expect(detail).toHaveTextContent("输入 Token5,211¥0.0580");
    expect(detail).toHaveTextContent("输出 Token207¥0.0170");
    expect(detail).toHaveTextContent("缓存读取125¥0.0007");
    expect(detail).toHaveTextContent("缓存写入77,789¥1.9444874");
    expect(within(detail).getByText("5 分钟 10")).toBeVisible();
    expect(within(detail).getByText("1 小时 77779")).toBeVisible();
    expect(within(detail).getByText(/费用以缓存写入合计显示/)).toBeVisible();

    await user.keyboard("{Enter}");
    expect(detail).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
    await user.click(logs.getByRole("button", { name: "费用明细" }));
    expect(logs.getByText("此请求未记录缓存用量及分项费用。")).toBeVisible();
  });

  it("copies CSV and JSON with inline status and exports all recent rows while filtered", async () => {
    const user = userEvent.setup();
    const copy = vi.spyOn(navigator.clipboard, "writeText");
    const usage = snapshot([log(1, { model: "alpha" }), log(2, { model: "beta" })]);
    showUsage({ usage });
    const logs = recentLogs();
    await user.selectOptions(logs.getByRole("combobox", { name: "模型筛选" }), "model:beta");
    await exportAs(user, "CSV");
    expect(copy).toHaveBeenLastCalledWith(buildUsageCsv(usage));
    expect(logs.getByRole("status")).toHaveTextContent("已复制 CSV 到剪贴板");
    await exportAs(user, "JSON");
    expect(copy).toHaveBeenLastCalledWith(buildUsageJson(usage));
    expect(logs.getByRole("status")).toHaveTextContent("已复制 JSON 到剪贴板");
  });

  it("falls back to a Blob download when clipboard is denied and reports download errors inline", async () => {
    const user = userEvent.setup();
    vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("Clipboard denied"));
    const objectUrl = vi.fn<(blob: Blob) => string>().mockReturnValue("blob:usage");
    vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL: objectUrl, revokeObjectURL: vi.fn() }));
    const downloadNames: string[] = [];
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      downloadNames.push(this.download);
    });
    showUsage({ usage: snapshot([log(1)]) });
    const logs = recentLogs();
    await exportAs(user, "CSV");
    expect(downloadNames).toEqual(["jieshangai-usage-24h.csv"]);
    expect(objectUrl.mock.calls[0][0]).toBeInstanceOf(Blob);
    expect(objectUrl.mock.calls[0][0].type).toBe("text/csv;charset=utf-8");
    expect(logs.getByRole("status")).toHaveTextContent("已开始下载 CSV");

    objectUrl.mockImplementationOnce(() => { throw new Error("Blob unavailable"); });
    await exportAs(user, "JSON");
    expect(logs.getByRole("alert")).toHaveTextContent("JSON 导出失败，请重试。");
    expect(logs.getByRole("button", { name: "导出" })).toBeEnabled();
  });

  it("distinguishes an empty snapshot from loading or unavailable usage", async () => {
    const refresh = vi.fn();
    const { rerender } = showUsage({ usage: snapshot([]), onRefresh: refresh });
    expect(insights().getByText("基于最近 0 条 / 周期共 0 条")).toBeVisible();
    expect(insights().getByText("暂无可分析的请求样本。")).toBeVisible();
    expect(recentLogs().getByText("该时间段暂无请求记录")).toBeVisible();
    await userEvent.click(recentLogs().getByRole("button", { name: "导出" }));
    expect(await screen.findByRole("menuitem", { name: /导出 CSV/ })).toHaveAttribute("aria-disabled", "true");
    await userEvent.keyboard("{Escape}");

    const props = { range: "7d", anyConnected: true, onRangeChange: vi.fn(), onRefresh: refresh, onGoHome: vi.fn() } as const;
    const previousUsage = snapshot([log(1)]);
    rerender(<UsagePage {...props} loading usage={previousUsage} />);
    expect(recentLogs().getByRole("status")).toHaveTextContent("正在读取请求日志");
    expect(screen.queryByText("¥12.34")).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "模型成本分布与性能洞察" })).not.toBeInTheDocument();
    rerender(<UsagePage {...props} loading={false} usage={previousUsage} />);
    expect(recentLogs().getByRole("status")).toHaveTextContent("当前周期的日志数据不可用");
    await userEvent.click(screen.getByRole("button", { name: "刷新数据" }));
    expect(refresh).toHaveBeenCalledOnce();
  });
});
