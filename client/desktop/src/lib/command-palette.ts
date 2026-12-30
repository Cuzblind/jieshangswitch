import { hasLocalConnection, type Action, type Agent, type Assistant, type DesktopState } from "@/lib/desktop";
import { workDirKind } from "@/lib/diagnostics";
import type { ThemeMode } from "@/lib/theme";

export type Page = "home" | "usage" | "models" | "skills" | "mcp" | "prompts" | "settings";
export type CommandIntent =
  | { kind: "page"; page: Page }
  | { kind: "action"; action: Action; agent?: Agent }
  | { kind: "tier"; agent: Agent; tier: string }
  | { kind: "directory"; path: string }
  | { kind: "theme"; mode: ThemeMode }
  | { kind: "balance" }
  | { kind: "update" }
  | { kind: "copy-report" };

type CommandGroup = "页面跳转" | "助手操作" | "工作目录" | "外观与系统";

export interface Command {
  id: string;
  group: CommandGroup;
  label: string;
  keywords: string;
  detail?: string;
  intent: CommandIntent;
}

const pages: ReadonlyArray<{ page: Page; label: string; keywords: string }> = [
  { page: "home", label: "首页", keywords: "home dashboard overview" },
  { page: "usage", label: "用量与花费", keywords: "usage logs activity billing 消费 用量与日志 明细" },
  { page: "models", label: "模型与价格", keywords: "models catalog 模型目录 可用模型 助手详情 price" },
  { page: "skills", label: "扩展 · Skills", keywords: "skills 技能 扩展 extensions" },
  { page: "mcp", label: "扩展 · MCP 服务", keywords: "mcp servers tools 工具 扩展 extensions" },
  { page: "prompts", label: "扩展 · 提示词", keywords: "prompts instructions 指令 扩展 extensions" },
  { page: "settings", label: "设置", keywords: "settings preferences diagnostics 偏好 诊断" },
];

function isConnected(status: Assistant) {
  return status.state === "ok" && status.configured !== false && status.installed !== false;
}

export function buildCommands({
  state,
  busy,
  switching,
  unavailable,
  installing,
  balanceLoading,
  clientChecking,
}: {
  state?: DesktopState;
  busy: boolean;
  switching: boolean;
  unavailable: boolean;
  installing: boolean;
  balanceLoading: boolean;
  clientChecking: boolean;
}): Command[] {
  const commands: Command[] = pages.map(({ page, label, keywords }) => ({
    id: page, group: "页面跳转", label, keywords, intent: { kind: "page", page },
  }));
  function add(group: CommandGroup, id: string, label: string, keywords: string, intent: CommandIntent, detail?: string) {
    commands.push({ group, id, label, keywords, intent, detail });
  }

  const engineIdle = state && !busy && !switching && !unavailable && !installing;
  if (state && !busy && !switching && !unavailable) {
    for (const status of state.statuses) {
      const { agent } = status;
      const name = agent === "claude" ? "Claude Code" : "Codex";
      const tool = state.tools?.find((item) => item.agent === agent);
      const catalog = state.catalogs?.[agent];
      const connected = isConnected(status);
      const configured = status.configured ?? connected;
      const canLaunch = !catalog?.needs_replacement && (connected || hasLocalConnection(status));
      const cliInstalled = tool?.inspected !== false && status.installed !== false && (tool?.cliInstalled ?? status.installed ?? connected);
      const guiInstalled = tool?.guiInspected !== false && tool?.guiInstalled;
      function assistantAction(action: Action, label: string, keywords: string, detail?: string) {
        add("助手操作", `${agent}-${action}`, `${label} · ${name}`, keywords, { kind: "action", action, agent }, detail);
      }

      const needsDesktopModel = agent === "claude" && catalog && !catalog.desktop_model;
      if (canLaunch && guiInstalled && !needsDesktopModel && tool?.guiInstall?.status !== "running") assistantAction("launch-gui", "打开桌面版", "open launch desktop gui 打开");
      if (canLaunch && cliInstalled && tool?.cliInstall?.status !== "running") assistantAction("launch", "在命令行中打开", "open launch terminal command line cli 打开命令行 终端");
      if (installing) continue;
      if (hasLocalConnection(status)) {
        add("助手操作", `${agent}-check`, `重新检查连接 · ${name}`, "check connection verify", { kind: "action", action: "refresh" });
      } else if (configured && cliInstalled) assistantAction("check", "检查连接", "check connection verify");
      if (connected && !catalog?.needs_replacement) assistantAction("test-chat", "测试模型回复", "test chat message 测试对话 发一句话", "确认后发送一条真实测试消息，会产生少量费用");
      const currentTier = status.tier || catalog?.tier;
      if (connected && currentTier && !status.tierLocked) {
        for (const tier of status.tiers ?? []) {
          if (!tier.name || tier.name === currentTier) continue;
          add("助手操作", `${agent}-tier-${tier.name}`, `切换档位 · ${name} · ${tier.label}`,
            `switch tier route ${tier.name}`, { kind: "tier", agent, tier: tier.name });
        }
      }
    }
  }
  if (engineIdle) {
    add("助手操作", "refresh", "刷新状态", "refresh status reload", { kind: "action", action: "refresh" });
    if (state.authorized && !balanceLoading) {
      add("助手操作", "balance", "刷新余额", "refresh balance wallet", { kind: "balance" });
    }
    if (state.statuses.some(s => isConnected(s) || hasLocalConnection(s))) {
      add("工作目录", "pick-dir", "选择工作目录", "pick choose folder directory workspace 选择文件夹", { kind: "action", action: "pick-work-dir" });
      const recents = [...new Set(state.recentDirs)].filter((path) => path && path !== state.workDir);
      for (const path of recents) {
        const name = path.split(/[\\/]/).filter(Boolean).at(-1) || path;
        add("工作目录", `recent-dir-${encodeURIComponent(path)}`, `切换到最近目录 · ${name}`, "recent switch folder directory workspace",
          { kind: "directory", path }, path);
      }
      if (workDirKind(state.workDir) === "custom") {
        add("工作目录", "reset-dir", "恢复默认目录", "reset default folder directory workspace",
          { kind: "directory", path: "" });
      }
    }
  }

  add("外观与系统", "theme-system", "跟随系统主题", "theme appearance system auto", { kind: "theme", mode: "system" });
  add("外观与系统", "theme-light", "浅色主题", "theme appearance light", { kind: "theme", mode: "light" });
  add("外观与系统", "theme-dark", "深色主题", "theme appearance dark", { kind: "theme", mode: "dark" });
  if (!busy && !clientChecking && !installing) {
    add("外观与系统", "update", "检查客户端更新", "check client app update upgrade", { kind: "update" });
  }
  if (engineIdle) {
    add("外观与系统", "copy-report", "复制诊断信息", "copy diagnostic report diagnostics support", { kind: "copy-report" });
    if (state.workspace) add("外观与系统", "recharge", "打开充值网页", "open recharge top up balance", { kind: "action", action: "recharge" });
    add("外观与系统", "pricing", "打开定价网页", "open pricing price compare 线路价格 档位价格", { kind: "action", action: "open-pricing" });
    add("外观与系统", "web", "打开接上AI网页", "open website web 官网", { kind: "action", action: "open-web" });
  }
  return commands;
}

function normalize(value: string) {
  return value.normalize("NFKC").toLowerCase();
}

export function searchCommands(commands: Command[], query: string): Command[] {
  const terms = normalize(query).trim().split(/\s+/).filter(Boolean);
  if (!terms.length) return commands;
  return commands.filter(({ group, label, keywords, detail }) => {
    const words = normalize(`${label} ${keywords} ${group} ${detail ?? ""}`);
    return terms.every((term) => words.includes(term));
  });
}
