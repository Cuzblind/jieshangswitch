import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import type { DesktopState } from "./lib/desktop";
import { goTo, openMenu, pickMenu } from "./test-ui";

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
const native = vi.hoisted(() => ({ invoke: vi.fn(), listen: vi.fn(), listeners: new Map<string, (e: { payload: unknown }) => void>() }));
vi.mock("@tauri-apps/api/core", () => ({ invoke: native.invoke }));
vi.mock("@tauri-apps/api/event", () => ({ listen: native.listen }));
const shown = vi.hoisted(() => vi.fn());
vi.mock("@tauri-apps/api/window", () => ({
  getCurrentWindow: () => ({ show: async () => shown(), unminimize: async () => {}, setFocus: async () => {} }),
}));

type Tool = NonNullable<DesktopState["tools"]>[number];
const tool = (over: Partial<Tool>): Tool => ({
  agent: "claude", cliInstalled: true, guiInstalled: true, guiAvailable: true, inspected: true, guiInspected: true,
  cliVersion: "2.1.347", guiVersion: "4.29.0.0", ...over,
});
const ok = (over: Partial<DesktopState> = {}): DesktopState => ({
  view: { screen: "home" },
  statuses: [
    { agent: "claude", name: "Claude Code", state: "ok", badge: "能用了", configured: true, installed: true },
    { agent: "codex", name: "Codex", state: "ok", badge: "能用了", configured: true, installed: true },
  ],
  version: "0.2.0-beta.26",
  os: "macOS",
  authorized: true,
  support: true,
  engineReady: true,
  balance: { text: "余额 ¥128.40", low: false },
  workspace: { kind: "personal", label: "个人账户" },
  today: { costCny: "3.20", requests: 40, tokens: 1000 },
  tools: [tool({}), tool({ agent: "codex" })],
  ...over,
});

let prefs = { closeToTray: true, notify: true };
beforeEach(() => {
  vi.clearAllMocks();
  native.listeners.clear();
  prefs = { closeToTray: true, notify: true };
  api.subscribe.mockResolvedValue(() => {});
  api.appCheck.mockResolvedValue({ available: false });
  api.appProgress.mockResolvedValue(() => {});
  api.state.mockResolvedValue(ok());
  api.action.mockResolvedValue(ok());
  native.listen.mockImplementation(async (name: string, handler: (e: { payload: unknown }) => void) => {
    native.listeners.set(name, handler);
    return () => native.listeners.delete(name);
  });
  native.invoke.mockImplementation(async (command: string, args?: { prefs?: typeof prefs }) => {
    if (command === "tray_prefs_get") return { ...prefs, available: true };
    if (command === "tray_prefs_set") return { ...(prefs = args!.prefs!), available: true };
    if (command === "system_notify") return undefined;
    return ok();
  });
  localStorage.clear();
  localStorage.setItem("jieshangai:tool-update-check", String(Date.now()));
  localStorage.setItem("jieshangai:client-update-check", String(Date.now()));
});

describe("redesigned home", () => {
  it("says in one line that both assistants can be used, with one solid button", async () => {
    render(<App />);
    expect(await screen.findByRole("heading", { name: "两个助手都可以直接用" })).toBeVisible();
    expect(screen.getAllByRole("button").filter(b => b.classList.contains("primary"))).toHaveLength(1);
    expect(screen.getByRole("button", { name: "打开 Claude · Claude Code" })).toHaveClass("primary");
    expect(screen.getByRole("button", { name: "打开 Codex · Codex" })).not.toHaveClass("primary");
  });

  it("gives the solid button to the assistant opened last", async () => {
    localStorage.setItem("jieshangai:last-agent", "codex");
    render(<App />);
    expect(await screen.findByRole("button", { name: "打开 Codex · Codex" })).toHaveClass("primary");
    expect(screen.getByRole("button", { name: "打开 Claude · Claude Code" })).not.toHaveClass("primary");
  });

  it("shows one reminder at a time and folds the rest into one line", async () => {
    // The first-message tip appears right after the first successful connection.
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    const fresh = ok({ statuses: ok().statuses.map(x => ({ ...x, state: "none", configured: false })), balance: undefined });
    api.state.mockResolvedValue(fresh);
    render(<App />);
    await screen.findByRole("region", { name: "首次使用" });
    act(() => publish(ok({ revision: 2, balance: { text: "余额 ¥1.20", low: true }, today: { costCny: "0", requests: 0, tokens: 0 } })));
    expect(await screen.findByText(/还剩 ¥1\.20/)).toBeVisible();
    expect(screen.queryByText(/先试一句 · 发送后按用量计费/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "先试一句 ›" }));
    expect(screen.getByText(/先试一句 · 发送后按用量计费/)).toBeVisible();
    expect(screen.queryByText(/还剩 ¥1\.20/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "余额快用完了 ›" }));
    expect(screen.getByText(/还剩 ¥1\.20/)).toBeVisible();
  });

  it("does not bring the first-message tip back on a later launch", async () => {
    localStorage.setItem("jieshangai:starter-shown", "1");
    render(<App />);
    await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
    expect(screen.queryByText(/先试一句/)).toBeNull();
  });

  it("lets a row that needs the user keep the solid button over a low balance", async () => {
    const state = ok({ balance: { text: "余额 ¥1.20", low: true } });
    state.statuses[1] = { ...state.statuses[1], state: "expired", badge: "需要重新接上" };
    api.state.mockResolvedValue(state);
    render(<App />);
    expect(await screen.findByRole("heading", { name: "Claude 可以使用，Codex 需要处理" })).toBeVisible();
    expect(screen.getByRole("button", { name: "余额快用完了 ›" })).toBeVisible();
    const solid = screen.getAllByRole("button").filter(b => b.getAttribute("data-variant") === "primary");
    expect(solid.map(b => b.textContent)).toEqual(["重新登录 · Codex"]);
  });

  it("does not call a needed model change 'everything works'", async () => {
    const state = ok({ catalogs: { codex: { enabled: true, version: 1, agent: "codex", tier: "balanced", default_model: "glm", needs_replacement: true, models: [{ id: "glm" }] } } });
    api.state.mockResolvedValue(state);
    render(<App />);
    expect(await screen.findByRole("heading", { name: "Claude 可以使用，Codex 需要处理" })).toBeVisible();
    expect(screen.queryByText("两个助手都可以直接用")).toBeNull();
  });

  it("says messages need money when the balance is used up even if apps open", async () => {
    api.state.mockResolvedValue(ok({ balance: { text: "余额 ¥0.00", low: true, red: true } }));
    localStorage.setItem("jieshangai:balance-snooze", JSON.stringify({ key: "", until: 0 }));
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "稍后提醒" }));
    expect(await screen.findByRole("heading", { name: "可以打开助手，充值后才能发消息" })).toBeVisible();
  });

  it("restores only the chosen assistant from its menu", async () => {
    render(<App />);
    await pickMenu("Codex", "仅还原 Codex 的设置…");
    expect(api.action).toHaveBeenLastCalledWith("restore", "codex", false);
  });

  it("keeps a broken assistant's fix as the one solid action", async () => {
    const state = ok();
    state.statuses[1] = { ...state.statuses[1], state: "expired", badge: "需要重新接上" };
    api.state.mockResolvedValue(state);
    render(<App />);
    const codex = within(await screen.findByRole("article", { name: "Codex" }));
    expect(codex.getByText("授权已过期，请重新登录")).toBeVisible();
    expect(codex.getByRole("button", { name: "重新登录 · Codex" })).toHaveClass("primary");
    expect(screen.getByRole("button", { name: "打开 Claude · Claude Code" })).not.toHaveClass("primary");
    expect(screen.getByRole("heading", { name: "Claude 可以使用，Codex 需要处理" })).toBeVisible();
  });
});

describe("first run", () => {
  it("continues with the second assistant after the first one is set up, without signing in again", async () => {
    const fresh = ok({
      statuses: [
        { agent: "claude", name: "Claude Code", state: "none", badge: "还没接" },
        { agent: "codex", name: "Codex", state: "none", badge: "还没接" },
      ],
      balance: undefined,
      today: undefined,
    });
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    api.state.mockResolvedValue(fresh);
    api.action.mockResolvedValue(fresh);
    render(<App />);
    const wizard = within(await screen.findByRole("region", { name: "首次使用" }));
    expect(wizard.getAllByText(/本机已有桌面版和命令行，不会重装/)).toHaveLength(2);
    await userEvent.click(wizard.getByRole("checkbox", { name: /Codex/ }));
    expect(wizard.queryByRole("button", { name: /安装/ })).toBeNull();
    await userEvent.click(wizard.getByRole("button", { name: "直接接上" }));
    expect(api.action).toHaveBeenLastCalledWith("connect", "claude", false);

    act(() => publish({ ...fresh, revision: 5, statuses: [ok().statuses[0], fresh.statuses[1]] }));
    await userEvent.click(await screen.findByRole("button", { name: "继续接上 Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("connect", "codex", false);
    expect(api.action).not.toHaveBeenCalledWith("switch-account", expect.anything(), expect.anything());
  });
});

describe("first run with one unconfirmed installation", () => {
  it("connects the healthy selection first and continues only after the other one is confirmed", async () => {
    const fresh = ok({
      statuses: [
        { agent: "claude", name: "Claude Code", state: "none", badge: "还没接" },
        { agent: "codex", name: "Codex", state: "none", badge: "还没接" },
      ],
      tools: [tool({ cliInstalled: false, guiInstalled: false, cliProbeFailed: true, inspected: false }),
        tool({ agent: "codex" })],
    });
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async callback => { publish = callback; return () => {}; });
    api.state.mockResolvedValue(fresh);
    api.action.mockResolvedValue(fresh);
    render(<App />);
    const wizard = within(await screen.findByRole("region", { name: "首次使用" }));
    await userEvent.click(wizard.getByRole("checkbox", { name: /Codex/ }));
    await userEvent.click(wizard.getByRole("button", { name: "直接接上" }));
    expect(api.action).toHaveBeenLastCalledWith("connect", "codex", false);
    const partial = { ...fresh, revision: 5, statuses: [fresh.statuses[0], ok().statuses[1]] };
    act(() => publish(partial));
    expect(screen.queryByRole("button", { name: "继续接上 Claude" })).toBeNull();
    api.action.mockResolvedValue({ ...partial, tools: ok().tools, revision: 6 });
    await userEvent.click(await screen.findByRole("button", { name: "重新检查 Claude" }));
    expect(api.action).toHaveBeenLastCalledWith("check-updates", undefined, false);
    await userEvent.click(await screen.findByRole("button", { name: "继续接上 Claude" }));
    expect(api.action).toHaveBeenLastCalledWith("connect", "claude", false);
    expect(api.action.mock.calls.some(([command]) => command === "install-suite")).toBe(false);
  });
});

describe("first run with a slow browser login", () => {
  it("keeps both picks while the login is still on its way", async () => {
    const fresh = ok({
      authorized: false, balance: undefined, today: undefined, workspace: undefined,
      statuses: [
        { agent: "claude", name: "Claude Code", state: "none", badge: "还没接" },
        { agent: "codex", name: "Codex", state: "none", badge: "还没接" },
      ],
    });
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    api.state.mockResolvedValue(fresh);
    api.action.mockResolvedValue(fresh);
    render(<App />);
    const wizard = within(await screen.findByRole("region", { name: "首次使用" }));
    await userEvent.click(wizard.getByRole("checkbox", { name: /Codex/ }));
    await userEvent.click(wizard.getByRole("button", { name: "下一步：登录账号" }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "claude", false);
    // The engine starts connecting before the authorization has arrived.
    act(() => publish({ ...fresh, revision: 2, view: { screen: "connecting", agent: "claude", busy: true } }));
    act(() => publish({ ...fresh, revision: 3, authorized: true, view: { screen: "home" },
      statuses: [ok().statuses[0], { ...fresh.statuses[1], state: "none" }] }));
    await userEvent.click(await screen.findByRole("button", { name: "继续接上 Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("connect", "codex", false);
  });
});

describe("switching both assistants' accounts", () => {
  const twoPayers = (claudeWorkspace: string) => {
    const state = ok();
    state.statuses[0] = { ...state.statuses[0], workspaceLabel: claudeWorkspace, accountLabel: "a***@example.com" };
    state.statuses[1] = { ...state.statuses[1], workspaceLabel: "个人账户", accountLabel: "a***@example.com" };
    return state;
  };
  it("offers Codex only after Claude's payer really changed, and can be ended", async () => {
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    api.state.mockResolvedValue(twoPayers("个人账户"));
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: /账户菜单/ }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "切换账号" }));
    await userEvent.click(await screen.findByRole("button", { name: /依次切换两个助手/ }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "claude", false);
    expect(await screen.findByText("请在网页完成 Claude 的授权，确认由谁付费")).toBeVisible();
    expect(screen.queryByRole("button", { name: "继续授权 Codex" })).toBeNull();
    act(() => publish({ ...twoPayers("研发团队"), revision: 2 }));
    expect(await screen.findByText(/Claude 已改为由 研发团队 · a\*\*\*@example.com 付费/)).toBeVisible();
    await userEvent.click(await screen.findByRole("button", { name: "结束切换" }));
    expect(screen.queryByText(/Claude 已改为由/)).toBeNull();
    expect(api.action).not.toHaveBeenCalledWith("switch-account", "codex", false);
  });

  it("lets the user confirm when same-named accounts hide the change", async () => {
    api.state.mockResolvedValue(twoPayers("个人账户"));
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: /账户菜单/ }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "切换账号" }));
    await userEvent.click(await screen.findByRole("button", { name: /依次切换两个助手/ }));
    await userEvent.click(await screen.findByRole("button", { name: "我已完成" }));
    await userEvent.click(await screen.findByRole("button", { name: "继续授权 Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "codex", false);
  });
});

describe("tray and notifications", () => {
  it("opens an assistant from the tray menu", async () => {
    render(<App />);
    await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
    await waitFor(() => expect(native.listeners.has("tray-launch")).toBe(true));
    await act(async () => native.listeners.get("tray-launch")!({ payload: { agent: "codex" } }));
    expect(api.action).toHaveBeenCalledWith("launch-gui", "codex", false);
    // A plain launch stays in the background.
    expect(shown).not.toHaveBeenCalled();
  });

  it("shows the result of a direct desktop sync retry that no switch feedback owns", async () => {
    api.state.mockResolvedValue(ok({ view: { screen: "home", agent: "claude", switchStatus: "sync-catalog", noticeTone: "warning", notice: "配置由管理员管理，不能写入。" } }));
    render(<App />);
    expect(await screen.findByText("配置由管理员管理，不能写入。")).toBeVisible();
  });

  it("notifies once when the balance turns low while the window is away", async () => {
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    const focus = vi.spyOn(document, "hasFocus").mockReturnValue(false);
    try {
      render(<App />);
      await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
      await waitFor(() => expect(native.invoke).toHaveBeenCalledWith("tray_prefs_get"));
      act(() => publish(ok({ revision: 2, balance: { text: "余额 ¥1.20", low: true } })));
      await waitFor(() => expect(native.invoke).toHaveBeenCalledWith("system_notify", expect.objectContaining({ title: "余额快用完了" })));
      act(() => publish(ok({ revision: 3, balance: { text: "余额 ¥1.10", low: true } })));
      expect(native.invoke.mock.calls.filter(([c]) => c === "system_notify")).toHaveLength(1);
    } finally {
      focus.mockRestore();
    }
  });

  it("does not notify while the user is looking at the window, or when notifications are off", async () => {
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    const focus = vi.spyOn(document, "hasFocus").mockReturnValue(true);
    try {
      render(<App />);
      await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
      act(() => publish(ok({ revision: 2, balance: { text: "余额 ¥1.20", low: true } })));
      await act(async () => {});
      expect(native.invoke).not.toHaveBeenCalledWith("system_notify", expect.anything());
    } finally {
      focus.mockRestore();
    }
  });

  it("saves the background and notification switches", async () => {
    render(<App />);
    await goTo("设置");
    const habits = within(await screen.findByRole("region", { name: "常用设置" }));
    await userEvent.click(await habits.findByRole("switch", { name: "关闭窗口后留在后台" }));
    await waitFor(() => expect(native.invoke).toHaveBeenCalledWith("tray_prefs_set", { prefs: { closeToTray: false, notify: true } }));
    await userEvent.click(habits.getByRole("switch", { name: "系统通知" }));
    await waitFor(() => expect(native.invoke).toHaveBeenCalledWith("tray_prefs_set", { prefs: { closeToTray: false, notify: false } }));
  });
});

describe("assistant detail", () => {
  it("reaches versions and connection tools from the row menu", async () => {
    render(<App />);
    const menu = await openMenu("Claude Code");
    const items = within(menu).getAllByRole("menuitem");
    const order = ["助手详情", "更换模型", "在命令行中打开", "检查连接（免费）", "测试模型回复（按量计费）", "版本与组件", "仅还原 Claude 的设置…"]
      .map(name => items.indexOf(within(menu).getByRole("menuitem", { name })));
    expect(order).toEqual([0, 1, 2, 3, 4, 5, 6]);
    expect(items).toHaveLength(7);
    await userEvent.click(within(menu).getByRole("menuitem", { name: "版本与组件" }));
    const detail = within(await screen.findByRole("region", { name: "助手详情" }));
    expect(detail.getByRole("tab", { name: "版本与组件" })).toHaveAttribute("aria-selected", "true");
    expect(detail.getByText("2.1.347")).toBeVisible();
    await userEvent.click(detail.getByRole("tab", { name: "连接与排障" }));
    await userEvent.click(detail.getByRole("button", { name: "只切换 Claude 的账号" }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "claude", false);
  });
});

describe("review regressions", () => {
  const solidButtons = () => screen.getAllByRole("button").filter(b => b.getAttribute("data-variant") === "primary");

  it("asks for the paying account of the assistant being tested, not the wallet on screen", async () => {
    const state = ok({ catalogs: { codex: { enabled: true, agent:"codex", tier:"balanced", version:1, default_model:"gpt", models:[{id:"gpt"}] } } });
    state.statuses[1].testProof="codex-approval";
    state.statuses[0] = { ...state.statuses[0], workspaceLabel: "个人账户", accountLabel: "a***@example.com" };
    state.statuses[1] = { ...state.statuses[1], workspaceLabel: "研发团队", accountLabel: "b***@example.com",
      tier: "balanced", tiers: [{ name: "balanced", label: "均衡" }] };
    api.state.mockResolvedValue(state);
    render(<App />);
    await pickMenu("Codex", /测试模型回复/);
    const dialog = await screen.findByRole("dialog", { name: "发送一条测试消息？" });
    expect(dialog).toHaveTextContent("付费方 · 研发团队 · b***@example.com");
    expect(dialog).not.toHaveTextContent("付费方 · 个人账户");
    expect(dialog).toHaveTextContent("档位 · 均衡");
  });

  it("refuses a paid test when the assistant's payer is unknown", async () => {
    render(<App />);
    await pickMenu("Codex", /测试模型回复/);
    const dialog = within(await screen.findByRole("dialog", { name: "发送一条测试消息？" }));
    expect(dialog.getByText(/暂时无法确认这个助手由哪个账户付费/)).toBeVisible();
    expect(dialog.getByRole("button", { name: "确认发送并计费" })).toBeDisabled();
  });

  it("invalidates a paid test confirmation when only that assistant's payer changes", async () => {
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    const state = ok({ catalogs: { codex: { enabled: true, agent:"codex", tier:"balanced", version:1, default_model:"gpt", models:[{id:"gpt"}] } } });
    state.statuses[1].testProof="codex-approval";
    state.statuses[1] = { ...state.statuses[1], workspaceLabel: "研发团队", accountLabel: "b***@example.com" };
    api.state.mockResolvedValue(state);
    render(<App />);
    await pickMenu("Codex", /测试模型回复/);
    const send = await screen.findByRole("button", { name: "确认发送并计费" });
    expect(send).toBeEnabled();
    act(() => publish({ ...state, revision: 9, statuses: [state.statuses[0], { ...state.statuses[1], workspaceLabel: "市场团队" }] }));
    expect(send).toBeDisabled();
  });

  it("names both payers when two accounts share a workspace name", async () => {
    const state = ok();
    state.accountLabel = "a***@example.com";
    state.statuses[0] = { ...state.statuses[0], workspaceLabel: "个人工作区", accountLabel: "a***@example.com" };
    state.statuses[1] = { ...state.statuses[1], workspaceLabel: "个人工作区", accountLabel: "b***@example.com" };
    api.state.mockResolvedValue({ ...state, workspace: { kind: "personal", label: "个人工作区" } });
    render(<App />);
    expect(await screen.findByText("个人工作区 · b***@example.com 付费")).toBeVisible();
    expect(screen.getByText("个人工作区 · a***@example.com 付费")).toBeVisible();
    expect(screen.getByText(/当前查看：个人工作区 · a\*\*\*@example.com 余额/)).toBeVisible();
  });

  it("keeps one solid button when one assistant works and the other is not connected yet", async () => {
    const state = ok();
    state.statuses[1] = { agent: "codex", name: "Codex", state: "none", badge: "还没接" };
    api.state.mockResolvedValue(state);
    render(<App />);
    await screen.findByRole("button", { name: "接上 Codex · Codex" });
    expect(solidButtons().map(b => b.textContent)).toEqual(["打开 Claude · Claude Code"]);
  });

  it("re-opens the browser for the assistant the user picked", async () => {
    const fresh = ok({
      authorized: false, balance: undefined, today: undefined, workspace: undefined,
      statuses: [
        { agent: "claude", name: "Claude Code", state: "none", badge: "还没接" },
        { agent: "codex", name: "Codex", state: "none", badge: "还没接" },
      ],
    });
    api.state.mockResolvedValue(fresh);
    api.action.mockResolvedValue(fresh);
    render(<App />);
    const wizard = within(await screen.findByRole("region", { name: "首次使用" }));
    await userEvent.click(wizard.getByRole("checkbox", { name: /Claude/ }));
    await userEvent.click(wizard.getByRole("checkbox", { name: /Codex/ }));
    await userEvent.click(wizard.getByRole("button", { name: "下一步：登录账号" }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "codex", false);
    await userEvent.click(await screen.findByRole("button", { name: "重新打开浏览器" }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "codex", false);
    await userEvent.click(screen.getByRole("button", { name: "返回上一步" }));
    expect(await screen.findByRole("heading", { name: "你想用哪个 AI 助手？" })).toBeVisible();
  });

  it("resumes a paused Windows import only through its confirmation", async () => {
    api.state.mockResolvedValue(ok({ os: "Windows", view: {
      screen: "confirm", agent: "claude", action: "connect", line: "请先从托盘退出 Claude。", button: "已退出，继续导入",
      extra: "还没有更换连接。",
    }}));
    api.action.mockResolvedValue(ok({ os: "Windows", view: { screen: "home", agent: "claude", claudeLaunch: "checking" } }));
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "已退出，继续导入" }));
    expect(api.action).toHaveBeenCalledWith("connect", "claude", true);
    expect(await screen.findByText("正在核对 Claude 是否加载了模型…")).toBeVisible();
    const verifying = await screen.findByRole("button", { name: "正在核对模型… · Claude Code" });
    expect(verifying).toBeDisabled();
    await userEvent.click(verifying);
    expect(api.action).not.toHaveBeenCalledWith("launch-gui", "claude", false);
    expect(screen.queryByText("两个助手都可以直接用")).not.toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "打开 Codex · Codex" })).toBeEnabled();
  });

  it.each(["unknown", "failed"] as const)("offers a local reopen for %s activation without issuing a new key", async (claudeLaunch) => {
    const state = ok({ os: "Windows", view: { screen: "home", agent: "claude", claudeLaunch } });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    const retry = await screen.findByRole("button", { name: "重新打开 Claude · Claude Code" });
    expect(screen.queryByText("两个助手都可以直接用")).not.toBeInTheDocument();
    await userEvent.click(retry);
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "claude", false);
  });

  it("identifies an existing provider instead of asking the user to quit a closed app", async () => {
    const state = ok({ os: "Windows", catalogs: { claude: {
      enabled: true, version: 1, agent: "claude", tier: "balanced", default_model: "claude-sonnet-5-5",
      desktop_model: "claude-sonnet-5-5", gui_model_pending: true, gui_model_issue: "switch", models: [{ id: "claude-sonnet-5-5", desktop_id: "claude-sonnet-5-5" }],
    } } });
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    expect(await screen.findByText("Claude 正在使用其他配置，请确认是否切换")).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "查看并确认 · Claude Code" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "claude", false);
  });

  it("does not let a pending desktop sync start while a tier switch is running", async () => {
    const pendingMenu = {
      enabled: true, version: 1, agent: "claude", tier: "balanced", default_model: "claude-sonnet-5-5",
      desktop_model: "claude-sonnet-5-5", gui_model_pending: true, models: [{ id: "claude-sonnet-5-5", desktop_id: "claude-sonnet-5-5" }],
    };
    const tiers = [{ name: "balanced", label: "均衡" }, { name: "economy", label: "省钱" }];
    const state = ok({ catalogs: { claude: pendingMenu } });
    state.statuses[0] = { ...state.statuses[0], tier: "balanced", tiers };
    api.state.mockResolvedValue(state);
    native.invoke.mockImplementation(async (command: string, args?: { action?: string }) => {
      if (command === "tray_prefs_get") return { ...prefs, available: true };
      if (command === "desktop_action" && args?.action === "switch-tier") return new Promise(() => {});
      return state;
    });
    render(<App />);
    const sync = await screen.findByRole("button", { name: "已退出，同步并打开 · Claude Code" });
    expect(sync).toBeEnabled();
    await userEvent.click(within(screen.getByRole("group", { name: "Claude Code 线路档位" })).getByRole("button", { name: "省钱" }));
    expect(sync).toBeDisabled();
    expect(api.action).not.toHaveBeenCalledWith("launch-gui", "claude", false);
  });

  it("brings the reminder back, and notifies, when a low balance runs out", async () => {
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    api.state.mockResolvedValue(ok({ balance: { text: "余额 ¥2.00", low: true } }));
    const focus = vi.spyOn(document, "hasFocus").mockReturnValue(true);
    try {
      render(<App />);
      await userEvent.click(await screen.findByRole("button", { name: "稍后提醒" }));
      expect(screen.queryByText(/余额偏低/)).toBeNull();
      focus.mockReturnValue(false);
      act(() => publish(ok({ revision: 2, balance: { text: "余额 ¥0.00", low: true, red: true } })));
      expect(await screen.findByText(/余额已用完，充值后才能继续发消息/)).toBeVisible();
      await waitFor(() => expect(native.invoke).toHaveBeenCalledWith("system_notify", { title: "余额已用完", body: expect.stringContaining("充值后才能继续发消息") }));
      // A used-up balance is not something a cheaper tier fixes.
      expect(screen.queryByText(/换成省钱档/)).toBeNull();
    } finally {
      focus.mockRestore();
    }
  });

  it("notifies only about the assistant that newly broke, and not at all when notifications are off", async () => {
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    const focus = vi.spyOn(document, "hasFocus").mockReturnValue(false);
    const broken = (agents: string[]) => {
      const next = ok({ revision: Date.now() });
      next.statuses = next.statuses.map(s => agents.includes(s.agent) ? { ...s, state: "expired", badge: "需要重新接上" } : s);
      return next;
    };
    try {
      render(<App />);
      await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
      await waitFor(() => expect(native.invoke).toHaveBeenCalledWith("tray_prefs_get"));
      act(() => publish(broken(["claude"])));
      act(() => publish(broken(["claude", "codex"])));
      act(() => publish(broken(["claude"])));
      await act(async () => {});
      const titles = native.invoke.mock.calls.filter(([c]) => c === "system_notify").map(([, a]) => (a as { title: string }).title);
      expect(titles).toEqual(["Claude 需要重新登录", "Codex 需要重新登录"]);
    } finally {
      focus.mockRestore();
    }
  });

  it("stays silent in the background when system notifications are switched off", async () => {
    prefs = { closeToTray: true, notify: false };
    let publish!: (next: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return () => {}; });
    const focus = vi.spyOn(document, "hasFocus").mockReturnValue(false);
    try {
      render(<App />);
      await goTo("设置");
      expect(await screen.findByRole("switch", { name: "系统通知" })).toHaveAttribute("aria-checked", "false");
      act(() => publish(ok({ revision: 2, balance: { text: "余额 ¥0.00", low: true, red: true } })));
      await act(async () => {});
      expect(native.invoke).not.toHaveBeenCalledWith("system_notify", expect.anything());
    } finally {
      focus.mockRestore();
    }
  });

  it("brings the window back instead of launching when the tray asks for an assistant that cannot open", async () => {
    const state = ok();
    state.statuses[1] = { ...state.statuses[1], state: "expired", badge: "需要重新接上" };
    api.state.mockResolvedValue(state);
    render(<App />);
    await screen.findByRole("button", { name: "重新登录 · Codex" });
    await waitFor(() => expect(native.listeners.has("tray-launch")).toBe(true));
    await act(async () => native.listeners.get("tray-launch")!({ payload: { agent: "codex" } }));
    expect(api.action).not.toHaveBeenCalledWith("launch-gui", "codex", false);
    await waitFor(() => expect(shown).toHaveBeenCalled());
  });

  it("brings the window back when a tray launch needs a confirmation", async () => {
    api.action.mockResolvedValue(ok({ view: { screen: "confirm", agent: "claude", action: "launch-gui", line: "桌面版将使用 claude-opus-5-5", button: "使用此模型打开" } }));
    render(<App />);
    await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
    await waitFor(() => expect(native.listeners.has("tray-launch")).toBe(true));
    await act(async () => native.listeners.get("tray-launch")!({ payload: { agent: "claude" } }));
    expect(api.action).toHaveBeenCalledWith("launch-gui", "claude", false);
    await waitFor(() => expect(shown).toHaveBeenCalled());
  });
});
