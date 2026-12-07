import type { Agent, CatalogModel } from "@/lib/desktop";
import { getModelTokenRates } from "@/lib/model-catalog";

export const PINNED_MODELS_STORAGE_KEY = "jieshangai:pinned-models:v1";

export type PinnedModels = Record<Agent, string[]>;
export type ModelSort = "recommended" | "input-asc" | "output-asc" | "context-desc" | "name-asc";

function readModelIds(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return [...new Set(value.filter((id): id is string => typeof id === "string" && !!id.trim()))];
}

export function loadPinnedModels(): PinnedModels {
  try {
    const stored = window.localStorage.getItem(PINNED_MODELS_STORAGE_KEY);
    const parsed: unknown = stored ? JSON.parse(stored) : null;
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      const pins = parsed as Partial<Record<Agent, unknown>>;
      return { claude: readModelIds(pins.claude), codex: readModelIds(pins.codex) };
    }
  } catch {
    // The webview may have storage disabled or contain invalid JSON.
  }
  return { claude: [], codex: [] };
}

export function savePinnedModels(agent: Agent, modelIds: string[]): void {
  try {
    const pins = { ...loadPinnedModels(), [agent]: modelIds };
    window.localStorage.setItem(PINNED_MODELS_STORAGE_KEY, JSON.stringify(pins));
  } catch {
    // The current view can still manage its in-memory favorites.
  }
}

export function togglePinnedModel(ids: readonly string[], modelId: string): string[] {
  return ids.includes(modelId) ? ids.filter((id) => id !== modelId) : [...ids, modelId];
}

const modelNameOrder = new Intl.Collator("zh-CN", { numeric: true, sensitivity: "base" });

function compareRates(a: number | null, b: number | null): number {
  if (a == null) return b == null ? 0 : 1;
  if (b == null) return -1;
  return a - b;
}

export function sortModels(models: readonly CatalogModel[], sort: ModelSort): CatalogModel[] {
  return [...models].sort((a, b) => {
    switch (sort) {
      case "recommended":
        return Number(!!b.is_recommended) - Number(!!a.is_recommended)
          || Number(!!b.is_latest) - Number(!!a.is_latest);
      case "input-asc":
        return compareRates(getModelTokenRates(a).input, getModelTokenRates(b).input);
      case "output-asc":
        return compareRates(getModelTokenRates(a).output, getModelTokenRates(b).output);
      case "context-desc":
        return (b.context_window ?? 0) - (a.context_window ?? 0);
      case "name-asc":
        return modelNameOrder.compare(a.display_name || a.id, b.display_name || b.id);
    }
  });
}

export function estimateModelCost(model: CatalogModel, inputTokens: number, outputTokens: number): number | null {
  if (!Number.isFinite(inputTokens) || inputTokens < 0 || !Number.isFinite(outputTokens) || outputTokens < 0) {
    return null;
  }
  const { input, output } = getModelTokenRates(model);
  if ((inputTokens > 0 && input == null) || (outputTokens > 0 && output == null)) return null;
  const cost = (inputTokens / 1_000_000) * (input ?? 0) + (outputTokens / 1_000_000) * (output ?? 0);
  return Number.isFinite(cost) ? cost : null;
}

export function buildModelCliCommand(agent: Agent, id: string, shell: "posix" | "powershell" = "posix"): string {
  const command = agent === "claude" ? "claude --model" : "codex -m";
  const safeId = /^[A-Za-z0-9_][A-Za-z0-9_.:/+@-]*$/;
  if (safeId.test(id)) return `${command} ${id}`;
  const escaped = shell === "powershell" ? id.replace(/['‘’]/g, "$&$&") : id.replaceAll("'", "'\\''");
  if (id.startsWith("-")) return `${command}='${escaped}'`;
  return `${command} '${escaped}'`;
}
