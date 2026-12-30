import { isNewerVersion, type CatalogModel, type CatalogSnapshot, type DesktopState } from "./desktop";

export type Tool = NonNullable<DesktopState["tools"]>[number];
export type ComponentKind = "cli" | "gui";
const release = /^\d{1,5}\.\d{1,5}\.\d{1,5}$/;

// Only apply a floor to the exact model and engine it describes. App package
// versions have an unrelated numbering scheme. Never infer GPT requirements.
export function versionGap(tool: Tool | undefined, model: CatalogModel | undefined, kind: ComponentKind) {
  if (!tool || !model) return;
  const desktop = kind === "gui";
  if (desktop ? tool.guiProbeFailed : tool.cliProbeFailed) return;
  const actual = desktop ? tool.runtimeVersion : tool.cliVersion;
  if (!(desktop ? tool.guiInstalled : tool.cliInstalled) || !actual || !release.test(actual)) return;
  const declared = desktop ? model.min_runtime_version : model.min_cli_version;
  const floor = declared && release.test(declared) ? declared :
    tool.agent === "claude" && model.id === "claude-opus-5-5" ? "2.1.280" : undefined;
  if (floor && isNewerVersion(floor, actual)) {
    const label = model.display_name || (model.id === "claude-opus-5-5" ? "Opus 5.5" : model.id);
    const source = desktop ? (tool.runtimeAt ? "近期桌面会话" : "桌面运行版本") : "命令行";
    return `${source} ${actual} 低于 ${label} 要求的 ${floor}`;
  }
}

export function versionWarnings(tool: Tool | undefined, catalog?: CatalogSnapshot) {
  const models = catalog?.enabled ? catalog.models ?? [] : [];
  const active = catalog?.active_model || catalog?.default_model;
  const desktop = tool?.agent === "claude" ? catalog?.desktop_model : active;
  const selected = models.find(m => m.id === desktop);
  // The default model itself is affected: the assistant needs an update to work.
  const gui = versionGap(tool, selected, "gui");
  const cli = versionGap(tool, models.find(m => m.id === active), "cli");
  // A desktop conversation can still pick another model. In particular, a
  // Sonnet default does not protect a conversation switched to Opus. That is a
  // heads-up, not a failure: the default keeps working.
  const opus = tool?.agent === "claude" && !gui
    ? models.find(m => m.id === "claude-opus-5-5" && m.id !== desktop && m.desktop_id !== "" && m.visibility !== "hide")
    : undefined;
  const guiOther = opus ? versionGap(tool, opus, "gui") : undefined;
  const otherModel = guiOther ? opus?.display_name || "Opus 5.5" : undefined;
  const historical = tool?.agent === "codex" && !!gui && !!tool.runtimeAt;
  return { gui, cli, guiOther, otherModel, historical };
}

export function versionNotice(tool: Tool, catalog?: CatalogSnapshot) {
  const { gui, cli, historical } = versionWarnings(tool, catalog);
  const desktop = gui && !historical;
  if (!desktop && !cli) return;
  const name = tool.agent === "claude" ? "Claude" : "Codex";
  const component = desktop ? (cli ? "桌面版和命令行" : "桌面版") : "命令行";
  return {
    title: `${name} ${component}版本偏低`,
    body: `当前模型需要更高版本。请在接上AI 查看${component}版本，或换用兼容的模型。`,
  };
}
