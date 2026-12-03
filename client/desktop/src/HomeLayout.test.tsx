import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import type { DesktopState } from "./lib/desktop";

const api = vi.hoisted(() => ({
  state: vi.fn(),
  action: vi.fn(),
  subscribe: vi.fn(),
  appCheck: vi.fn(),
  appProgress: vi.fn(),
}));
vi.mock("./lib/desktop", async (original) => ({
  ...(await original<typeof import("./lib/desktop")>()),
  desktopState: api.state,
  desktopAction: api.action,
  onDesktopState: api.subscribe,
  checkAppUpdate: api.appCheck,
  onAppUpdateProgress: api.appProgress,
}));

type Tool = NonNullable<DesktopState["tools"]>[number];
const tool = (over: Partial<Tool>): Tool => ({
  agent: "claude",
  cliInstalled: true,
  guiInstalled: true,
  guiAvailable: true,
  inspected: true,
  guiInspected: true,
  cliVersion: "2.1.0",
  guiVersion: "4.29.0.0",
  ...over,
});
const fixture = (over: Partial<DesktopState> = {}): DesktopState => ({
  view: { screen: "home" },
  statuses: [
    { agent: "claude", name: "Claude Code", state: "ok", badge: "能用了" },
    { agent: "codex", name: "Codex", state: "expired", badge: "需要重新接上" },
  ],
  version: "0.2.0-beta.11",
  os: "Windows",
  authorized: true,
  support: true,
  engineReady: true,
  tools: [tool({}), tool({ agent: "codex" })],
  ...over,
});
const names = (card: HTMLElement) => within(card).getAllByRole("button").map((b) => b.textContent ?? "");

beforeEach(() => {
  vi.clearAllMocks();
  api.subscribe.mockResolvedValue(() => {});
  api.appCheck.mockResolvedValue({ available: false });
  api.appProgress.mockResolvedValue(() => {});
  api.action.mockResolvedValue(fixture());
  localStorage.setItem("jieshangai:tool-update-check", String(Date.now()));
  localStorage.setItem("jieshangai:client-update-check", String(Date.now()));
});

describe("home layout", () => {
  it("shows the whole compatible tier menu and distinguishes available from synced", async () => {
    const state = fixture({ catalogs: { claude: {
      enabled: true, agent: "claude", version: 1, tier: "vip", tier_label: "省钱",
      default_model: "claude-haiku", desktop_model: "claude-haiku",
      models: [
        { id: "claude-haiku", display_name: "Claude Haiku" },
        { id: "deepseek-v3.2", display_name: "DeepSeek V3.2", desktop_id: "claude-jieshang-test", visibility: "hide" },
        { id: "cli-only", desktop_id: "" },
      ],
    } } });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const panel = within(await screen.findByRole("region", { name: "桌面默认模型" }));
    expect(panel.getByText("本档可用 2 款 · 待同步")).toBeVisible();
    await userEvent.click(panel.getByRole("button", { name: "查看清单" }));
    const dialog = within(await screen.findByRole("dialog", { name: "省钱线路 · 桌面模型" }));
    expect(dialog.getAllByRole("listitem")).toHaveLength(2);
    expect(dialog.getByText("当前默认")).toBeVisible();
    await userEvent.type(dialog.getByRole("textbox"), "DEEP");
    expect(dialog.getAllByRole("listitem")).toHaveLength(1);
    expect(dialog.getByRole("button", { name: "将 DeepSeek V3.2 设为默认" })).toBeEnabled();
  });

  it("offers workspace repair on installed Windows Claude and keeps the CLI available", async () => {
    const state = fixture({ os: "Windows 11", tools: [tool({ workspace: { state: "disabled", detail: "需要启用虚拟机平台" } }), tool({ agent: "codex" })] });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    await userEvent.click(await card.findByRole("button", { name: "启用工作区组件" }));
    expect(api.action).toHaveBeenLastCalledWith("enable-workspace", "claude", false);
    await userEvent.click(card.getByRole("button", { name: "检查工作区" }));
    expect(api.action).toHaveBeenLastCalledWith("check-workspace", "claude", false);
    expect(card.getByRole("button", { name: "打开命令行 · Claude Code" })).toBeEnabled();
    expect(within(screen.getByRole("article", { name: "Codex" })).queryByText("检查工作区")).toBeNull();
  });

  it("promotes desktop install as the primary action while keeping CLI usable", async () => {
    const missingGUI = fixture({ tools: [tool({ guiInstalled: false, guiVersion: undefined })] });
    api.state.mockResolvedValue(missingGUI);
    api.action.mockResolvedValue(missingGUI);
    render(<App />);
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const installBtn = await within(claude).findByRole("button", { name: "安装桌面版 · Claude Code" });
    expect(installBtn).toHaveClass("primary");
    await userEvent.click(within(claude).getByRole("button", { name: "打开命令行 · Claude Code" }));
    expect(api.action).toHaveBeenCalledWith("launch", "claude", false);
    await userEvent.click(installBtn);
    expect(api.action).toHaveBeenCalledWith("install-suite", "claude", false);
    expect(within(claude).getByRole("button", { name: "打开命令行 · Claude Code" })).toBeEnabled();
    expect(screen.queryByText(/补装桌面版/)).not.toBeInTheDocument();
  });

  it("shows repair only for an assistant with a problem, once", async () => {
    api.state.mockResolvedValue(fixture());
    render(<App />);
    await screen.findByRole("button", { name: "一键修复 · Codex" });
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    expect(names(claude).some((n) => n.includes("一键修复"))).toBe(false);
    const codex = screen.getByRole("article", { name: "Codex" });
    expect(names(codex).filter((n) => n.includes("一键修复"))).toHaveLength(1);
  });

  it("opens the desktop app as the primary left action and keeps CLI on the right", async () => {
    api.state.mockResolvedValue(fixture());
    render(<App />);
    await screen.findByRole("button", { name: "打开桌面版 · Claude Code" });
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const list = names(claude);
    expect(list.indexOf("打开桌面版 · Claude Code")).toBeGreaterThanOrEqual(0);
    expect(list.indexOf("打开桌面版 · Claude Code")).toBeLessThan(list.indexOf("打开命令行 · Claude Code"));
    expect(within(claude).getByRole("button", { name: "打开桌面版 · Claude Code" })).toHaveClass("primary");
    expect(within(claude).getByRole("button", { name: "打开命令行 · Claude Code" })).not.toHaveClass("primary");
    expect(list.some((n) => n.includes("打开终端") || n.includes("检查更新"))).toBe(false);
    await userEvent.click(within(claude).getByRole("button", { name: "打开桌面版 · Claude Code" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "claude", false);
    await userEvent.click(within(claude).getByRole("button", { name: "打开命令行 · Claude Code" }));
    expect(api.action).toHaveBeenLastCalledWith("launch", "claude", false);
  });

  it("checks every assistant and the client from one button at the top", async () => {
    api.state.mockResolvedValue(fixture());
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "检查更新" }));
    expect(api.action).toHaveBeenCalledWith("check-updates", undefined, false);
    await waitFor(() => expect(api.appCheck).toHaveBeenCalled());
  });

  it("updates every assistant that has a new version from the same button", async () => {
    api.state.mockResolvedValue(
      fixture({
        toolUpdates: { checking: false, checkedAt: "2026-11-03T10:00:00Z" },
        tools: [tool({}), tool({ agent: "codex", latestCli: "0.9.0", cliVersion: "0.8.0", updateAvailable: true })],
      }),
    );
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "全部更新" }));
    await waitFor(() => expect(api.action).toHaveBeenCalledWith("update-tool", "codex", false));
    expect(api.action).not.toHaveBeenCalledWith("update-tool", "claude", false);
  });

  it("shows the desktop app version when only the desktop GUI has an update", async () => {
    api.state.mockResolvedValue(
      fixture({
        toolUpdates: { checking: false, checkedAt: "2026-11-03T10:00:00Z" },
        tools: [
          tool({
            agent: "claude",
            cliVersion: "1.0.0",
            latestCli: "1.0.0",
            guiVersion: "2.0.0",
            latestGui: "2.1.0",
            updateAvailable: true,
          }),
          tool({
            agent: "codex",
            cliVersion: "0.8.0",
            latestCli: "0.9.0",
            guiVersion: "2.0.0",
            latestGui: "2.2.0",
            updateAvailable: true,
          }),
        ],
      }),
    );
    render(<App />);
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const codex = screen.getByRole("article", { name: "Codex" });
    expect(within(claude).getByText("可升级 桌面 2.1.0")).toBeInTheDocument();
    expect(within(claude).queryByText("可升级 1.0.0")).not.toBeInTheDocument();
    expect(within(codex).getByText("可升级 CLI 0.9.0 · 桌面 2.2.0")).toBeInTheDocument();
  });

  it("recommends Claude Code and hides disabled launch/check buttons before installation", async () => {
    api.state.mockResolvedValue(
      fixture({
        authorized: false,
        statuses: [
          { agent: "claude", name: "Claude Code", state: "nocli", badge: "未安装" },
          { agent: "codex", name: "Codex", state: "nocli", badge: "未安装" },
        ],
        tools: [
          tool({ agent: "claude", cliInstalled: false, guiInstalled: false, cliVersion: undefined, guiVersion: undefined }),
          tool({ agent: "codex", cliInstalled: false, guiInstalled: false, cliVersion: undefined, guiVersion: undefined }),
        ],
      }),
    );
    render(<App />);
    await screen.findByRole("button", { name: "安装应用 · Claude Code" });
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const codex = screen.getByRole("article", { name: "Codex" });
    expect(within(claude).getByText("推荐先装")).toBeInTheDocument();
    expect(within(codex).queryByText("推荐先装")).not.toBeInTheDocument();
    expect(within(claude).queryByRole("button", { name: /打开桌面版/ })).not.toBeInTheDocument();
    expect(within(claude).queryByRole("button", { name: /检查连接/ })).not.toBeInTheDocument();
    expect(within(claude).getByRole("button", { name: "安装应用 · Claude Code" })).toHaveClass("primary");
    expect(within(codex).getByRole("button", { name: "安装应用 · Codex" })).not.toHaveClass("primary");
  });

  it("keeps downloading CTA text visible and deduplicates install failure alerts", async () => {
    api.state.mockResolvedValue(
      fixture({
        statuses: [
          { agent: "claude", name: "Claude Code", state: "nocli", badge: "未安装" },
          { agent: "codex", name: "Codex", state: "none", badge: "还没接" },
        ],
        tools: [
          tool({
            agent: "claude",
            cliInstalled: true,
            guiInstalled: false,
            guiVersion: undefined,
            guiInstall: { status: "running", source: "mirror", phase: "download", message: "正在下载…" },
          }),
          tool({
            agent: "codex",
            cliInstalled: true,
            guiInstalled: false,
            guiVersion: undefined,
            guiInstall: {
              status: "failed",
              source: "rg-adguard",
              phase: "install",
              message: "桌面版需要 Windows 管理员授权。",
              failure: {
                code: "permission",
                nativeCode: "0X80073D28",
                message: "桌面版需要 Windows 管理员授权。",
                retryable: true,
              },
            },
          }),
        ],
        installTasks: [
          { agent: "claude", busy: true, line: "桌面版 · 正在下载：120.0 / 400.0 MB（30%）· 18.0 MB/s" },
          {
            agent: "codex",
            busy: false,
            line: "部分组件未完成，已经装好的组件会保留。",
            error: "桌面版需要 Windows 管理员授权。（0X80073D28）",
          },
        ],
      }),
    );
    render(<App />);
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const busyBtn = within(claude).getByRole("button", { name: "正在安装… · Claude Code" });
    expect(busyBtn).toHaveAttribute("aria-busy", "true");
    expect(within(claude).getByText("安装中…")).toBeInTheDocument();
    expect(within(claude).getByText("来源：官方加速镜像")).toBeInTheDocument();

    const codex = screen.getByRole("article", { name: "Codex" });
    const alerts = within(codex).getAllByRole("alert");
    expect(alerts).toHaveLength(1);
    expect(alerts[0].textContent?.match(/0X80073D28/g)).toHaveLength(1);
    expect(within(codex).getByRole("button", { name: "重试安装" })).toBeEnabled();
    expect(within(codex).getByRole("button", { name: "查看诊断" })).toBeEnabled();
  });
});
