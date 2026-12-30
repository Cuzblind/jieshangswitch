import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";

export type Agent = "claude" | "codex";
export type Action =
  | "copy-qq"
  | "copy-email"
  | "copy-report"
  | "copy-first-prompt"
  | "refresh"
  | "balance-refresh"
  | "home"
  | "connect"
  | "resume-write"
  | "install"
  | "install-suite"
  | "update-tool"
  | "check-updates"
  | "check-workspace"
  | "enable-workspace"
  | "launch-gui"
  | "open-app-repair"
  | "check-registration"
  | "cancel-install"
  | "launch"
  | "check"
  | "test-chat"
  | "check-tier"
  | "sync-catalog"
  | "switch-tier"
  | "select-model"
  | "repair"
  | "restore"
  | "restore-confirm"
  | "sign-out"
  | "sign-out-confirm"
  | "logout-confirm"
  | "support"
  | "recharge"
  | "open-pricing"
  | "open-web"
  | "switch-account"
  | "pick-work-dir"
  | "set-work-dir"
  | "usage-load"
  | "catalog-load"
  | "prompts-list"
  | "prompt-save"
  | "prompt-enable"
  | "prompt-delete"
  | "mcp-list"
  | "mcp-save"
  | "mcp-enable"
  | "mcp-disable"
  | "mcp-delete"
  | "skills-list"
  | "skills-catalog-load"
  | "skill-import"
  | "skill-import-zip"
  | "skill-install-remote"
  | "skill-enable"
  | "skill-disable"
  | "skill-delete";
export interface Prompt {
  id: string;
  name: string;
  content: string;
  enabled: boolean;
  updatedAt: string;
}
export interface McpServer {
  id: string;
  name: string;
  type: "stdio" | "http" | "sse";
  command?: string;
  args?: string[];
  // Values are always blank in state; the engine keeps the stored secret.
  env?: Record<string, string>;
  cwd?: string;
  url?: string;
  // Header values are blank in state too, like env values.
  headers?: Record<string, string>;
  enabled: boolean;
  conflict?: boolean;
  external?: boolean;
  summaryOnly?: boolean;
}
export interface Skill {
  dir: string;
  name: string;
  description?: string;
  origin?: Agent;
  enabled: boolean;
  managed: boolean;
  conflict?: boolean;
  // Why an unmanaged folder cannot be taken under management.
  unsupported?: string;
}
export interface RemoteSkillCategory {
  id: string;
  label: string;
}
export interface RemoteSkillEntitlement {
  authenticated: boolean;
  paid_fen: number;
  threshold_fen: number;
  is_team_member: boolean;
  premium_unlocked: boolean;
}
export interface RemoteSkillItem {
  id: number;
  slug: string;
  title: string;
  category: string;
  tier: "free" | "premium" | string;
  summary: string;
  supported_agents: string[];
  install_command?: string;
  has_install_command?: boolean;
  has_zip: boolean;
  zip_size_bytes: number;
  zip_sha256: string;
  has_preset: boolean;
  unlocked: boolean;
  install_count?: number;
  sort_order: number;
  created_at?: number;
  updated_at: number;
}
export interface RemoteSkillsCatalog {
  agent?: Agent;
  accountAgent?: Agent;
  categories: RemoteSkillCategory[];
  items: RemoteSkillItem[];
  entitlement: RemoteSkillEntitlement;
}
export type McpInput = Pick<McpServer, "id" | "name" | "type" | "command" | "args" | "env" | "cwd" | "url" | "headers">;
export interface View {
  resumeId?: string;
  claudeLaunch?: "checking" | "loaded" | "unknown" | "failed";
  screen: string;
  agent?: Agent;
  line?: string;
  extra?: string;
  note?: string;
  button?: string;
  action?: string;
  second?: string;
  secondAction?: string;
  busy?: boolean;
  cancellable?: boolean;
  // Warnings and errors stay visible when the launched app takes focus.
  notice?: string;
  noticeTone?: "info" | "success" | "warning" | "error";
  switchStatus?: "done" | "retry" | "check-tier" | "sync-catalog";
}
export interface TierOption {
  name: string;
  label: string;
  recommended?: boolean;
  hint?: string;
  discount?: string;
}
export interface Assistant {
  testProof?: string;
  accountLabel?: string;
  workspaceLabel?: string;
  balanceText?: string;
  agent: Agent;
  name: string;
  state: string;
  badge: string;
  note?: string;
  installed?: boolean;
  configured?: boolean;
  running?: boolean;
  tier?: string;
  tiers?: TierOption[];
  tierLocked?: boolean;
  tierLockReason?: string;
}
// A local launch is still possible when the last online checks timed out.
// Keep online-only operations gated on an actual successful check.
export function hasLocalConnection(status?: Assistant) {
  return !!status?.configured && ["offline", "checking", "nocli"].includes(status.state);
}

export type UsageRange = "24h" | "7d" | "30d" | "90d";
export interface WorkspaceInfo {
  kind: "personal" | "team" | string;
  label: string;
  teamId?: number;
}
export interface TodayUsageSummary {
  costCny: string;
  requests: number;
  tokens: number;
}
export interface UsageHeatmapDay {
  date: string;
  requests: number;
  tokens: number;
  costCny: string;
}
export interface UsageLogRow {
  id: number;
  createdAt: number;
  model: string;
  billing?: {
    usage_semantic?: string;
    cache_tokens: number;
    cache_write_tokens: number;
    cache_creation_tokens_1h: number;
    cache_creation_tokens_5m: number;
    display_cny_cache_write?: number;
    display_cny_cache_read?: number;
    display_cny_input?: number;
    display_cny_output?: number;
  };
  promptTokens: number;
  completionTokens: number;
  costCny: string;
  useTimeMs: number;
}
export interface UsageSnapshot {
  range: UsageRange;
  costCny: string;
  requests: number;
  tokens: number;
  promptTokens: number;
  completionTokens: number;
  heatmap: UsageHeatmapDay[];
  logs: UsageLogRow[];
}
export interface CatalogModel {
  min_cli_version?: string;
  min_runtime_version?: string;
  desktop_id?: string;
  id: string;
  display_name?: string;
  vendor?: string;
  context_window?: number;
  visibility?: "list" | "hide" | string;
  is_latest?: boolean;
  is_recommended?: boolean;
  is_cn_alternative?: boolean;
  role_label?: string;
  input_cny?: number;
  output_cny?: number;
  price_label?: string;
}
export interface ClaudeSlots {
  primary: string;
  sonnet: string;
  opus: string;
  haiku: string;
}
export interface CatalogSnapshot {
  gui_model_pending?: boolean;
  gui_model_issue?: string;
  gui_model_synced?: boolean;
  enabled: boolean;
  source?: string;
  version: number;
  agent: string;
  tier: string;
  tier_label?: string;
  default_model: string;
  active_model?: string;
  desktop_model?: string;
  needs_replacement?: boolean;
  claude_mode?: "native" | "cn" | string;
  claude_slots?: ClaudeSlots;
  cn_alternatives?: CatalogModel[];
  models: CatalogModel[];
}
export interface ComponentStatus {
  status: string;
  operation?: "install" | "update";
  targetVersion?: string;
  updatedAt?: string;
  source?: string;
  phase?: string;
  message?: string;
  notice?: string;
  failure?: {
    code: string;
    nativeCode?: string;
    appxCodes?: string[];
    appxExtension?: string;
    appxAliasDenied?: boolean;
    appxParentAccess?: string;
    appxProfileAccess?: string;
    appxAliasAccess?: string;
    message: string;
    retryable?: boolean;
  };
}

export interface GatewayCheck {
  endpoint: string;
  at: string;
  outcome: string;
  elapsedMs: number;
  attempts: number;
}
export interface DesktopState {
  view: View;
  statuses: Assistant[];
  version: string;
  os: string;
  authorized: boolean;
  support: boolean;
  qq?: string;
  email?: string;
  report?: string;
  gatewayChecks?: GatewayCheck[];
  balance?: { text: string; low: boolean; hint?: string; red?: boolean };
  accountLabel?: string;
  workspace?: WorkspaceInfo;
  workDir?: string;
  recentDirs?: string[];
  today?: TodayUsageSummary;
  usage?: UsageSnapshot;
  walletEpoch?: number;
  connectionEpoch?: number;
  catalogs?: Partial<Record<Agent, CatalogSnapshot>>;
  engineReady?: boolean;
  engineError?: string;
  revision?: number;
  tools?: Array<{
    agent: Agent;
    cliInstalled: boolean;
    cliProbeFailed?: boolean;
    guiInstalled: boolean;
    guiRegistrationIssue?: boolean;
    guiProbeFailed?: boolean;
    cliExternal?: boolean;
    guiExternal?: boolean;
    cliVersion?: string;
    guiVersion?: string;
    runtimeVersion?: string;
    runtimeAt?: string;
    latestCli?: string;
    latestGui?: string;
    guiAvailable: boolean;
    updateAvailable?: boolean;
    // False until the engine finished its first probe; nothing is "missing" before that.
    inspected?: boolean;
    // False until the desktop-app check finished; the CLI may be known earlier.
    guiInspected?: boolean;
    workspace?: { state: string; detail: string };
    note?: string;
    cliInstall?: ComponentStatus;
    guiInstall?: ComponentStatus;
  }>;
  installTasks?: Array<{
    component?: string;
    agent: Agent;
    line: string;
    busy: boolean;
    error?: string;
    cancelled?: boolean;
  }>;
  toolUpdates?: { checking: boolean; error?: string; checkedAt?: string };
  prompts?: Partial<Record<Agent, Prompt[]>>;
  mcp?: Partial<Record<Agent, McpServer[]>>;
  mcpUnavailable?: boolean;
  skillsUnavailable?: boolean;
  skills?: Partial<Record<Agent, Skill[]>>;
  skillCatalog?: RemoteSkillsCatalog;
}

// Display labels alone are not an identity: two teams or rotated connections
// can have the same label. The engine generation contains no credential data.
export function desktopWalletIdentity(state?: DesktopState): string {
  return JSON.stringify([
    state?.walletEpoch ?? 0,
    state?.workspace?.kind ?? "",
    state?.workspace?.teamId ?? 0,
    state?.workspace?.label ?? "",
    state?.accountLabel ?? "",
  ]);
}
export const desktopState = () => invoke<DesktopState>("desktop_state");
export type UpdateMode = "cli" | "gui" | "guide-cli" | "guide-gui";
export const desktopAction = (action: Action, agent?: Agent, confirm = false, mode?: UpdateMode | "runtime", approval?: string) =>
  invoke<DesktopState>("desktop_action", { action, agent, confirm, ...(mode ? { mode } : {}), ...(approval ? { approval } : {}) });
export const onDesktopState = (callback: (state: DesktopState) => void) =>
  listen<DesktopState>("desktop_progress", ({ payload }) => callback(payload));
export interface AppUpdate {
  available: boolean;
  version?: string;
  notes?: string;
}
export const checkAppUpdate = () => invoke<AppUpdate>("check_app_update");
export const applyAppUpdate = (version: string) =>
  invoke<void>("apply_app_update", { version, confirm: true });
export const cancelAppUpdate = () => invoke<void>("cancel_app_update");
export const onAppUpdateProgress = (
  callback: (progress: { received: number; total?: number }) => void,
) =>
  listen<{ received: number; total?: number }>(
    "app-update-progress",
    ({ payload }) => callback(payload),
  );

export interface PromptArgs {
  promptId?: string;
  name?: string;
  content?: string;
}
export const desktopPromptAction = (
  action: Extract<Action, `prompt${string}`>,
  agent: Agent,
  args: PromptArgs = {},
) => invoke<DesktopState>("desktop_action", { action, agent, confirm: false, ...args });

export const desktopMcpAction = (
  action: Extract<Action, `mcp-${string}`>,
  agent: Agent,
  args: { promptId?: string; mcp?: McpInput } = {},
) => invoke<DesktopState>("desktop_action", { action, agent, confirm: false, ...args });

export const desktopMcpDetail = (agent: Agent, promptId: string) =>
  invoke<McpServer>("desktop_action", { action: "mcp-list", agent, confirm: false, promptId });

export const desktopSkillAction = (
  action: Extract<Action, `skill${string}`>,
  agent: Agent,
  dir = "",
) => invoke<DesktopState>("desktop_action", { action, agent, confirm: false, skillDir: dir });

export const desktopSkillsCatalog = (agent?: Agent) =>
  invoke<DesktopState>("desktop_action", { action: "skills-catalog-load", agent, confirm: false });

export const desktopSwitchTier = (agent: Agent, tier: string) =>
  invoke<DesktopState>("desktop_action", { action: "switch-tier", agent, confirm: false, tier });

export const desktopSelectModel = (
  agent: Agent,
  opts: { model?: string; mode?: "native" | "cn" | "desktop"; tier?: string },
) => invoke<DesktopState>("desktop_action", { action: "select-model", agent, confirm: false, ...opts });

export const desktopUsage = (range: UsageRange) =>
  invoke<DesktopState>("desktop_action", { action: "usage-load", confirm: false, range });

export const desktopCatalog = (agent: Agent) =>
  invoke<DesktopState>("desktop_action", { action: "catalog-load", agent, confirm: false });

export const desktopSetWorkDir = (workDir: string) =>
  invoke<DesktopState>("desktop_action", { action: "set-work-dir", confirm: false, workDir });

function parseVersionParts(raw?: string): number[] {
  const cleaned = (raw ?? "").trim().replace(/^v/i, "").split(/\s+/)[0] ?? "";
  const parts = cleaned.split(".");
  return [0, 1, 2, 3].map((i) => {
    const n = Number.parseInt(parts[i] ?? "", 10);
    return Number.isFinite(n) ? n : 0;
  });
}

export function isNewerVersion(latest?: string, current?: string): boolean {
  const a = (latest ?? "").trim();
  const b = (current ?? "").trim();
  if (!a) return false;
  if (!b) return true;
  const x = parseVersionParts(a);
  const y = parseVersionParts(b);
  for (let i = 0; i < 4; i++) {
    if (x[i] !== y[i]) return x[i] > y[i];
  }
  return false;
}

export function formatToolUpdateTarget(tool: {
  cliVersion?: string;
  cliProbeFailed?: boolean;
  guiVersion?: string;
  guiProbeFailed?: boolean;
  guiRegistrationIssue?: boolean;
  cliExternal?: boolean;
  guiExternal?: boolean;
  latestCli?: string;
  latestGui?: string;
}): string {
  const cliUpdatable = Boolean(tool.cliVersion && !tool.cliExternal && !tool.cliProbeFailed && isNewerVersion(tool.latestCli, tool.cliVersion));
  const guiUpdatable = Boolean(tool.guiVersion && !tool.guiExternal && !tool.guiProbeFailed && !tool.guiRegistrationIssue &&
    isNewerVersion(tool.latestGui, tool.guiVersion));
  if (cliUpdatable && guiUpdatable) {
    if (tool.latestCli === tool.latestGui) return tool.latestCli ?? "";
    return `CLI ${tool.latestCli} · 桌面 ${tool.latestGui}`;
  }
  if (cliUpdatable) return tool.latestCli ?? "";
  if (guiUpdatable) return `桌面 ${tool.latestGui}`;
  return tool.latestCli || tool.latestGui || "";
}

// The native action enum is the boundary; legacy screen names are mapped here.
export function viewAction(action?: string): Action {
  switch (action) {
    case "connect":
    case "resume-write":
    case "switch-account":
    case "home":
    case "open-web":
    case "restore-confirm":
    case "sign-out-confirm":
    case "logout-confirm":
    case "launch":
    case "open-app-repair":
    case "check-registration":
    case "launch-gui":
    case "install-suite":
      return action;
    case "launch-try":
      return "launch";
    case "retry":
      return "refresh";
    case "fix-login":
    case "fix":
    case "fix-stale":
      return "repair";
    case "install-cli":
    case "install-cli-run":
      return "install-suite";
    default:
      return "home";
  }
}
