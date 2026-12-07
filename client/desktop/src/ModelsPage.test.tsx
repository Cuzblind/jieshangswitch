import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ModelsPage } from "@/components/ModelsPage";
import type { CatalogModel, CatalogSnapshot } from "@/lib/desktop";
import { buildModelCliCommand, estimateModelCost, loadPinnedModels, PINNED_MODELS_STORAGE_KEY } from "@/lib/model-preferences";

const zebra: CatalogModel = {
  id: "claude-zebra",
  display_name: "Zebra",
  vendor: "Anthropic",
  context_window: 200_000,
  input_cny: 12,
  output_cny: 3,
  is_latest: true,
};
const bravo: CatalogModel = {
  id: "claude-bravo",
  display_name: "Bravo",
  vendor: "Anthropic",
  context_window: 128_000,
  input_cny: 6,
  output_cny: 24,
  is_recommended: true,
  role_label: "日常主力",
};
const alpha: CatalogModel = {
  id: "deepseek/alpha",
  display_name: "Alpha",
  vendor: "DeepSeek",
  context_window: 32_000,
  price_label: "免费",
  is_cn_alternative: true,
};
const delta: CatalogModel = {
  id: "gemini-delta",
  display_name: "Delta",
  vendor: "Google",
  context_window: 1_000_000,
  output_cny: 1,
};
const catalog: CatalogSnapshot = {
  enabled: true,
  agent: "claude_code",
  version: 1,
  tier: "balanced",
  default_model: zebra.id,
  models: [zebra, bravo, alpha, delta],
};
const codexCatalog: CatalogSnapshot = {
  ...catalog,
  agent: "codex",
  default_model: "gpt-5.4",
  models: [{ id: "gpt-5.4", vendor: "OpenAI" }, alpha],
};
const baseProps = { connected: true, loading: false, onRefresh: vi.fn(), onGoHome: vi.fn() };

function favoriteButton(model: CatalogModel) {
  return screen.getByRole("button", { name: `收藏 ${model.id}` });
}

function compareButton(model: CatalogModel) {
  return screen.getByRole("button", { name: `对比 ${model.id}` });
}

function comparison() {
  return within(screen.getByRole("region", { name: "模型对比与费用估算" }));
}

function comparisonValues(label: string) {
  const row = comparison().getByRole("rowheader", { name: label }).closest("tr");
  if (!row) throw new Error(`缺少对比行 ${label}`);
  return within(row).getAllByRole("cell").map((cell) => cell.textContent);
}

beforeEach(() => window.localStorage.clear());
afterEach(() => vi.restoreAllMocks());

describe("ModelsPage favorites", () => {
  it("persists favorites per assistant across remounts and supports unpinning from the favorites filter", async () => {
    const user = userEvent.setup();
    const { unmount } = render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    await user.click(favoriteButton(alpha));
    expect(favoriteButton(alpha)).toHaveAttribute("aria-pressed", "true");
    expect(loadPinnedModels()).toEqual({ claude: [alpha.id], codex: [] });
    unmount();

    const { rerender } = render(<ModelsPage {...baseProps} agent="codex" catalog={codexCatalog} />);
    expect(favoriteButton(alpha)).toHaveAttribute("aria-pressed", "false");
    await user.click(favoriteButton(codexCatalog.models[0]));
    expect(loadPinnedModels()).toEqual({ claude: [alpha.id], codex: ["gpt-5.4"] });

    rerender(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    expect(favoriteButton(alpha)).toHaveAttribute("aria-pressed", "true");
    await user.click(screen.getByRole("button", { name: "仅看收藏" }));
    expect(screen.getByText("Alpha")).toBeVisible();
    expect(screen.queryByText("Zebra")).not.toBeInTheDocument();
    await user.click(favoriteButton(alpha));
    expect(screen.getByText("没有匹配的模型")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "清除筛选" }));
    expect(favoriteButton(alpha)).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByText("Zebra")).toBeVisible();
    expect(loadPinnedModels()).toEqual({ claude: [], codex: ["gpt-5.4"] });
  });

  it("recovers from invalid JSON and discards malformed or duplicate stored IDs", async () => {
    window.localStorage.setItem(PINNED_MODELS_STORAGE_KEY, JSON.stringify({
      claude: [alpha.id, 42, " ", alpha.id, null],
      codex: "gpt-5.4",
    }));
    expect(loadPinnedModels()).toEqual({ claude: [alpha.id], codex: [] });
    window.localStorage.setItem(PINNED_MODELS_STORAGE_KEY, "{malformed json");
    const user = userEvent.setup();
    render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    expect(favoriteButton(alpha)).toHaveAttribute("aria-pressed", "false");
    await user.click(favoriteButton(alpha));
    expect(loadPinnedModels()).toEqual({ claude: [alpha.id], codex: [] });
  });

  it("allows session favorites when localStorage is disabled", async () => {
    vi.spyOn(window, "localStorage", "get").mockImplementation(() => {
      throw new DOMException("Storage disabled", "SecurityError");
    });
    const user = userEvent.setup();
    render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    await user.click(favoriteButton(bravo));
    await user.click(screen.getByRole("button", { name: "仅看收藏" }));
    expect(screen.getByText("Bravo")).toBeVisible();
    expect(screen.queryByText("Alpha")).not.toBeInTheDocument();
  });
});

describe("ModelsPage sorting", () => {
  it.each([
    ["recommended", [bravo.id, zebra.id, delta.id, alpha.id]],
    ["input-asc", [alpha.id, bravo.id, zebra.id, delta.id]],
    ["output-asc", [alpha.id, delta.id, zebra.id, bravo.id]],
    ["context-desc", [delta.id, zebra.id, bravo.id, alpha.id]],
    ["name-asc", [alpha.id, bravo.id, delta.id, zebra.id]],
  ])("renders models in %s order", async (sort, expected) => {
    const user = userEvent.setup();
    render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    await user.selectOptions(screen.getByRole("combobox", { name: "模型排序" }), sort);
    expect(screen.getAllByRole("button", { name: /^收藏 / }).map((button) => button.getAttribute("aria-label")))
      .toEqual(expected.map((id) => `收藏 ${id}`));
    expect(catalog.models.map((model) => model.id)).toEqual([zebra.id, bravo.id, alpha.id, delta.id]);
  });
});

describe("ModelsPage comparison", () => {
  it("compares up to three models, preserves the selection across filters, and supports remove and clear", async () => {
    const user = userEvent.setup();
    render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    for (const model of [bravo, alpha, delta]) await user.click(compareButton(model));
    expect(compareButton(zebra)).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "查看对比 · 3/3" }));
    expect(screen.getByRole("region", { name: "模型对比与费用估算" })).toHaveFocus();
    expect(comparison().getAllByRole("columnheader")).toHaveLength(4);
    expect(comparison().getByText("日常主力")).toBeVisible();
    expect(comparison().getByText("推荐")).toBeVisible();
    expect(comparison().getByText("国产平替")).toBeVisible();
    expect(comparisonValues("上下文窗口")).toEqual(["128K 上下文", "32K 上下文", "1M 上下文"]);
    expect(comparisonValues("输入单价 / 百万 token")).toEqual(["¥6", "免费", "未提供"]);
    expect(comparisonValues("输出单价 / 百万 token")).toEqual(["¥24", "免费", "¥1"]);

    const search = screen.getByRole("searchbox", { name: "搜索可用模型" });
    await user.type(search, "Zebra");
    expect(compareButton(zebra)).toBeDisabled();
    expect(comparison().getAllByRole("columnheader")).toHaveLength(4);
    await user.click(comparison().getByRole("button", { name: `从对比移除 ${alpha.id}` }));
    expect(compareButton(zebra)).toBeEnabled();
    await user.click(compareButton(zebra));
    expect(comparison().getByText("最新")).toBeVisible();
    await user.click(comparison().getByRole("button", { name: "清空对比" }));
    expect(screen.queryByRole("region", { name: "模型对比与费用估算" })).not.toBeInTheDocument();
    expect(compareButton(zebra)).toHaveAttribute("aria-pressed", "false");
  });

  it("updates CNY estimates for each preset and custom volumes", async () => {
    const user = userEvent.setup();
    render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    for (const model of [bravo, alpha, delta]) await user.click(compareButton(model));
    const estimates = () => comparisonValues("预计费用（CNY）");
    expect(estimates()).toEqual(["¥0.048", "¥0.00", "无法估算"]);
    await user.click(comparison().getByRole("button", { name: "长文档 · 50K/4K" }));
    expect(estimates()).toEqual(["¥0.396", "¥0.00", "无法估算"]);
    await user.click(comparison().getByRole("button", { name: "深度编码 · 128K/16K" }));
    expect(estimates()).toEqual(["¥1.152", "¥0.00", "无法估算"]);

    const input = comparison().getByRole("spinbutton", { name: "输入（K token）" });
    const output = comparison().getByRole("spinbutton", { name: "输出（K token）" });
    await user.clear(input);
    await user.type(input, "0");
    await user.clear(output);
    await user.type(output, "2.5");
    expect(estimates()).toEqual(["¥0.06", "¥0.00", "¥0.0025"]);
    expect(comparison().getByRole("button", { name: "深度编码 · 128K/16K" })).toHaveAttribute("aria-pressed", "false");
  });

  it("handles explicit zero rates, missing rates and invalid quantities in the estimator", () => {
    expect(estimateModelCost(bravo, 50_000, 4000)).toBeCloseTo(0.396);
    expect(estimateModelCost({ id: "zero", input_cny: 0, output_cny: 0 }, 50_000, 4000)).toBe(0);
    expect(estimateModelCost(alpha, 50_000, 4000)).toBe(0);
    expect(estimateModelCost({ id: "unknown" }, 0, 0)).toBe(0);
    expect(estimateModelCost({ id: "unknown" }, 0, 1)).toBeNull();
    expect(estimateModelCost(delta, 1, 0)).toBeNull();
    expect(estimateModelCost(delta, 0, 1000)).toBeCloseTo(0.001);
    expect(estimateModelCost(bravo, -1, 0)).toBeNull();
    expect(estimateModelCost(bravo, 0, Infinity)).toBeNull();
  });

  it("shows an em dash for blank or invalid token fields and estimates explicit zeros", async () => {
    const user = userEvent.setup();
    render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    await user.click(compareButton(bravo));
    const estimate = () => comparisonValues("预计费用（CNY）");
    const input = comparison().getByRole("spinbutton", { name: "输入（K token）" });
    const output = comparison().getByRole("spinbutton", { name: "输出（K token）" });
    await user.clear(input);
    expect(estimate()).toEqual(["—"]);
    await user.type(input, "-1");
    expect(estimate()).toEqual(["—"]);
    await user.clear(input);
    await user.type(input, "0");
    await user.clear(output);
    expect(estimate()).toEqual(["—"]);
    await user.type(output, "0");
    expect(estimate()).toEqual(["¥0.00"]);
  });
});

describe("ModelsPage clipboard actions", () => {
  it("copies Claude and Codex CLI commands alongside the original model ID action", async () => {
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, "writeText");
    const { rerender } = render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
    await user.click(screen.getByRole("button", { name: `复制模型 ID ${alpha.id}` }));
    expect(writeText).toHaveBeenLastCalledWith("deepseek/alpha");
    await user.click(screen.getByRole("button", { name: `复制 CLI 命令 ${alpha.id}` }));
    expect(writeText).toHaveBeenLastCalledWith("claude --model deepseek/alpha");
    expect(screen.getByText("已复制 CLI 命令")).toBeVisible();
    rerender(<ModelsPage {...baseProps} agent="codex" catalog={codexCatalog} />);
    expect(screen.queryByText("已复制 CLI 命令")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "复制 CLI 命令 gpt-5.4" }));
    expect(writeText).toHaveBeenLastCalledWith("codex -m gpt-5.4");
    expect(screen.getByText("已复制 CLI 命令")).toBeVisible();
  });

  it("quotes uncommon model IDs for POSIX and PowerShell", () => {
    expect(buildModelCliCommand("claude", "provider/O'Reilly")).toBe("claude --model 'provider/O'\\''Reilly'");
    expect(buildModelCliCommand("codex", "provider/O'Reilly", "powershell")).toBe("codex -m 'provider/O''Reilly'");
    expect(buildModelCliCommand("claude", "-custom")).toBe("claude --model='-custom'");
  });
});

it("resets filters, sort and comparisons for a different assistant or catalog while keeping favorites", async () => {
  const user = userEvent.setup();
  const { rerender } = render(<ModelsPage {...baseProps} agent="claude" catalog={catalog} />);
  await user.click(favoriteButton(alpha));
  await user.click(compareButton(alpha));
  await user.click(screen.getByRole("button", { name: "国产省钱平替" }));
  await user.click(screen.getByRole("button", { name: "仅看收藏" }));
  await user.selectOptions(screen.getByRole("combobox", { name: "模型排序" }), "input-asc");
  await user.type(screen.getByRole("searchbox"), "Alpha");

  rerender(<ModelsPage {...baseProps} agent="claude" catalog={{ ...catalog, models: [...catalog.models] }} />);
  expect(screen.getByRole("searchbox")).toHaveValue("Alpha");
  expect(compareButton(alpha)).toHaveAttribute("aria-pressed", "true");

  rerender(<ModelsPage {...baseProps} agent="claude" catalog={{ ...catalog, version: 2, tier: "stable" }} />);
  expect(screen.getByRole("searchbox")).toHaveValue("");
  expect(screen.getByRole("button", { name: "全部模型" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByRole("button", { name: "仅看收藏" })).toHaveAttribute("aria-pressed", "false");
  expect(screen.getByRole("combobox", { name: "模型排序" })).toHaveValue("recommended");
  expect(screen.getByText("Zebra")).toBeVisible();
  expect(favoriteButton(alpha)).toHaveAttribute("aria-pressed", "true");
  expect(screen.queryByRole("region", { name: "模型对比与费用估算" })).not.toBeInTheDocument();

  await user.click(screen.getByRole("button", { name: "仅看收藏" }));
  await user.type(screen.getByRole("searchbox"), "Alpha");
  rerender(<ModelsPage {...baseProps} agent="codex" catalog={codexCatalog} />);
  expect(screen.getByRole("searchbox")).toHaveValue("");
  expect(screen.getByRole("button", { name: "仅看收藏" })).toHaveAttribute("aria-pressed", "false");
  expect(favoriteButton(alpha)).toHaveAttribute("aria-pressed", "false");
  expect(screen.getByRole("button", { name: "复制模型 ID gpt-5.4" })).toBeVisible();
});
