import type { CatalogModel, CatalogSnapshot } from "@/lib/desktop";

export const VENDOR_ORDER = [
  "Anthropic",
  "OpenAI",
  "Google",
  "DeepSeek",
  "Zhipu",
  "智谱 GLM",
  "Moonshot",
  "月之暗面 Kimi",
];

export const VENDOR_LABEL: Record<string, string> = {
  Anthropic: "Anthropic · Claude",
  OpenAI: "OpenAI · GPT",
  Google: "Google · Gemini",
  DeepSeek: "DeepSeek · 深度求索",
  Zhipu: "Zhipu · 智谱 GLM",
  "智谱 GLM": "Zhipu · 智谱 GLM",
  Moonshot: "Moonshot · Kimi",
  "月之暗面 Kimi": "Moonshot · Kimi",
};

export function normalizeVendor(raw?: string): string {
  const v = (raw ?? "").trim();
  if (!v) return "其他模型";
  const found = VENDOR_ORDER.find((known) => known.toLowerCase() === v.toLowerCase());
  return found ?? v;
}

export function isDesktopCompatibleModel(model: CatalogModel): boolean {
  return model.desktop_id !== undefined
    ? !!model.desktop_id
    : !model.is_cn_alternative && model.id.toLowerCase().startsWith("claude-");
}

export function getDesktopCompatibleModels(catalog?: CatalogSnapshot): CatalogModel[] {
  if (!catalog?.enabled) return [];
  return (catalog.models ?? []).filter(isDesktopCompatibleModel);
}

export function formatContextWindow(tokens?: number): string {
  if (!tokens || tokens <= 0) return "";
  if (tokens >= 1_000_000) return `${(tokens / 1_000_000).toFixed(tokens % 1_000_000 === 0 ? 0 : 1)}M 上下文`;
  return `${Math.round(tokens / 1_000)}K 上下文`;
}

export function formatModelPrice(model: CatalogModel): string | undefined {
  if (model.price_label === "免费") return "免费";
  const rates: string[] = [];
  if (model.input_cny != null) rates.push(`输入 ¥${model.input_cny}`);
  if (model.output_cny != null) rates.push(`输出 ¥${model.output_cny}`);
  return rates.length ? `${rates.join(" · ")} / 百万 token` : model.price_label;
}

export function getModelTokenRates(model: CatalogModel): {
  input: number | null;
  output: number | null;
} {
  if (model.price_label?.trim() === "免费") return { input: 0, output: 0 };
  const validRate = (rate?: number) =>
    typeof rate === "number" && Number.isFinite(rate) && rate >= 0 ? rate : null;
  return { input: validRate(model.input_cny), output: validRate(model.output_cny) };
}

export function groupModelsByVendor(models: CatalogModel[]): Array<{
  vendor: string;
  label: string;
  models: CatalogModel[];
}> {
  const byVendor = new Map<string, CatalogModel[]>();
  for (const model of models) {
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
}
