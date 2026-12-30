import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { goTo, openDetail, openMenu, pickMenu } from "./test-ui";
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
  it("offers a new check instead of installing when the first CLI check failed", async () => {
    const state = fixture({ tools: [tool({ cliInstalled: false, cliVersion: undefined, inspected: false,
      cliProbeFailed: true, guiInstalled: false, guiVersion: undefined })] });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    expect(card.getByText(/暂时查不到命令行版本/)).toBeVisible();
    expect(card.queryByRole("button", { name: /安装|一键修复/ })).toBeNull();
    await userEvent.click(card.getByRole("button", { name: "重新检查 · Claude Code" }));
    expect(api.action).toHaveBeenCalledWith("check-updates", "claude", false);
  });

  it("keeps the verified desktop usable when the CLI has not answered", async () => {
    const state = fixture({ tools: [tool({ cliInstalled: false, cliVersion: undefined, inspected: false, cliProbeFailed: true })] });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    expect(card.getByText(/可以先打开桌面版/)).toBeVisible();
    await userEvent.click(card.getByRole("button", { name: "打开 Claude · Claude Code" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "claude", false);
    const menu = await openMenu("Claude Code");
    expect(within(menu).queryByRole("menuitem", { name: "安装命令行" })).toBeNull();
    const retry = within(menu).getByRole("menuitem", { name: "重新检查版本" });
    // The portal is mounted before Radix finishes positioning the menu.
    await waitFor(() => expect(retry).toBeVisible());
    api.action.mockClear();
    await userEvent.click(retry);
    await waitFor(() => expect(api.action).toHaveBeenCalledWith("check-updates", undefined, false));
    expect(api.action).toHaveBeenCalledTimes(1);
  });

  it("lets a user connect a second installed desktop even when CLI detection failed", async () => {
    const state = fixture({
      statuses: [{ agent: "claude", name: "Claude Code", state: "none", badge: "还没接上", configured: false },
        { agent: "codex", name: "Codex", state: "ok", badge: "能用了", configured: true }],
      tools: [tool({ cliInstalled: false, cliVersion: undefined, inspected: false, cliProbeFailed: true }), tool({ agent: "codex" })],
    });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    expect(card.queryByRole("button", { name: /安装|一键修复/ })).toBeNull();
    await userEvent.click(await card.findByRole("button", { name: "接上 Claude · Claude Code" }));
    expect(api.action).toHaveBeenLastCalledWith("connect", "claude", false);
  });

  it("uses a verified desktop on first run without offering another install", async () => {
    const state = fixture({
      statuses: [{ agent: "claude", name: "Claude Code", state: "none", badge: "还没接上" }],
      tools: [tool({ cliInstalled: false, cliVersion: undefined, inspected: false, cliProbeFailed: true })],
    });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const wizard = within(await screen.findByRole("region", { name: "首次使用" }));
    expect(wizard.getByText(/本机已有桌面版，不会重装/)).toBeVisible();
    expect(wizard.queryByRole("button", { name: /安装/ })).toBeNull();
    await userEvent.click(wizard.getByRole("button", { name: "直接接上" }));
    expect(api.action).toHaveBeenLastCalledWith("connect", "claude", false);
  });

  it("rechecks an unknown first install before account or installation actions", async () => {
    const state = fixture({
      authorized: false, statuses: [{ agent: "claude", name: "Claude Code", state: "nocli", badge: "待检查" }],
      tools: [tool({ cliInstalled: false, cliVersion: undefined, inspected: false, cliProbeFailed: true,
        guiInstalled: false, guiVersion: undefined })],
    });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const wizard = within(await screen.findByRole("region", { name: "首次使用" }));
    expect(wizard.queryByRole("button", { name: /安装|登录/ })).toBeNull();
    await userEvent.click(wizard.getByRole("button", { name: "重新检查" }));
    expect(api.action).toHaveBeenLastCalledWith("check-updates", undefined, false);
  });

  it("keeps configured assistants launchable during a gateway timeout and rechecks on wallet refresh", async () => {
    const saved = fixture({
      statuses: fixture().statuses.map(s => ({ ...s, state: "offline", badge: "连接待确认", installed: true, configured: true })),
    });
    api.state.mockResolvedValue(saved);
    api.action.mockImplementation(async action => action === "refresh" ? fixture({
      balance: { text: "余额 ¥33.00", low: false },
      statuses: saved.statuses.map(s => ({ ...s, state: "ok", badge: "能用了" })),
    }) : saved);
    render(<App />);
    const codex = within(await screen.findByRole("article", { name: "Codex" }));
    expect(await codex.findByText("本机配置已保存，可以打开 · 发消息需要联网")).toBeVisible();
    expect(screen.queryByText("有助手需要处理")).toBeNull();
    expect(screen.queryByRole("button", { name: /一键修复|测试对话/ })).toBeNull();
    expect(screen.getByRole("button", { name: "打开 Claude · Claude Code" })).toBeEnabled();
    await userEvent.click(codex.getByRole("button", { name: "打开 Codex · Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "codex", false);
    // Offline: free checks stay, the paid test message waits for a confirmed connection.
    const offlineMenu = await openMenu("Codex");
    expect(within(offlineMenu).queryByRole("menuitem", { name: /测试模型回复/ })).toBeNull();
    await userEvent.click(within(offlineMenu).getByRole("menuitem", { name: "在命令行中打开" }));
    expect(api.action).toHaveBeenLastCalledWith("launch", "codex", false);
    await userEvent.click(screen.getByRole("button", { name: "刷新余额" }));
    expect(await screen.findByText("余额 ¥33.00")).toBeVisible();
    const menu = await openMenu("Codex");
    expect(within(menu).getByRole("menuitem", { name: /检查连接（免费）/ })).not.toHaveAttribute("aria-disabled", "true");
  });

  it("does not let an unrelated CLI update block the installed Codex desktop", async () => {
    const saved = fixture({
      statuses: [{ agent: "codex", name: "Codex", state: "offline", badge: "连接待确认", installed: true, configured: true }],
      tools: [tool({ agent: "codex", cliInstall: { status: "running", phase: "install" }, guiInstall: { status: "ready" } })],
      installTasks: [{ agent: "codex", busy: true, line: "CLI · 正在安装" }],
    });
    api.state.mockResolvedValue(saved);
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "打开 Codex · Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "codex", false);
  });

  it("waits for the desktop installer itself before allowing a local launch", async () => {
    api.state.mockResolvedValue(fixture({
      statuses: [{ agent: "codex", name: "Codex", state: "offline", badge: "连接待确认", installed: true, configured: true }],
      tools: [tool({ agent: "codex", cliInstall: { status: "running" }, guiInstall: { status: "running" } })],
      installTasks: [{ agent: "codex", busy: true, line: "桌面版 · 正在安装" }],
    }));
    render(<App />);
    expect(await screen.findByRole("button", { name: "打开 Codex · Codex" })).toBeDisabled();
  });

  it("distinguishes a connected account and a written menu from Claude loading it", async () => {
    api.state.mockResolvedValue(fixture({
      statuses: [{ ...fixture().statuses[0], testProof: "approved", workspaceLabel: "个人工作区", accountLabel: "a***@example.com" }, fixture().statuses[1]],
      tools: [tool({ cliVersion: "2.1.347" }), tool({ agent: "codex" })], catalogs: { claude: {
      enabled: true, agent: "claude", version: 1, tier: "balanced", gui_model_synced: true,
      desktop_model: "gpt-6.3-astra", default_model: "claude-opus-5-5", active_model: "claude-opus-5-5",
      models: [{ id: "gpt-6.3-astra", desktop_id: "claude-jieshang-test" }, { id: "claude-opus-5-5" }],
    } } }));
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    expect(await card.findByText("可以使用 · 桌面版用 gpt-6.3-astra")).toBeVisible();
    expect(card.queryByText("能用了")).toBeNull();
    await pickMenu("Claude Code", /测试模型回复（按量计费）/);
    const dialog = await screen.findByRole("dialog", { name: "发送一条测试消息？" });
    expect(dialog).toHaveTextContent("命令行模型 · claude-opus-5-5");
    expect(dialog).toHaveTextContent("无法确认 Claude 桌面版是否已加载模型");
    expect(api.action).not.toHaveBeenCalled();
    await userEvent.click(within(dialog).getByRole("button", { name: "取消" }));
    const detail = within(await openDetail("Claude Code"));
    expect(detail.getByText("已同步 · 本档 2 款可选")).toHaveAttribute("title", expect.stringContaining("本机配置"));
  });

  it("asks again after cancelling or failing to confirm a Claude desktop configuration change", async () => {
    api.state.mockResolvedValue(fixture());
    api.action.mockImplementation(async (action, agent, confirm) => {
      if (action !== "launch-gui") return fixture();
      if (confirm) throw "未能写入 Claude 桌面版配置";
      return fixture({ view: {
        screen: "confirm", agent, action, line: "Claude 正在使用其他配置。", button: "切换并打开",
      } });
    });
    render(<App />);
    const open = await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
    await userEvent.click(open);
    await userEvent.click(await screen.findByRole("button", { name: "先不" }));
    expect(api.action).not.toHaveBeenCalledWith("launch-gui", "claude", true);
    await userEvent.click(open);
    await userEvent.click(await screen.findByRole("button", { name: "切换并打开" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "claude", true);
    const error = await screen.findByRole("alert");
    expect(error).toHaveTextContent("未能写入 Claude 桌面版配置");
    expect(screen.queryByRole("dialog")).toBeNull();
    await userEvent.click(within(error).getByRole("button", { name: "重试" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "claude", false);
    expect(await screen.findByRole("dialog")).toHaveTextContent("Claude 正在使用其他配置。");
  });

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
    await openDetail("Claude Code");
    const panel = within(await screen.findByRole("region", { name: "桌面默认模型" }));
    expect(panel.getByText("本档可用 2 款 · 待同步")).toBeVisible();
    expect(panel.getAllByRole("button")).toHaveLength(1);
    await userEvent.click(panel.getByRole("button", { name: "更换模型" }));
    const dialog = within(await screen.findByRole("dialog", { name: "省钱线路 · 桌面模型" }));
    expect(dialog.getAllByRole("listitem")).toHaveLength(2);
    // The dialog is mounted before its opening animation becomes visible.
    await waitFor(() => expect(dialog.getByText("当前默认")).toBeVisible());
    await userEvent.type(dialog.getByRole("textbox"), "DEEP");
    expect(dialog.getAllByRole("listitem")).toHaveLength(1);
    expect(dialog.getByRole("button", { name: "将 DeepSeek V3.2 设为默认" })).toBeEnabled();
  });

  it("turns the primary desktop CTA into a model picker trigger when no desktop model is chosen yet", async () => {
    const state = fixture({
      catalogs: {
        claude: {
          enabled: true,
          agent: "claude",
          version: 1,
          tier: "balanced",
          tier_label: "均衡",
          default_model: "claude-sonnet-4-5",
          models: [
            { id: "claude-sonnet-4-5", display_name: "Claude Sonnet 4.5", vendor: "Anthropic" },
            { id: "deepseek-v3.2", display_name: "DeepSeek V3.2", vendor: "DeepSeek", desktop_id: "claude-ds" },
          ],
        },
      },
    });
    api.state.mockResolvedValue(state);
    render(<App />);
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const cta = await within(claude).findByRole("button", { name: "先选桌面模型 · Claude Code" });
    expect(cta).toBeEnabled();
    await userEvent.click(cta);
    const dialog = await screen.findByRole("dialog", { name: "均衡线路 · 桌面模型" });
    // The dialog fades in; under a loaded runner it can still be at opacity 0.
    await waitFor(() => expect(dialog).toBeVisible());
    await userEvent.type(within(dialog).getByRole("textbox"), "Deep");
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(cta).toHaveFocus();
    await userEvent.click(cta);
    const reopened = await screen.findByRole("dialog", { name: "均衡线路 · 桌面模型" });
    expect(within(reopened).getByRole("textbox")).toHaveValue("");
  });

  it("avoids repeating 待同步 in the top pill when the inline sync recovery bar is shown", async () => {
    const state = fixture({
      catalogs: {
        claude: {
          enabled: true,
          agent: "claude",
          version: 1,
          tier: "balanced",
          tier_label: "均衡",
          default_model: "claude-sonnet-4-5",
          desktop_model: "claude-sonnet-4-5",
          gui_model_synced: true,
          gui_model_pending: true,
          models: [
            { id: "claude-sonnet-4-5", display_name: "Claude Sonnet 4.5", vendor: "Anthropic" },
          ],
        },
      },
    });
    api.state.mockResolvedValue(state);
    render(<App />);
    const panel = within(await screen.findByRole("region", { name: "桌面默认模型" }));
    expect(panel.getByText("本档可用 1 款")).toBeVisible();
    expect(panel.queryByText("本档可用 1 款 · 待同步")).toBeNull();
    expect(panel.getByText("命令行已更新 · 桌面版待同步")).toBeVisible();
  });

  it("shows the styled GLM replacement prompt on the Codex card when needed", async () => {
    const state = fixture({
      statuses: [
        { agent: "claude", name: "Claude Code", state: "ok", badge: "能用了" },
        { agent: "codex", name: "Codex", state: "ok", badge: "能用了" },
      ],
      catalogs: {
        codex: {
          enabled: true,
          agent: "codex",
          version: 1,
          tier: "economy",
          default_model: "gpt-5.4",
          needs_replacement: true,
          models: [{ id: "gpt-5.4", display_name: "GPT 5.4", vendor: "OpenAI" }],
        },
      },
    });
    api.state.mockResolvedValue(state);
    render(<App />);
    const codex = await screen.findByRole("article", { name: "Codex" });
    expect(within(codex).getByText("当前档位不支持所选模型，需要换个模型")).toBeVisible();
    // One action that works replaces the open button that would not.
    expect(within(codex).queryByRole("button", { name: "打开 Codex · Codex" })).toBeNull();
    expect(within(codex).getByRole("button", { name: "选择其他模型 · Codex" })).toBeEnabled();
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
    const menu = await openMenu("Claude Code");
    expect(within(menu).getByRole("menuitem", { name: "在命令行中打开" })).not.toHaveAttribute("aria-disabled", "true");
    expect(within(screen.getByRole("article", { name: "Codex" })).queryByText("检查工作区")).toBeNull();
  });

  it("promotes desktop install as the primary action while keeping CLI usable", async () => {
    // Codex is fine here; a Codex that needs the user would take the one solid button.
    const missingGUI = fixture({
      statuses: fixture().statuses.map(s => ({ ...s, state: "ok", badge: "能用了" })),
      tools: [tool({ guiInstalled: false, guiVersion: undefined })],
    });
    api.state.mockResolvedValue(missingGUI);
    api.action.mockResolvedValue(missingGUI);
    render(<App />);
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const installBtn = await within(claude).findByRole("button", { name: "安装桌面版 · Claude Code" });
    expect(installBtn).toHaveClass("primary");
    await userEvent.click(within(claude).getByRole("button", { name: "用命令行打开 · Claude Code" }));
    expect(api.action).toHaveBeenCalledWith("launch", "claude", false);
    await userEvent.click(installBtn);
    expect(api.action).toHaveBeenCalledWith("install-suite", "claude", false);
    expect(within(claude).getByRole("button", { name: "用命令行打开 · Claude Code" })).toBeEnabled();
    expect(screen.queryByText(/补装桌面版/)).not.toBeInTheDocument();
  });

  it("requires explicit web authorization for expired credentials and keeps stopped connections stopped", async () => {
    const state = fixture();
    state.statuses[0] = { ...state.statuses[0], state: "stopped", badge: "已停用", configured: true };
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "查看账户 · Claude Code" }));
    expect(api.action).toHaveBeenLastCalledWith("open-web", "claude", false);
    await userEvent.click(screen.getByRole("button", { name: "重新登录 · Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "codex", false);
  });

  it("shows repair only for an assistant with a problem, once", async () => {
    const state = fixture();
    state.statuses[1] = { ...state.statuses[1], state: "conflict", badge: "登录冲突" };
    api.state.mockResolvedValue(state);
    render(<App />);
    await screen.findByRole("button", { name: "一键修复 · Codex" });
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    expect(names(claude).some((n) => n.includes("一键修复"))).toBe(false);
    const codex = screen.getByRole("article", { name: "Codex" });
    expect(names(codex).filter((n) => n.includes("一键修复"))).toHaveLength(1);
  });

  it("keeps the desktop primary with the CLI one click away under the row menu", async () => {
    api.state.mockResolvedValue(fixture({ statuses: fixture().statuses.map(s => ({ ...s, state: "ok", badge: "能用了" })) }));
    render(<App />);
    await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const list = names(claude);
    expect(list).toEqual(["打开 Claude · Claude Code", ""]);
    expect(within(claude).getByRole("button", { name: "打开 Claude · Claude Code" })).toHaveClass("primary");
    expect(screen.getAllByRole("button").filter((b) => b.classList.contains("primary"))).toHaveLength(1);
    await userEvent.click(within(claude).getByRole("button", { name: "打开 Claude · Claude Code" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "claude", false);
    await pickMenu("Claude Code", "在命令行中打开");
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
    const claude = await openDetail("Claude Code", "版本与组件");
    expect(within(claude).getByText("可升级 桌面 2.1.0")).toBeInTheDocument();
    expect(within(claude).queryByText("可升级 1.0.0")).not.toBeInTheDocument();
    await userEvent.click(within(claude).getByRole("button", { name: "Codex" }));
    expect(await within(claude).findByText("可升级 CLI 0.9.0 · 桌面 2.2.0")).toBeInTheDocument();
  });

  it.each([true, false])("retries the whole authorized setup after an interrupted install (cancelled=%s)", async (cancelled) => {
    const state = fixture({
      authorized: true,
      statuses: [{ agent: "codex", name: "Codex", state: "nocli", badge: "未安装" }],
      tools: [tool({ agent: "codex", cliInstalled: false, guiInstalled: false })],
      installTasks: [{ agent: "codex", busy: false, cancelled, error: cancelled ? undefined : "下载失败", line: "未完成" }],
    });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Codex" }));
    await userEvent.click(await card.findByRole("button", { name: "重试安装并接上 · Codex" }));
    expect(api.action).toHaveBeenCalledWith("connect", "codex", false);
    expect(card.getByRole("button", { name: "仅安装 · Codex" })).toBeVisible();
    expect(card.queryByRole("button", { name: "重试安装" })).toBeNull();
  });

  it.each(["claude", "codex"] as const)("connects %s with one action, keeping the chosen assistant through authorization", async (agent) => {
    const name = agent === "claude" ? "Claude Code" : "Codex";
    const fresh = fixture({
      authorized: false,
      statuses: [{ agent, name, state: "nocli", badge: "未安装" }],
      tools: [tool({ agent, cliInstalled: false, guiInstalled: false })],
    });
    api.state.mockResolvedValue(fresh);
    api.action.mockResolvedValue({ ...fresh, authorized: true });
    render(<App />);
    const wizard = within(await screen.findByRole("region", { name: "首次使用" }));
    if (agent === "codex") {
      await userEvent.click(wizard.getByRole("checkbox", { name: /Codex/ }));
      await userEvent.click(wizard.getByRole("checkbox", { name: /Claude/ }));
    }
    await userEvent.click(wizard.getByRole("button", { name: "下一步：登录账号" }));
    expect(api.action).toHaveBeenCalledWith("switch-account", agent, false);
    const authorized = within(await screen.findByRole("region", { name: "首次使用" }));
    await userEvent.click(await authorized.findByRole("button", { name: "安装并接上" }));
    expect(api.action).toHaveBeenCalledWith("connect", agent, false);
    expect(api.action.mock.calls.map(([a]) => a)).toEqual(["switch-account", "connect"]);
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
    const wizard = within(await screen.findByRole("region", { name: "首次使用" }));
    expect(wizard.getByRole("checkbox", { name: /Claude.*推荐/ })).toHaveAttribute("aria-checked", "true");
    expect(wizard.getByRole("checkbox", { name: /Codex/ })).toHaveAttribute("aria-checked", "false");
    expect(screen.queryByRole("button", { name: /打开 Claude|打开 Codex/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /检查连接/ })).not.toBeInTheDocument();
    expect(wizard.getByRole("button", { name: "下一步：登录账号" })).toHaveClass("primary");
    await userEvent.click(wizard.getByRole("button", { name: "只安装应用，稍后再接" }));
    expect(api.action).toHaveBeenLastCalledWith("install-suite", "claude", false);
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
    expect(within(claude).getAllByText(/正在下载：120.0/).length).toBeGreaterThan(0);
    expect(within(claude).getByText("来源：官方加速镜像")).toBeInTheDocument();

    const codex = screen.getByRole("article", { name: "Codex" });
    const alerts = within(codex).getAllByRole("alert");
    expect(alerts).toHaveLength(1);
    expect(alerts[0].textContent?.match(/0X80073D28/g)).toHaveLength(1);
    expect(within(codex).getByRole("button", { name: "重试安装" })).toBeEnabled();
    expect(within(codex).getByRole("button", { name: "联系客服" })).toBeEnabled();
  });
});

describe("daily use with saved settings", () => {
  const saved = () => fixture({
    workspace: { kind: "personal", label: "个人工作区" }, accountLabel: "A",
    statuses: fixture().statuses.map(s => ({ ...s, configured: true, installed: true, state: "ok", badge: "已配置",
      accountLabel: s.agent === "claude" ? "A" : "B", workspaceLabel: s.agent === "claude" ? "个人工作区" : "团队 B" })),
  });

  it("opens an existing desktop while checking even with no CLI", async () => {
    const state = saved();
    state.tools = [tool({}), tool({ agent: "codex", cliInstalled: false })];
    state.statuses[1] = { ...state.statuses[1], installed: false, state: "checking" };
    api.state.mockResolvedValue(state);
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "打开 Codex · Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "codex", false);
  });

  it("retries failed updates without starting a suite install", async () => {
    api.state.mockResolvedValue({ ...saved(), installTasks: [{ agent: "codex", component: "update", busy: false, line: "桌面版更新失败", error: "请重试" }] });
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "重试更新" }));
    expect(api.action).toHaveBeenLastCalledWith("update-tool", "codex", false);
  });

  it("treats a terminal PATH restriction as a notice and keeps both Codex launch actions", async () => {
    const state = saved();
    const notice = "未能设置终端路径，可从接上AI打开命令行。";
    state.tools = [tool({ agent: "codex", cliInstall: { status: "ready", phase: "path", notice } })];
    state.installTasks = [{ agent: "codex", component: "cli", busy: false, line: "命令行已安装。" }];
    api.state.mockResolvedValue(state);
    render(<App />);
    const codex = within(await screen.findByRole("article", { name: "Codex" }));
    expect(codex.getByText(notice)).toBeVisible();
    expect(codex.getByRole("button", { name: /打开 Codex/ })).toBeEnabled();
    expect(codex.getByRole("button", { name: /用命令行打开/ })).toBeEnabled();
    expect(codex.queryByRole("button", { name: /重试安装|重试更新/ })).toBeNull();
    expect(api.action).not.toHaveBeenCalled();
    await userEvent.click(codex.getByRole("button", { name: /用命令行打开/ }));
    expect(api.action).toHaveBeenLastCalledWith("launch", "codex", false);
  });

  const legacyRegistration = {
    status: "failed", phase: "install", source: "mirror",
    failure: { code: "installation", nativeCode: "0X80073CF6", message: "安装未完成，请复制安装诊断查看具体原因。" },
  };

  it("keeps working Codex entries after an alias denial and retries only the desktop on demand", async () => {
    const state = saved();
    state.tools = [tool({ agent: "codex", guiVersion: "26.1209.5187.0", latestGui: "26.1215.5372.0",
      updateAvailable: true, guiInstall: { ...legacyRegistration, operation: "update", targetVersion: "26.1215.5372.0",
        failure: { ...legacyRegistration.failure, code: "permission", appxAliasDenied: true,
          appxParentAccess: "no-both", appxProfileAccess: "user-only" } } })];
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const codex = within(await screen.findByRole("article", { name: "Codex" }));
    expect(codex.getByText(/拒绝创建命令行别名/)).toBeVisible();
    expect(codex.getByText(/0x80070005/)).toBeVisible();
    expect(codex.getByRole("button", { name: /打开 Codex/ })).toBeEnabled();
    expect(codex.getByRole("button", { name: /用命令行打开/ })).toBeEnabled();
    expect(codex.queryByRole("button", { name: /重试安装|检查启动项|重试更新/ })).toBeNull();
    expect(api.action).not.toHaveBeenCalled();
    await userEvent.click(codex.getByRole("button", { name: "权限处理后重试" }));
    expect(api.action).toHaveBeenCalledTimes(1);
    expect(api.action).toHaveBeenCalledWith("update-tool", "codex", false, "gui");
  });

  it("keeps both working entry points after the beta.26 Windows restart and retries only the Codex desktop", async () => {
    const state = saved();
    state.tools = [
      tool({ guiInstalled: false, guiVersion: undefined, guiInstall: legacyRegistration }),
      tool({ agent: "codex", guiInstall: legacyRegistration, guiVersion: "26.1209.5187.0",
        latestGui: "26.1215.2850.0", cliVersion: "0.178.0", latestCli: "0.179.0", updateAvailable: true }),
    ];
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const codex = within(await screen.findByRole("article", { name: "Codex" }));
    const claude = within(screen.getByRole("article", { name: "Claude Code" }));
    expect(screen.queryByText("Claude、Codex 需要处理")).toBeNull();
    expect(screen.getByRole("heading", { name: "已保留原来的配置" })).toBeVisible();
    expect(codex.getByText("已检测到原版本 · 上次更新未完成")).toBeVisible();
    expect(screen.queryByText("上次安装没有完成")).toBeNull();
    expect(codex.queryByRole("alert")).toBeNull();
    expect(codex.queryByText("重试安装")).toBeNull();
    expect(codex.getByText(/Windows 未能注册/)).toBeVisible();
    expect(codex.getByRole("button", { name: /用命令行打开/ })).toBeEnabled();
    expect(claude.getByRole("button", { name: /用命令行打开/ })).toBeEnabled();
    expect(claude.getByRole("button", { name: "重试安装" })).toBeEnabled();
    expect(claude.queryByRole("button", { name: /安装桌面版/ })).toBeNull();
    expect(api.action).not.toHaveBeenCalled();
    await userEvent.click(codex.getByRole("button", { name: /打开 Codex/ }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "codex", false);
    await userEvent.click(codex.getByRole("button", { name: /用命令行打开/ }));
    expect(api.action).toHaveBeenLastCalledWith("launch", "codex", false);
    await userEvent.click(codex.getByRole("button", { name: /打开 Windows 应用设置/ }));
    expect(api.action).toHaveBeenLastCalledWith("open-app-repair", "codex", false);
    await userEvent.click(codex.getByRole("button", { name: "重试更新" }));
    expect(api.action).toHaveBeenLastCalledWith("update-tool", "codex", false, "gui");
    expect(api.action.mock.calls.some(([action]) => action === "install-suite")).toBe(false);
  });

  it("retains scoped CLI update recovery when the GUI and CLI both have a new version", async () => {
    const state = saved();
    state.tools = [tool({ agent: "codex", cliVersion: "0.178.0", latestCli: "0.179.0", latestGui: "26.1220.100.0",
      cliInstall: { status: "failed", operation: "update", targetVersion: "0.179.0",
        failure: { code: "network", message: "暂时无法下载" } } })];
    api.state.mockResolvedValue(state);
    render(<App />);
    const codex = within(await screen.findByRole("article", { name: "Codex" }));
    expect(codex.getByRole("button", { name: /打开 Codex/ })).toBeEnabled();
    await userEvent.click(codex.getByRole("button", { name: "重试更新" }));
    expect(api.action).toHaveBeenLastCalledWith("update-tool", "codex", false, "cli");
  });

  it("leaves a failed Windows registration out of bulk updates while keeping a separate retry", async () => {
    const state = saved();
    state.tools = [tool({ agent: "codex", guiInstall: legacyRegistration, guiVersion: "26.1209.5187.0",
      latestGui: "26.1215.2850.0", cliVersion: "0.178.0", latestCli: "0.179.0", updateAvailable: true })];
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "更新其他组件" }));
    expect(api.action).toHaveBeenCalledTimes(1);
    expect(api.action).toHaveBeenCalledWith("update-tool", "codex", false, "cli");
    expect(screen.getByRole("button", { name: "重试更新" })).toBeEnabled();
  });

  it("keeps a real registration issue visible until Windows reports a healthy package", async () => {
    const state = saved();
    state.tools = [tool({ agent: "codex", guiRegistrationIssue: true, guiInstall: legacyRegistration })];
    api.state.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Codex" }));
    expect(card.getByText(/桌面版注册异常 · 可以先用命令行/)).toBeVisible();
    expect(card.getByRole("button", { name: /用命令行打开/ })).toBeEnabled();
    expect(card.getByRole("button", { name: /打开 Windows 应用设置/ })).toBeEnabled();
    expect(card.queryByRole("button", { name: /重试安装/ })).toBeNull();
    expect(card.getByRole("button", { name: "重新检查更新" })).toBeEnabled();
    const detail = within(await openDetail("Codex", "版本与组件"));
    expect(detail.getByText(/4\.29\.0\.0 · 注册异常/)).toBeVisible();
  });

  it("only attempts to repair Windows registration after a second explicit click", async () => {
    const state = saved();
    state.tools = [tool({ agent: "codex", guiRegistrationIssue: true, guiInstall: legacyRegistration })];
    api.state.mockResolvedValue(state);
    api.action.mockImplementation(async (action, agent, confirm) => action === "home" ? state : {
      ...state, view: confirm
        ? { screen: "done", action: "home", agent, line: "已修复原版本的启动项。", button: "返回首页" }
        : { screen: "confirm", action, agent, line: "要修复 Codex 的启动项吗？", button: "修复启动项" },
    });
    render(<App />);
    const check = async () => {
      await userEvent.click(await screen.findByRole("button", { name: "检查启动项" }));
      const dialog = await screen.findByRole("dialog", { name: "请确认" });
      await waitFor(() => expect(dialog).toBeVisible());
      return within(dialog);
    };
    const first = await check();
    expect(api.action.mock.calls).toEqual([["check-registration", "codex", false]]);
    await userEvent.click(first.getByRole("button", { name: "先不" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(api.action.mock.calls.at(-1)).toEqual(["home"]);
    const second = await check();
    await userEvent.click(second.getByRole("button", { name: "修复启动项" }));
    // Motion mounts the new description one frame before the dialog fades in.
    await waitFor(() => expect(screen.getByText("已修复原版本的启动项。")).toBeVisible());
    expect(api.action.mock.calls.slice(2)).toEqual([
      ["check-registration", "codex", false], ["check-registration", "codex", true],
    ]);
  });

  it.each([["Windows", false, true], ["Windows", true, false], ["macOS", false, false]] as const)(
    "shows the registration check in the menu only on managed Windows desktops (%s, external=%s)", async (os, external, available) => {
      const state = saved();
      state.os = os;
      state.tools = [tool({ agent: "claude", guiExternal: external })];
      api.state.mockResolvedValue(state);
      api.action.mockResolvedValue(state);
      render(<App />);
      const menu = within(await openMenu("Claude Code"));
      const item = menu.queryByRole("menuitem", { name: "检查桌面版启动项" });
      if (!available) {
        expect(item).toBeNull();
        return;
      }
      expect(item).toBeEnabled();
      await userEvent.click(item!);
      expect(api.action.mock.calls).toEqual([["check-registration", "claude", false]]);
    },
  );

  it("rechecks a Windows query failure instead of installing or updating", async () => {
    const state = saved();
    state.tools = [tool({ agent: "codex", guiInstall: { status: "failed", operation: "update",
      targetVersion: "26.1220.0.0", failure: { code: "probe", message: "暂时无法确认桌面版的安装和运行状态" } },
      latestGui: "26.1220.0.0" })];
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Codex" }));
    expect(card.getByRole("button", { name: /打开 Codex/ })).toBeEnabled();
    expect(card.queryByRole("button", { name: /重试安装|重试更新/ })).toBeNull();
    await userEvent.click(card.getByRole("button", { name: "重新检查更新" }));
    expect(api.action).toHaveBeenLastCalledWith("check-updates", undefined, false);
  });

  it("retires historical and in-memory errors after a healthy recheck", async () => {
    const state = saved();
    state.tools = [
      tool({ guiInstall: legacyRegistration }),
      tool({ agent: "codex", guiInstall: { status: "ready", phase: "rechecked" } }),
    ];
    state.installTasks = [{ agent: "codex", component: "update-gui", busy: false, line: "未完成", error: "Windows 未能注册桌面版" }];
    api.state.mockResolvedValue(state);
    render(<App />);
    expect(await screen.findByRole("button", { name: /打开 Codex/ })).toBeEnabled();
    expect(screen.queryByText(/未能注册|0X80073CF6|上次安装没有完成/)).toBeNull();
    expect(screen.queryByRole("button", { name: /重试安装|重试更新/ })).toBeNull();
  });

  it.each([true, false])("keeps the CLI accessible when Windows cannot query desktop (cached=%s)", async cached => {
    const state = saved();
    state.tools = [tool({ agent: "codex", guiProbeFailed: true, guiInstalled: cached, guiInspected: cached,
      guiVersion: cached ? "26.1209.5187.0" : undefined, latestGui: "26.1215.2850.0", updateAvailable: cached })];
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Codex" }));
    expect(card.getByRole("button", { name: /用命令行打开/ })).toBeEnabled();
    if (cached) expect(card.getByRole("button", { name: /打开 Codex/ })).toBeEnabled();
    expect(screen.getByRole("heading", { name: "暂时无法确认 Codex 桌面版" })).toBeVisible();
    expect(card.queryByRole("button", { name: /重试安装|安装桌面版|重试更新/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "全部更新" })).toBeNull();
    await userEvent.click(card.getByRole("button", { name: "重新检查更新" }));
    expect(api.action).toHaveBeenLastCalledWith("check-updates", undefined, false);
    const detail = within(await openDetail("Codex", "版本与组件"));
    expect(detail.getByText(cached ? "26.1209.5187.0 · 暂未确认" : "暂未确认")).toBeVisible();
    expect(detail.queryByRole("button", { name: /更新桌面版至|安装桌面版/ })).toBeNull();
  });

  it("keeps the command-line fallback after both updates fail without mixing up their error messages", async () => {
    const state = saved();
    state.tools = [tool({ agent: "codex", guiInstall: legacyRegistration, latestGui: "26.1215.2850.0",
      cliInstall: { status: "failed", operation: "update", failure: { code: "network", message: "命令行下载失败" } },
      latestCli: "2.2.0" })];
    state.installTasks = [{ agent: "codex", component: "update-cli", busy: false, line: "未完成", error: "下载失败" }];
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Codex" }));
    expect(card.getByRole("button", { name: /用命令行打开/ })).toBeEnabled();
    expect(card.getByText("命令行下载失败")).toBeVisible();
    expect(card.queryByText(/0X80073CF6/)).toBeNull();
    await userEvent.click(card.getByRole("button", { name: "重试更新" }));
    expect(api.action).toHaveBeenLastCalledWith("update-tool", "codex", false, "cli");
  });

  it("offers a recheck and only the missing CLI while the desktop is unconfirmed", async () => {
    const state = saved();
    state.tools = [tool({ agent: "codex", cliInstalled: false, guiInstalled: false, guiInspected: false,
      cliVersion: undefined, guiVersion: undefined, guiProbeFailed: true })];
    state.statuses[1] = { ...state.statuses[1], installed: false, state: "nocli" };
    api.state.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Codex" }));
    expect(card.getByRole("button", { name: "重新检查更新" })).toBeEnabled();
    expect(card.getByRole("button", { name: /安装命令行/ })).toBeEnabled();
    expect(card.queryByText(/需要重新安装|重试安装|安装桌面版|安装应用/)).toBeNull();
  });

  it("does not offer a direct download over the Store edition in the component details", async () => {
    const state = saved();
    state.tools = [tool({ latestGui: "20.0.0.0", guiInstall: { status: "failed", operation: "update", source: "msstore",
      failure: { code: "channel", message: "请在商店中更新" } } })];
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    await screen.findByRole("article", { name: "Claude Code" });
    const detail = within(await openDetail("Claude Code", "版本与组件"));
    expect(detail.queryByRole("button", { name: /更新桌面版至/ })).toBeNull();
    await userEvent.click(detail.getByRole("button", { name: "从原渠道更新桌面版" }));
    expect(api.action).toHaveBeenLastCalledWith("update-tool", "claude", false, "guide-gui");
  });

  it("rechecks a timeout without repair or reauthorization", async () => {
    const state = saved();
    state.view = { screen: "error", action: "retry", agent: "codex", button: "再试一次", line: "网关超时" };
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "再试一次" }));
    expect(api.action).toHaveBeenLastCalledWith("refresh", "codex", false);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("shows separate spending identities and explicitly scopes the browser handoff", async () => {
    api.state.mockResolvedValue(saved());
    render(<App />);
    const codex = within(await screen.findByRole("article", { name: "Codex" }));
    expect(await codex.findByText("团队 B 付费")).toBeVisible();
    expect(within(screen.getByRole("article", { name: "Claude Code" })).getByText("个人工作区 付费")).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: /账户菜单/ }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "切换账号" }));
    await userEvent.click(await screen.findByRole("button", { name: /切换 Codex · 团队 B/ }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "codex", false);
  });

  it("keeps scoped restore distinct from sign out", async () => {
    api.state.mockResolvedValue(saved());
    api.action.mockResolvedValue(saved());
    render(<App />);
    await goTo("设置");
    await userEvent.click(await screen.findByRole("button", { name: "仅还原 Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("restore", "codex", false);
    await userEvent.click(screen.getByRole("button", { name: "退出登录并还原" }));
    expect(api.action).toHaveBeenLastCalledWith("sign-out", undefined, false);
  });
});

describe("component versions", () => {
  it("warns about an old running Claude for Opus without calling the Sonnet default broken", async () => {
    const state = fixture({
      tools: [tool({ cliVersion: "2.1.347", guiVersion: "19.9903.1.0", runtimeVersion: "2.1.121",
        updateAvailable: true, latestGui: "20.0.0.0", latestCli: "2.1.348" })],
      catalogs: { claude: { enabled: true, version: 1, agent: "claude", tier: "balanced",
        default_model: "claude-opus-5-5", desktop_model: "sonnet", gui_model_synced: true,
        models: [{ id: "sonnet" }, { id: "claude-opus-5-5" }] } },
    });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    // A conversation can still switch to Opus, which this desktop version cannot run.
    expect(card.getByText("使用 Opus 5.5 前，请先更新 Claude 桌面版")).toBeVisible();
    // The Sonnet default keeps working: no failure box, the row stays usable.
    expect(card.queryByText(/桌面版需要更新$/, { selector: "span" })).toBeNull();
    expect(card.getByText(/^可以使用/)).toBeVisible();
    // Only the expired Codex in this fixture needs the user; Claude is not flagged.
    expect(screen.getByRole("heading", { name: "Claude 可以使用，Codex 需要处理" })).toBeVisible();
    expect(card.getByRole("button", { name: "打开 Claude · Claude Code" })).toBeEnabled();
    await userEvent.click(card.getByRole("button", { name: "更新桌面版至 20.0.0.0" }));
    expect(api.action).toHaveBeenCalledWith("update-tool", "claude", false, "gui");
    await userEvent.click(card.getByRole("button", { name: "暂时忽略" }));
    expect(card.queryByText("使用 Opus 5.5 前，请先更新 Claude 桌面版")).toBeNull();
  });

  it("calls an old running Claude a blocker when the default is Opus itself", async () => {
    api.state.mockResolvedValue(fixture({
      tools: [tool({ cliVersion: "2.1.347", guiVersion: "19.9903.1.0", runtimeVersion: "2.1.121", latestGui: "20.0.0.0", updateAvailable: true })],
      catalogs: { claude: { enabled: true, version: 1, agent: "claude", tier: "balanced", default_model: "claude-opus-5-5",
        desktop_model: "claude-opus-5-5", gui_model_synced: true, models: [{ id: "claude-opus-5-5", display_name: "Opus 5.5" }] } },
    }));
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    expect(card.getByText(/桌面版需要更新$/, { selector: "span" })).toHaveTextContent("Claude 桌面版需要更新");
    expect(card.getByText("更新后，完全退出 Claude 再打开，新建一个对话就好。")).toBeVisible();
    expect(card.getByRole("button", { name: "用命令行打开 · Claude Code" })).toBeEnabled();
    // Version numbers and /status sit behind 「查看原因」.
    await userEvent.click(card.getByText("查看原因"));
    expect(card.getByText(/桌面运行版本 2.1.121 低于 Opus 5.5 要求的 2.1.280/)).toBeVisible();
  });

  it("offers independent Codex updates and labels runtime evidence as historical", async () => {
    const state = fixture({
      statuses: [{ agent: "codex", name: "Codex", state: "ok", configured: true, badge: "能用了" }],
      tools: [tool({ agent: "codex", cliVersion: "0.177.3", latestCli: "0.177.4", guiVersion: "26.1209.1.0",
        runtimeVersion: "0.176.1", runtimeAt: "2026-12-16T05:00:00Z", latestGui: "26.1210.1.0", updateAvailable: true })],
      catalogs: { codex: { enabled: true, version: 1, agent: "codex", tier: "balanced", default_model: "test-gpt",
        models: [{ id: "test-gpt", min_runtime_version: "0.177.0" }] } },
    });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Codex" }));
    expect(card.getByText("Codex 上次会话使用的版本偏低")).toBeVisible();
    expect(card.queryByText(/桌面版需要更新/)).toBeNull();
    expect(card.getByRole("button", { name: /打开 Codex/ })).toBeEnabled();
    expect(screen.queryByRole("heading", { name: /Codex 需要处理/ })).toBeNull();
    await userEvent.click(card.getByText("查看原因"));
    expect(card.getByText(/近期桌面会话 0.176.1 低于/)).toBeVisible();
    const detail = within(await openDetail("Codex", "版本与组件"));
    expect(detail.getByText(/近期桌面会话版本 · 0.176.1/)).toBeVisible();
    await userEvent.click(detail.getByRole("button", { name: "更新命令行至 0.177.4" }));
    expect(api.action).toHaveBeenCalledWith("update-tool", "codex", false, "cli");
  });

  it("never equates a desktop package with an engine or replaces an external install", async () => {
    api.state.mockResolvedValue(fixture({ tools: [tool({ agent: "codex", guiVersion: "1.0.0", guiExternal: true, latestGui: "3.0.0" })] }));
    render(<App />);
    expect(within(await screen.findByRole("article", { name: "Codex" })).queryByText(/需要更新$/, { selector: "span" })).toBeNull();
    const card = within(await openDetail("Codex", "版本与组件"));
    expect(card.getByText(/近期桌面会话版本 · 暂未确认/)).toBeVisible();
    expect(card.getByText(/桌面版可升级至 3.0.0/)).toBeVisible();
    expect(card.queryByRole("button", { name: /更新桌面版至/ })).toBeNull();
    expect(card.queryByText(/需要更新$/, { selector: "span" })).toBeNull();
  });

  it.each(["cli", "gui"])("retries only the failed %s component", async kind => {
    api.state.mockResolvedValue(fixture({ installTasks: [{ agent: "codex", component: "update-" + kind, busy: false, line: "", error: "已保留当前安装" }] }));
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "重试更新" }));
    expect(api.action).toHaveBeenCalledWith("update-tool", "codex", false, kind);
  });
});
