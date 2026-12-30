import { act, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { useClientUpdateCheck } from "./hooks/use-client-update-check";
import { goTo, openDetail, pickMenu } from "./test-ui";
import type { DesktopState } from "./lib/desktop";

const api = vi.hoisted(() => ({
  state: vi.fn(),
  action: vi.fn(),
  subscribe: vi.fn(),
  unlisten: vi.fn(),
  appCheck: vi.fn(),
  appInstall: vi.fn(),
  appCancel: vi.fn(),
  appProgress: vi.fn(),
  switchTier: vi.fn(),
  selectModel: vi.fn(),
  usage: vi.fn(),
  catalog: vi.fn(),
  skills: vi.fn(),
  remoteSkills: vi.fn(),
  setWorkDir: vi.fn(),
}));
vi.mock("./lib/desktop", async (original) => ({
  ...(await original<typeof import("./lib/desktop")>()),
  desktopState: api.state,
  desktopAction: api.action,
  desktopSwitchTier: api.switchTier,
  desktopSelectModel: api.selectModel,
  desktopUsage: api.usage,
  desktopCatalog: api.catalog,
  desktopSkillAction: api.skills,
  desktopSkillsCatalog: api.remoteSkills,
  desktopSetWorkDir: api.setWorkDir,
  onDesktopState: api.subscribe,
  checkAppUpdate: api.appCheck,
  applyAppUpdate: api.appInstall,
  cancelAppUpdate: api.appCancel,
  onAppUpdateProgress: api.appProgress,
}));

const fixture = (): DesktopState => ({
  view: { screen: "home" },
  statuses: [
    { agent: "claude", name: "Claude Code", state: "ok", badge: "能用了", workspaceLabel: "个人工作区", accountLabel: "a***@example.com" },
    { agent: "codex", name: "Codex", state: "none", badge: "还没接" },
  ],
  version: "0.2.0-beta.1",
  os: "Windows",
  authorized: true,
  support: true,
  qq: "12345678",
  balance: { text: "余额 ¥12.30", low: false },
  engineReady: true,
});

beforeEach(() => {
  vi.resetAllMocks();
  api.state.mockResolvedValue(fixture());
  api.subscribe.mockResolvedValue(api.unlisten);
  api.action.mockResolvedValue(fixture());
  api.appCheck.mockResolvedValue({ available: false });
  api.appInstall.mockResolvedValue(undefined);
  api.appCancel.mockResolvedValue(undefined);
  api.appProgress.mockResolvedValue(() => {});
  api.usage.mockResolvedValue(fixture());
  api.catalog.mockResolvedValue(fixture());
  localStorage.clear();
  // Automatic checks have dedicated HomeStability coverage. Their generic
  // fixture response must not replace Usage mid-interaction on slower runners.
  localStorage.setItem("jieshangai:tool-update-check", String(Date.now()));
  localStorage.setItem("jieshangai:client-update-check", String(Date.now()));
});

describe("desktop assistant flow", () => {
  it("loads each Skill catalog once and uses its account when local lists return in reverse order", async () => {
    let release!: (s: DesktopState) => void;
    const state = fixture();
    state.statuses[1] = { ...state.statuses[1], state: "ok", configured: true, accountLabel: "codex***", workspaceLabel: "个人" };
    state.workspace = { kind:"team", teamId:2, label:"团队" };
    api.state.mockResolvedValue(state);
    api.skills.mockImplementation(async (_action, agent) =>
      agent === "claude" ? new Promise<DesktopState>(resolve => { release = resolve; }) : state);
    api.remoteSkills.mockImplementation(async agent => ({ ...state, skillCatalog: {
      agent, accountAgent: agent, categories: [],
      items: [{ id:1, slug:"claude-only", title:"专属技能", tier:"free", supported_agents:["claude"], unlocked:true, has_zip:true },
        {id:2,slug:"premium",title:agent+" 精品",tier:"premium",supported_agents:[],unlocked:false,has_zip:true}],
      entitlement: {authenticated:true,paid_fen:0,threshold_fen:3000,premium_unlocked:false} } }));
    render(<App />);
    await goTo("Skills");
    await screen.findByText("claude 精品");
    await userEvent.click(within(screen.getByRole("group", {name:"选择助手"})).getByRole("button", {name:"Codex"}));
    await screen.findByText("codex 精品");
    await act(async () => { release(state); });
    expect(api.remoteSkills.mock.calls).toEqual([["claude"], ["codex"]]);
    expect(screen.queryByRole("button",{name:"一键安装 · 专属技能"})).toBeNull();
    expect(screen.getByText("不支持 Codex")).toBeVisible();
    await userEvent.click(screen.getByRole("button",{name:"去充值解锁 · codex 精品"}));
    expect(api.action).toHaveBeenCalledWith("recharge","codex",false);
  });
  it("continues a failed local write with its original confirmation instead of a refresh", async () => {
    api.state.mockResolvedValue({ ...fixture(), view: { screen: "error", agent: "codex", action: "resume-write", resumeId: "one-dialog", button: "继续保存设置", line: "设置没能保存" } });
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "继续保存设置" }));
    expect(api.action).toHaveBeenCalledWith("resume-write", "codex", true, undefined, "one-dialog");
    expect(api.action.mock.calls.some(([action]) => ["refresh", "connect", "test-chat"].includes(action))).toBe(false);
  });
  it("reschedules a failed manual check even after a recent success, without duplicating requests", async () => {
    vi.useFakeTimers();
    try {
      const ui = renderHook(useClientUpdateCheck);
      const tick = async (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
      await tick(6000);
      api.appCheck.mockRejectedValueOnce(new Error("offline"));
      const first = ui.result.current.check();
      expect(ui.result.current.check()).toBe(first);
      await expect(first).rejects.toThrow("offline");
      await tick(29 * 60_000);
      expect(api.appCheck).toHaveBeenCalledTimes(1);
      await tick(60_000);
      expect(api.appCheck).toHaveBeenCalledTimes(2);
      expect(api.appInstall).not.toHaveBeenCalled();
      ui.unmount();
    } finally {
      vi.useRealTimers();
    }
  });

  it("retries failed client checks, only records success and keeps checking in the tray", async () => {
    vi.useFakeTimers();
    try {
      localStorage.removeItem("jieshangai:client-update-check");
      api.appCheck.mockRejectedValueOnce(new Error("offline"));
      const ui = render(<App />);
      const tick = async (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
      await tick(5000);
      expect(api.appCheck).toHaveBeenCalledTimes(1);
      expect(localStorage.getItem("jieshangai:client-update-check")).toBeNull();
      ui.unmount();
      const mounted = render(<App />);
      await tick(29 * 60_000);
      expect(api.appCheck).toHaveBeenCalledTimes(1);
      await tick(60_000);
      expect(api.appCheck).toHaveBeenCalledTimes(2);
      expect(Number(localStorage.getItem("jieshangai:client-update-check"))).toBe(Date.now());
      await tick(86_400_000);
      expect(api.appCheck).toHaveBeenCalledTimes(3);
      expect(api.appInstall).not.toHaveBeenCalled();
      mounted.unmount();
      await tick(86_400_000);
      expect(api.appCheck).toHaveBeenCalledTimes(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not recommend a model that the running desktop cannot use even with a recent CLI", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      tools: [{ agent: "claude", guiInstalled: true, guiAvailable: true, runtimeVersion: "2.1.121", cliInstalled: true, cliVersion: "2.1.347" }],
      catalogs: { claude: { enabled: true, tier: "balanced", default_model: "claude-opus-5-5",
        models: [{ id: "claude-opus-5-5" }, { id: "claude-too-new", is_recommended: true, min_runtime_version: "2.1.340" },
          { id: "claude-sonnet-5-5", is_recommended: true }] } },
    });
    render(<App />);
    expect(await screen.findByRole("button", { name: /使用推荐模型/ })).toHaveAccessibleName("使用推荐模型 claude-sonnet-5-5");
    expect(api.selectModel).not.toHaveBeenCalled();
  });
  it("cancels a client update and closes its dialog while downloading", async () => {
    api.appCheck.mockResolvedValue({ available: true, version: "0.2.1" });
    api.appInstall.mockReturnValue(new Promise(() => {}));
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "设置" }));
    await userEvent.click(await screen.findByRole("button", { name: "检查客户端更新" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "下载并更新" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "取消更新并关闭" }));
    expect(api.appCancel).toHaveBeenCalledOnce();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "首页" }));
    expect(screen.getByRole("button", { name: "用命令行打开 · Claude Code" })).toBeEnabled();
  });
  it("installs CLI and desktop together without a component chooser", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      tools: [
        {
          agent: "codex",
          cliInstalled: false,
          guiInstalled: false,
          guiAvailable: true,
        },
      ],
    });
    render(<App />);
    await userEvent.click(
      await screen.findByRole("button", { name: "仅安装 · Codex" }),
    );
    expect(api.action).toHaveBeenCalledWith("install-suite", "codex", false);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("keeps the other assistant available while an installation can be cancelled", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      installTasks: [{ agent: "codex", busy: true, line: "正在下载" }],
    });
    render(<App />);
    expect(
      await screen.findByRole("button", { name: "用命令行打开 · Claude Code" }),
    ).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: "取消安装" }));
    expect(api.action).toHaveBeenCalledWith("cancel-install", "codex");
  });

  it("keeps a foreground action pending when an earlier background request finishes", async () => {
    let checked!: (state: DesktopState) => void;
    let launched!: (state: DesktopState) => void;
    api.action.mockImplementation((action) => new Promise<DesktopState>((resolve) => {
      if (action === "check-updates") checked = resolve;
      if (action === "launch") launched = resolve;
    }));
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "检查更新" }));
    const launch = screen.getByRole("button", { name: "用命令行打开 · Claude Code" });
    await userEvent.click(launch);
    expect(launch).toBeDisabled();
    await act(async () => { checked(fixture()); });
    expect(launch).toBeDisabled();
    await act(async () => { launched(fixture()); });
    expect(launch).toBeEnabled();
  });

  it("closes an error immediately even if returning home is delayed", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      view: {
        screen: "error",
        line: "下载失败",
        button: "重试",
        action: "install-cli",
        agent: "codex",
      },
    });
    api.action.mockReturnValue(new Promise(() => {}));
    render(<App />);
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "关闭" }));
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );
    expect(api.action).not.toHaveBeenCalledWith(
      "install-suite",
      "codex",
      false,
    );
  });

  it("checks client updates before requiring an explicit install click", async () => {
    api.appCheck.mockResolvedValue({
      available: true,
      version: "0.2.1",
      notes: "修复安装",
    });
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "设置" }));
    await userEvent.click(
      await screen.findByRole("button", { name: "检查客户端更新" }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(api.appInstall).not.toHaveBeenCalled();
    await userEvent.click(
      within(dialog).getByRole("button", { name: "下载并更新" }),
    );
    expect(api.appInstall).toHaveBeenCalledWith("0.2.1");
  });
  it("shows two assistants and launches the selected one", async () => {
    render(<App />);
    expect(await screen.findByText("余额 ¥12.30")).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "用命令行打开 · Claude Code" }),
    );
    expect(api.action).toHaveBeenCalledWith("launch", "claude", false);
    expect(screen.queryByText("供应商")).not.toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("requires confirmation before restoring both assistants", async () => {
    api.action.mockImplementation(async (action) =>
      action === "restore"
        ? {
            ...fixture(),
            view: {
              screen: "confirm",
              line: "这会恢复 Claude Code 和 Codex 接上之前的设置。",
              button: "全部恢复",
              action: "restore-confirm",
            },
          }
        : fixture(),
    );
    render(<App />);
    await screen.findByText("余额 ¥12.30");
    await userEvent.click(await screen.findByRole("button", { name: "设置" }));
    await userEvent.click(screen.getByRole("button", { name: "还原两个助手" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText(/Claude Code 和 Codex/),
    ).toBeInTheDocument();
    expect(api.action).not.toHaveBeenCalledWith(
      "restore-confirm",
      undefined,
      true,
    );
    await userEvent.click(
      within(dialog).getByRole("button", { name: "全部恢复" }),
    );
    expect(api.action).toHaveBeenCalledWith("restore-confirm", undefined, true);
  });

  it("shows launch errors without pretending the assistant opened", async () => {
    api.action.mockRejectedValue("没能打开助手，请再试一次或联系客服");
    render(<App />);
    await userEvent.click(
      await screen.findByRole("button", { name: "用命令行打开 · Claude Code" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("没能打开助手");
    expect(screen.queryByText("准备好了")).not.toBeInTheDocument();
  });

  it("disables operations when the native engine stops", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      engineReady: false,
      engineError: "客户端服务已停止，请重新打开。",
    });
    render(<App />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "客户端服务已停止",
    );
    expect(
      screen.getByRole("button", { name: "用命令行打开 · Claude Code" }),
    ).toBeDisabled();
    await userEvent.click(await screen.findByRole("button", { name: "设置" }));
    expect(screen.getByRole("button", { name: "还原两个助手" })).toBeDisabled();
  });

  it("keeps navigation usable during a pending wallet-only refresh", async () => {
    let finish!: (s: ReturnType<typeof fixture>) => void;
    api.action.mockImplementation(async action => action === "balance-refresh" ? new Promise<ReturnType<typeof fixture>>(resolve => { finish=resolve; }) : fixture());
    render(<App />);
    const button = await screen.findByRole("button", { name: "刷新余额" });
    await userEvent.click(button);
    expect(button).toBeDisabled();
    await userEvent.click(screen.getByRole("button",{name:"设置"}));
    expect(screen.getByRole("button",{name:"还原两个助手"})).toBeEnabled();
    expect(screen.queryByText("正在处理，请稍等……")).not.toBeInTheDocument();
    await act(async()=>finish(fixture()));
    expect(api.action.mock.calls.filter(call=>call[0]==="balance-refresh")).toHaveLength(1);
  });

  it("keeps balance unavailability separate from authorization", async () => {
    api.state.mockResolvedValue({ ...fixture(), balance: undefined });
    render(<App />);
    expect(await screen.findByText("余额暂不可用")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "接上 Codex · Codex" }),
    ).toBeEnabled();
  });

  it("cleans up state listeners", async () => {
    const view = render(<App />);
    await screen.findByText("余额 ¥12.30");
    view.unmount();
    await waitFor(() => expect(api.unlisten).toHaveBeenCalledOnce());
  });

  it("keeps newer progress when the startup query arrives late", async () => {
    let publish!: (state: DesktopState) => void;
    let resolveInitial!: (state: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => {
      publish = callback;
      return api.unlisten;
    });
    api.state.mockReturnValue(
      new Promise<DesktopState>((resolve) => {
        resolveInitial = resolve;
      }),
    );
    render(<App />);
    await waitFor(() => expect(api.state).toHaveBeenCalled());
    act(() =>
      publish({
        ...fixture(),
        revision: 2,
        balance: { text: "余额 ¥20.00", low: false },
      }),
    );
    await act(async () => resolveInitial({ ...fixture(), revision: 1 }));
    expect(screen.getByText("余额 ¥20.00")).toBeInTheDocument();
    expect(screen.queryByText("余额 ¥12.30")).not.toBeInTheDocument();
  });

  it("copies support details through the native clipboard", async () => {
    api.action.mockImplementation(async (action) =>
      action === "support"
        ? { ...fixture(), view: { screen: "support" } }
        : fixture(),
    );
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: /账户菜单/ }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "联系客服" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(
      within(dialog).getByRole("button", { name: "复制 QQ 号" }),
    );
    expect(api.action).toHaveBeenCalledWith("copy-qq");
    expect(await screen.findByText("QQ 号已复制")).toBeInTheDocument();
  });

  it("switches a connected assistant's routing tier inline from the card", async () => {
    const tiers = [
      { name: "economy", label: "省钱" },
      { name: "balanced", label: "均衡", recommended: true },
      { name: "stable", label: "稳定" },
    ];
    const withTiers = (tier: string): DesktopState => ({
      ...fixture(),
      statuses: [
        { agent: "claude", name: "Claude Code", state: "ok", badge: "能用了", tier, tiers },
        { agent: "codex", name: "Codex", state: "none", badge: "还没接" },
      ],
    });
    api.state.mockResolvedValue(withTiers("balanced"));
    let finish!: (state: DesktopState) => void;
    api.switchTier.mockReturnValue(new Promise<DesktopState>((resolve) => { finish = resolve; }));
    render(<App />);
    const group = await screen.findByRole("group", { name: "Claude Code 线路档位" });
    expect(within(group).getByRole("button", { name: "均衡" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(within(group).getByRole("button", { name: "省钱" }));
    expect(api.switchTier).toHaveBeenCalledWith("claude", "economy");
    const target = within(group).getByRole("button", { name: "省钱" });
    expect(target).toHaveAttribute("aria-busy", "true");
    expect(await screen.findByText("正在切换到省钱线路…")).toBeVisible();
    expect(target.querySelector("svg")).not.toBeNull();
    expect(screen.queryByText("正在处理，请稍等……")).toBeNull();
    expect(within(group).getByRole("button", { name: "均衡" })).toHaveAttribute("aria-pressed", "true");
    expect(within(group).getByRole("button", { name: "省钱" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "接上 Codex · Codex" })).toBeEnabled();
    await act(async () => finish({
      ...withTiers("economy"),
      view: { screen: "home", agent: "claude", switchStatus: "done", notice: "已将 Claude Code 切到「省钱」线路，下一个任务生效。" },
    }));
    expect(within(group).getByRole("button", { name: "省钱" })).toHaveAttribute("aria-pressed", "true");
    expect(within(screen.getByRole("region", { name: "账户余额" })).getByText("已将 Claude Code 切到「省钱」线路，下一个任务生效。")).toBeVisible();
    expect(screen.queryByRole("button", { name: "关闭提示" })).toBeNull();
  });

  it("never replaces the newer connection's tier or feedback with a late switch reply", async () => {
    const user = userEvent.setup();
    const tiers = [
      { name: "economy", label: "省钱" },
      { name: "balanced", label: "均衡" },
      { name: "stable", label: "稳定" },
    ];
    const snapshot = (connectionEpoch: number, revision: number, tier: string): DesktopState => {
      const base = fixture();
      return { ...base, connectionEpoch, revision, statuses: [{ ...base.statuses[0], tier, tiers }, base.statuses[1]] };
    };
    api.state.mockResolvedValue(snapshot(1, 1, "balanced"));
    let finishPrevious!: (state: DesktopState) => void;
    let finishCurrent!: (state: DesktopState) => void;
    api.switchTier
      .mockImplementationOnce(() => new Promise((resolve) => { finishPrevious = resolve; }))
      .mockImplementationOnce(() => new Promise((resolve) => { finishCurrent = resolve; }));

    render(<App />);
    const group = await screen.findByRole("group", { name: "Claude Code 线路档位" });
    await user.click(within(group).getByRole("button", { name: "省钱" }));
    const [progress] = api.subscribe.mock.calls[0];
    act(() => progress(snapshot(2, 2, "balanced")));
    await user.click(within(group).getByRole("button", { name: "稳定" }));
    expect(api.switchTier.mock.calls).toEqual([["claude", "economy"], ["claude", "stable"]]);

    await act(async () => finishCurrent({
      ...snapshot(2, 3, "stable"),
      view: { screen: "home", agent: "claude", switchStatus: "done", notice: "当前连接已切到稳定线路。" },
    }));
    await act(async () => finishPrevious({
      ...snapshot(1, 4, "economy"),
      view: { screen: "home", agent: "claude", switchStatus: "done", notice: "旧连接已切到省钱线路。" },
    }));
    expect(within(group).getByRole("button", { name: "稳定" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("当前连接已切到稳定线路。")).toBeVisible();
    expect(screen.queryByText("旧连接已切到省钱线路。")).not.toBeInTheDocument();
  });

  it("checks an unconfirmed tier and retries local sync across pages without another tier change", async () => {
    const initial = fixture();
    initial.tools = [{ agent: "claude", cliInstalled: true, guiInstalled: true, guiAvailable: true }];
    initial.statuses[0].tier = "balanced";
    initial.statuses[0].tiers = [{ name: "balanced", label: "均衡" }, { name: "economy", label: "省钱" }];
    const confirmed = { ...initial, statuses: [{ ...initial.statuses[0], tier: "economy" }, initial.statuses[1]] };
    api.state.mockResolvedValue(initial);
    api.switchTier.mockResolvedValue({ ...initial, view: { screen: "home", switchStatus: "check-tier", notice: "暂未确认切换结果。" } });
    api.action.mockImplementation(async (action) => ({
      ...confirmed,
      view: action === "check-tier"
        ? { screen: "home", switchStatus: "sync-catalog", notice: "已确认省钱线路，模型清单暂未同步。" }
        : { screen: "home", switchStatus: "done", notice: "模型清单已同步。" },
    }));
    api.catalog.mockResolvedValue(confirmed);
    render(<App />);
    const group = await screen.findByRole("group", { name: "Claude Code 线路档位" });
    await userEvent.click(within(group).getByRole("button", { name: "省钱" }));
    expect(within(group).queryByRole("button", { pressed: true })).toBeNull();
    expect(screen.getByRole("button", { name: "打开 Claude · Claude Code" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "重新检查" }));
    expect(api.action).toHaveBeenCalledWith("check-tier", "claude");
    expect(within(group).getByRole("button", { name: "省钱" })).toHaveAttribute("aria-pressed", "true");
    await openDetail("Claude Code");
    // The detail shell can mount before the lazy model list and its retry action.
    await screen.findByRole("heading", { name: "本档全部模型" }, { timeout: 4000 });
    await userEvent.click(await screen.findByRole("button", { name: "重试同步" }));
    expect(await screen.findByText("模型清单已同步。")).toBeVisible();
    expect(api.action).toHaveBeenCalledWith("sync-catalog", "claude");
    expect(api.switchTier).toHaveBeenCalledTimes(1);
  });

  it.each(["tier", "model"])("allows a pending Claude desktop write to finish at launch after a %s change", async (change) => {
    const initial = fixture();
    initial.tools = [{ agent: "claude", cliInstalled: true, guiInstalled: true, guiAvailable: true }];
    initial.statuses[0].tier = "balanced";
    initial.statuses[0].tiers = [{ name: "balanced", label: "均衡" }, { name: "economy", label: "省钱" }];
    const menu = {
      enabled: true, version: 1, agent: "claude_code", tier: "balanced",
      default_model: "claude-sonnet-5", models: [{ id: "claude-sonnet-5" }],
    };
    initial.catalogs = { claude: menu };
    const tier = change === "tier" ? "economy" : "balanced";
    const selected = { ...menu, tier, desktop_model: menu.default_model };
    const pending: DesktopState = {
      ...initial, statuses: [{ ...initial.statuses[0], tier }, initial.statuses[1]],
      catalogs: { claude: { ...selected, gui_model_pending: true } },
      view: { screen: "home", agent: "claude", switchStatus: "sync-catalog", notice: "请在打开桌面版时确认配置。" },
    };
    api.state.mockResolvedValue(initial);
    api.switchTier.mockResolvedValue(pending);
    api.selectModel.mockResolvedValue(pending);
    const synced = {
      ...pending, catalogs: { claude: { ...selected, gui_model_synced: true } },
      view: { screen: "home", agent: "claude", noticeTone: "info", notice: "正在检查模型清单。" },
    };
    api.action.mockResolvedValue(synced);
    // Opening the detail page refreshes the catalog; it returns the same synced menu.
    api.catalog.mockResolvedValue({ ...synced, view: { screen: "home" } });
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    await userEvent.click(await screen.findByRole("button", { name: change === "tier" ? "省钱" : /使用推荐模型/ }));
    expect(await card.findByText("请在打开桌面版时确认配置。")).toBeVisible();
    await userEvent.click(card.getByRole("button", { name: "打开 Claude · Claude Code" }));
    expect(api.action).toHaveBeenCalledWith("launch-gui", "claude", false);
    expect(card.queryByText("请在打开桌面版时确认配置。")).toBeNull();
    const detail = within(await openDetail("Claude Code"));
    expect(await detail.findByText("已同步 · 本档 1 款可选")).toBeVisible();
    expect(api.switchTier).toHaveBeenCalledTimes(change === "tier" ? 1 : 0);
  });

  it.each([
    ["check-tier", "重新检查"],
    ["sync-catalog", "重试同步"],
  ] as const)("shows %s recovery on Home after a palette tier switch from Settings", async (operation, label) => {
    const user = userEvent.setup();
    const initial = fixture();
    initial.statuses[0].tier = "balanced";
    initial.statuses[0].tiers = [{ name: "balanced", label: "均衡" }, { name: "economy", label: "省钱" }];
    api.state.mockResolvedValue(initial);
    api.switchTier.mockResolvedValue({ ...initial, view: { screen: "home", switchStatus: operation, notice: "切换仍需确认。" } });
    api.action.mockResolvedValue({ ...initial, view: { screen: "home", switchStatus: "done", notice: "已恢复切换。" } });

    render(<App />);
    await screen.findByText("余额 ¥12.30");
    await user.click(screen.getByRole("button", { name: "设置" }));
    await user.click(screen.getByRole("button", { name: "快捷命令" }));
    await user.type(screen.getByRole("combobox", { name: "搜索命令" }), "claude economy");
    await user.click(screen.getByRole("option", { name: "切换档位 · Claude Code · 省钱" }));

    expect(screen.getByRole("button", { name: "首页" })).toHaveAttribute("aria-current", "page");
    expect(api.switchTier).toHaveBeenCalledWith("claude", "economy");
    await user.click(await screen.findByRole("button", { name: label }));
    expect(api.action).toHaveBeenCalledWith(operation, "claude");
    expect(api.switchTier).toHaveBeenCalledTimes(1);
  });

  function approvedTest(): DesktopState {
    const s=fixture();
    s.statuses[0].testProof="opaque-approval";
    s.catalogs={claude:{agent:"claude",tier:"balanced",version:1,enabled:true,default_model:"claude-sonnet-4-5",models:[{id:"claude-sonnet-4-5"}]}};
    return s;
  }

  it.each(["wallet","same-label","replacement","tier","model"])("invalidates a paid test confirmation on %s change", async change => {
    let publish!: (state: DesktopState) => void;
    api.subscribe.mockImplementationOnce(async callback => { publish = callback; return api.unlisten; });
    api.state.mockResolvedValue(approvedTest());
    render(<App />);
    await pickMenu("Claude Code", /测试模型回复/);
    const send = await screen.findByRole("button", { name: "确认发送并计费" });
    expect(send).toBeEnabled();
    const next=approvedTest();
    if (change==="wallet") next.walletEpoch=77;
    if (change==="same-label") next.statuses[0].testProof="same-label-new-credential";
    if (change==="replacement") next.catalogs!.claude!.needs_replacement=true;
    if (change==="tier") next.catalogs!.claude!.tier="stable";
    if (change==="model") next.catalogs!.claude!.active_model="new";
    act(() => publish(next));
    expect(send).toBeDisabled();
    expect(api.action.mock.calls.some(([action]) => action === "test-chat")).toBe(false);
  });

  it("runs a real test-chat probe from the connected assistant card", async () => {
    api.state.mockResolvedValue(approvedTest());
    api.catalog.mockResolvedValue(approvedTest());
    api.action.mockResolvedValue({
      ...approvedTest(),
      view: { screen: "home", agent: "claude", notice: "对话已通（claude-sonnet-4-5 · 1.1s），打开 Claude Code 就能直接发话。" },
    });
    render(<App />);
    const detail = within(await openDetail("Claude Code", "连接与排障"));
    const btn = detail.getByRole("button", { name: "发送测试消息… · Claude Code" });
    await userEvent.click(btn);
    expect(api.action.mock.calls.some(([action]) => action === "test-chat")).toBe(false);
    const dialog = await screen.findByRole("dialog", { name: "发送一条测试消息？" });
    expect(dialog).toHaveTextContent("按实际用量计费");
    await userEvent.click(within(dialog).getByRole("button", { name: "取消" }));
    expect(api.action.mock.calls.some(([action]) => action === "test-chat")).toBe(false);
    await userEvent.click(btn);
    await userEvent.click(await screen.findByRole("button", { name: "确认发送并计费" }));
    expect(api.action).toHaveBeenCalledWith("test-chat", "claude", true, undefined, "opaque-approval");
    expect(await screen.findByText(/对话已通（claude-sonnet-4-5/)).toBeInTheDocument();
  });

  it("silently refreshes balance when the window regains focus", async () => {
    api.action.mockResolvedValue({
      ...fixture(),
      balance: { text: "余额 ¥88.00", low: false },
    });
    render(<App />);
    await screen.findByText("余额 ¥12.30");
    await act(async () => {
      window.dispatchEvent(new Event("focus"));
    });
    await waitFor(() => expect(api.action).toHaveBeenCalledWith("balance-refresh"));
    expect(await screen.findByText("余额 ¥88.00")).toBeInTheDocument();
  });

  it("shows workspace identity switcher and triggers switch-account", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      accountLabel: "zh***@example.com",
      workspace: { kind: "team", label: "团队 · 研究组", teamId: 7 },
    });
    render(<App />);
    const trigger = await screen.findByRole("button", { name: "账户菜单：团队 · 研究组" });
    expect(trigger).toHaveTextContent("团队 · 研究组");
    await userEvent.click(trigger);
    await waitFor(async () => expect(await screen.findByText("zh***@example.com")).toBeVisible());
    const switchItem = await screen.findByRole("menuitem", { name: "切换账号" });
    await userEvent.click(switchItem);
    expect(api.action).toHaveBeenCalledWith("switch-account", undefined, false);
  });

  it("explains the stored Opus charge including one-hour cache writes", async () => {
    const log = { id: 222, createdAt: 1796135470, model: "claude-opus-4-8", promptTokens: 5211, completionTokens: 207, costCny: "2.02", useTimeMs: 6000,
      billing: {usage_semantic:"anthropic", cache_tokens:0, cache_write_tokens:77779, cache_creation_tokens_1h:77779, cache_creation_tokens_5m:0, display_cny_cache_write:1.9444874} };
    api.usage.mockResolvedValue({...fixture(),usage:{range:"24h",costCny:"2.02",requests:1,tokens:83197,promptTokens:5211,completionTokens:207,heatmap:[],logs:[log]}});
    render(<App />);
    await goTo("用量");
    await userEvent.click(await screen.findByText("缓存写入 ¥1.94", {}, { timeout: 3000 }));
    expect(screen.getByText(/1 小时 77779/)).toBeVisible();
    expect(screen.getAllByText(/¥2.02/).length).toBeGreaterThan(0);
  });

  it("shows progressive today strip when connected and loads Usage & Logs dashboard", async () => {
    const withUsage = (range: "24h" | "7d"): DesktopState => ({
      ...fixture(),
      today: { costCny: "2.40", requests: 4, tokens: 9600 },
      usage: {
        range,
        costCny: range === "7d" ? "15.80" : "2.40",
        requests: range === "7d" ? 21 : 4,
        tokens: range === "7d" ? 64000 : 9600,
        promptTokens: 48000,
        completionTokens: 16000,
        heatmap: [{ date: "2026-11-22", requests: 4, tokens: 9600, costCny: "2.40" }],
        logs: [
          {
            id: 42,
            createdAt: 1795300000,
            model: "claude-sonnet-4-5",
            promptTokens: 800,
            completionTokens: 400,
            costCny: "0.42",
            useTimeMs: 1200,
          },
        ],
      },
    });
    api.state.mockResolvedValue(withUsage("24h"));
    api.usage.mockImplementation(async (r: "24h" | "7d") => withUsage(r));

    render(<App />);
    const wallet = await screen.findByRole("region", { name: "账户余额" });
    expect(within(wallet).getByLabelText("今日用量概览")).toHaveTextContent("¥2.40");
    await userEvent.click(within(wallet).getByRole("button", { name: "花费明细" }));

    expect(api.usage).toHaveBeenCalledWith("24h");
    expect(api.usage).toHaveBeenCalledTimes(1);
    expect(await screen.findByText("claude-sonnet-4-5")).toBeInTheDocument();

    const rangeGroup = screen.getByRole("group", { name: "统计时间范围" });
    await userEvent.click(within(rangeGroup).getByRole("button", { name: "7天" }));
    expect(api.usage).toHaveBeenCalledWith("7d");
    expect(await screen.findByText("¥15.80")).toBeInTheDocument();

    // Failing to switch to 90d must revert to the loaded range (7d) and never label 7d data as 90天.
    api.usage.mockRejectedValueOnce("读取 90 天用量失败");
    await userEvent.click(within(rangeGroup).getByRole("button", { name: "90天" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("读取 90 天用量失败");
    expect(within(rangeGroup).getByRole("button", { name: "7天" })).toHaveAttribute("aria-pressed", "true");
    expect(within(rangeGroup).getByRole("button", { name: "90天" })).toHaveAttribute("aria-pressed", "false");
    expect(api.usage.mock.calls.map(([range]) => range)).toEqual(["24h", "7d", "90d"]);
  });

  it.each([
    ["用量", "usage", "刷新数据"],
    ["模型与价格", "catalog", "刷新清单"],
  ] as const)("keeps a failed first %s load stable until the user retries", async (page, method, retry) => {
    // A second unexpected automatic request stays pending so a regression fails
    // on its call count instead of spinning an unlimited rejected-promise loop.
    api[method].mockRejectedValueOnce("首次读取失败").mockReturnValue(new Promise(() => {}));
    render(<App />);
    if (page === "用量") await goTo("用量");
    else await openDetail("Claude Code");
    expect(await screen.findByRole("alert")).toHaveTextContent("首次读取失败");
    expect(api[method]).toHaveBeenCalledTimes(1);
    api[method].mockResolvedValueOnce(fixture());
    await userEvent.click(await screen.findByRole("button", { name: retry }));
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(api[method]).toHaveBeenCalledTimes(2);
  });

  it.each(["usage", "catalog"] as const)("replaces an in-flight %s read when switching between identically named teams", async (method) => {
    let publish!: (state: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => { publish = callback; return api.unlisten; });
    const wallet = (teamId: number, walletEpoch: number): DesktopState => ({
      ...fixture(), workspace: { kind: "team", label: "研发团队", teamId }, accountLabel: "alice@example.com", walletEpoch,
    });
    const loaded = (state: DesktopState, cost: string): DesktopState => method === "usage"
      ? { ...state, usage: { range: "24h", costCny: cost, requests: 1, tokens: 2, promptTokens: 1, completionTokens: 1, heatmap: [], logs: [] } }
      : { ...state, catalogs: { claude: { enabled: true, version: 1, agent: "claude_code", tier: "balanced", default_model: cost, models: [{ id: cost }] } } };
    let finishOld!: (state: DesktopState) => void;
    api.state.mockResolvedValue(wallet(7, 1));
    api[method].mockReturnValueOnce(new Promise<DesktopState>((resolve) => { finishOld = resolve; }))
      .mockResolvedValueOnce(loaded(wallet(8, 2), "9.50"));
    render(<App />);
    if (method === "usage") await goTo("用量");
    else await openDetail("Claude Code");
    expect(api[method]).toHaveBeenCalledTimes(1);
    act(() => publish(wallet(8, 2)));
    await waitFor(() => expect(api[method]).toHaveBeenCalledTimes(2));
    expect(await screen.findAllByText(method === "usage" ? "¥9.50" : "9.50")).not.toHaveLength(0);
    await act(async () => finishOld(loaded(wallet(7, 1), "1.20")));
    expect(screen.queryByText(method === "usage" ? "¥1.20" : "1.20")).not.toBeInTheDocument();
    expect(api[method]).toHaveBeenCalledTimes(2);
  });

  it("loads authorized 6-brand models on the Models page", async () => {
    api.catalog.mockResolvedValue({
      ...fixture(),
      catalogs: {
        claude: {
          enabled: true,
          version: 3,
          agent: "claude_code",
          tier: "balanced",
          default_model: "claude-sonnet-4-5",
          models: [
            { id: "claude-sonnet-4-5", display_name: "Claude Sonnet 4.5", vendor: "Anthropic", context_window: 200000 },
            { id: "deepseek-r1", display_name: "DeepSeek R1", vendor: "DeepSeek", context_window: 128000 },
          ],
        },
      },
    });

    render(<App />);
    await openDetail("Claude Code");
    expect(api.catalog).toHaveBeenCalledWith("claude");
    const list = within(await screen.findByRole("region", { name: "本档全部模型" }));
    expect(await list.findByText("Claude Sonnet 4.5")).toBeInTheDocument();
    expect(list.getByText("DeepSeek R1")).toBeInTheDocument();
    expect(list.getByText("命令行默认")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "比较各档价格" }));
    expect(api.action).toHaveBeenCalledWith("open-pricing", undefined, false);
    expect(api.switchTier).not.toHaveBeenCalled();
  });

  it("shows low-balance banner, working directory selector, starter prompt copy, and diagnostic export", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      balance: { text: "余额 ¥1.20", low: true },
      workDir: "/Users/alice/Desktop/接上AI工作区",
      recentDirs: ["/Users/alice/Desktop/接上AI工作区", "/Users/alice/Documents/论文草稿"],
    });
    api.action.mockImplementation(async () => ({
      ...fixture(),
      balance: { text: "余额 ¥1.20", low: true },
      workDir: "/Users/alice/Desktop/接上AI工作区",
    }));

    render(<App />);
    expect(await screen.findByText(/还剩 ¥1\.20/)).toBeInTheDocument();

    // The first-message tip lives in Settings once the first connection is behind us.
    await goTo("设置");
    await userEvent.click(screen.getByRole("button", { name: "复制一个例子" }));
    expect(api.action).toHaveBeenCalledWith("copy-first-prompt");

    const workDirCard = screen.getByRole("region", { name: "高级设置" });
    expect(workDirCard).toHaveTextContent("接上AI工作区");
    await userEvent.click(within(workDirCard).getByRole("button", { name: "选择文件夹" }));
    expect(api.action).toHaveBeenCalledWith("pick-work-dir", undefined, false);
    await userEvent.click(await screen.findByRole("button", { name: "复制问题报告" }));
    expect(api.action).toHaveBeenCalledWith("copy-report");
  });

  it("separates a previous gateway failure from the current local state without making a request", async () => {
    api.state.mockResolvedValue({ ...fixture(),
      gatewayChecks: [
        { endpoint: "/v1/responses", outcome: "HTTP 503", elapsedMs: 800, attempts: 1, at: "2026-12-01T10:00:00Z" },
        { endpoint: "/api/install/balance", outcome: "HTTP 200", elapsedMs: 500, attempts: 2, at: "2026-12-01T10:00:00Z" },
        { endpoint: "/v1/messages?key=PRIVATE", outcome: "HTTP 401", elapsedMs: 1, attempts: 1, at: "2026-12-01T10:00:00Z" },
      ],
    });
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "设置" }));
    const region = within(await screen.findByRole("region", { name: "诊断与排障" }));
    await userEvent.click(region.getByRole("button", { name: "查看详细诊断" }));
    const events = region.getByRole("list", { name: "上次请求未成功的项目" });
    expect(events).toHaveTextContent(/Codex 测试对话.*HTTP 503.*网关或上游.*800 ms/);
    expect(events).not.toHaveTextContent(/余额|安装失败/);
    expect(region.queryByRole("list", { name: "建议操作" })).toBeNull();
    expect(region.getByRole("button", { name: "收起详细诊断" }).closest("[role=region]")).not.toHaveTextContent("PRIVATE");
    expect(api.action).not.toHaveBeenCalled();
  });

  it("spots a failed Windows update even with a connected account and keeps diagnosis local", async () => {
    const base = fixture();
    api.state.mockResolvedValue({
      ...base, statuses: base.statuses.map(s => ({ ...s, state: "ok", configured: true })),
      tools: [{
        agent: "codex", cliInstalled: true, cliVersion: "0.178.0", guiAvailable: true,
        guiInstalled: true, guiVersion: "26.1209.5187.0", latestGui: "26.1215.5372.0",
        guiInstall: { status: "failed", operation: "update", targetVersion: "26.1215.5372.0",
          failure: { code: "permission", nativeCode: "0X80073CF6", appxAliasDenied: true, message: "PRIVATE" } },
      }],
    });
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "设置" }));
    const region = within(await screen.findByRole("region", { name: "诊断与排障" }));
    expect(region.queryByText(/未发现异常/)).toBeNull();
    expect(region.getByText(/1 项需要处理/)).toBeVisible();
    await userEvent.click(region.getByRole("button", { name: "查看详细诊断" }));
    const guidance = region.getByRole("list", { name: "建议操作" });
    expect(guidance).toHaveTextContent(/Codex.*启动别名.*权限/);
    expect(guidance).toHaveTextContent(/先尝试打开原版本/);
    expect(guidance).not.toHaveTextContent(/PRIVATE|重新安装/);
    expect(api.action).not.toHaveBeenCalled();
  });

  it("previews and copies the same structured, redacted JSON diagnostics while retaining the native copy action", async () => {
    const user = userEvent.setup();
    const base = fixture();
    const installerLog = JSON.stringify({
      at: "2026-11-02T10:00:00Z", agent: "claude", component: "cli", stage: "npm", source: "official",
      result: "failed at C:\\Users\\secret-user", output: "Cookie: session=private-session-value\nAuthorization: Bearer bare-api-key-value",
    });
    api.state.mockResolvedValue({
      ...base,
      statuses: [{ ...base.statuses[0], configured: true }, { ...base.statuses[1], configured: false }],
      tools: [
        {
          agent: "claude", cliInstalled: true, cliVersion: "2.1.234", guiInstalled: true, guiVersion: "1.2.3",
          guiAvailable: true, workspace: { state: "restart", detail: "password=workspace-password" },
        },
        { agent: "codex", cliInstalled: false, guiInstalled: false, guiAvailable: true, inspected: false },
      ],
      accountLabel: "private-account@example.com",
      workspace: { kind: "team", label: "private-team", teamId: 123456 },
      workDir: "/Users/secret-user/Documents/private-research",
      recentDirs: ["C:\\Users\\secret-user\\private-research"],
      toolUpdates: { checking: false, error: "token=update-token", checkedAt: "2026-11-02T10:00:00Z" },
      report: [
        "上次检查：没装上",
        "出错原因：没能自动装上助手",
        "Set-Cookie: session=private-session-value",
        "api_key=bare-api-key-value",
        "https://example.invalid/?token=query-token",
        JSON.stringify({ log: installerLog }, null, 2),
      ].join("\n"),
    });
    const writeText = vi.spyOn(navigator.clipboard, "writeText");
    render(<App />);
    await screen.findByText("余额 ¥12.30");
    await user.click(screen.getByRole("button", { name: "设置" }));
    expect(await screen.findByText(/未发现异常|项需要处理/)).toBeVisible();
    await user.click(screen.getByRole("button", { name: "查看详细诊断" }));
    const health = screen.getByRole("region", { name: "系统健康" });
    for (const value of ["0.2.0-beta.1", "Windows", "已连接", "已安装 · 2.1.234", "已安装 · 1.2.3", "已配置",
      "未配置", "等待系统重启", "使用自定义目录", "团队工作区", "检查失败"]) {
      expect(within(health).getByText(value)).toBeVisible();
    }
    expect(screen.getByText(/按 ⌘K \/ Ctrl\+K 打开命令面板/)).toBeVisible();
    await user.click(screen.getByText("预览脱敏诊断数据"));
    const preview = screen.getByText(/"schemaVersion": 1/);
    expect(preview).toBeVisible();

    await user.click(screen.getByRole("button", { name: "导出 JSON 诊断包" }));
    expect(await screen.findByText("已复制 JSON 诊断包")).toBeVisible();
    expect(writeText).toHaveBeenCalledOnce();
    const json = writeText.mock.calls[0][0];
    expect(json).toBe(preview.textContent);
    expect(JSON.parse(json)).toMatchObject({
      schemaVersion: 1, engine: "ready", workspace: "team", workDir: "custom",
      report: {
        lastCheck: "没装上",
        failure: "没能自动装上助手",
        installerEvents: [{ agent: "claude", component: "cli", stage: "npm", source: "official", result: "failed" }],
      },
    });
    for (const secret of ["secret-user", "private-research", "private-account", "private-team", "123456",
      "private-session-value", "bare-api-key-value", "workspace-password", "update-token", "query-token"]) {
      expect(screen.getByRole("region", { name: "诊断与排障" })).not.toHaveTextContent(secret);
      expect(json).not.toContain(secret);
    }
    expect(api.action).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "复制问题报告" }));
    expect(api.action).toHaveBeenCalledWith("copy-report");
    writeText.mockRestore();
  });

  it("downloads the JSON bundle when clipboard access fails", async () => {
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("clipboard unavailable"));
    const createObjectURL = vi.fn<(blob: Blob) => string>(() => "blob:diagnostics");
    vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL, revokeObjectURL: vi.fn() }));
    let filename: string | undefined;
    const download = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      filename = this.download;
    });
    try {
      render(<App />);
      await screen.findByText("余额 ¥12.30");
      await user.click(screen.getByRole("button", { name: "设置" }));
      await user.click(screen.getByRole("button", { name: "查看详细诊断" }));
      await user.click(screen.getByRole("button", { name: "导出 JSON 诊断包" }));

      expect(await screen.findByText("已开始下载 JSON 诊断包")).toBeVisible();
      expect(filename).toBe("jieshangai-diagnostics.json");
      expect(createObjectURL.mock.calls[0][0]).toBeInstanceOf(Blob);
      expect(createObjectURL.mock.calls[0][0].type).toBe("application/json");
      expect(api.action).not.toHaveBeenCalled();
    } finally {
      writeText.mockRestore();
      download.mockRestore();
      vi.unstubAllGlobals();
    }
  });

  it.each(["clipboard", "manual fallback"])("offers only the structured redacted palette diagnostics through %s", async (destination) => {
    const user = userEvent.setup();
    api.state.mockResolvedValue({
      ...fixture(),
      accountLabel: "private-account@example.invalid",
      workDir: "/Users/private-directory/project",
      report: "上次检查：能用了\nAuthorization: Bearer private-report-secret",
    });
    const writeText = vi.spyOn(navigator.clipboard, "writeText");
    if (destination === "manual fallback") writeText.mockRejectedValue(new Error("clipboard unavailable"));
    try {
      render(<App />);
      await screen.findByText("余额 ¥12.30");
      await user.click(screen.getByRole("button", { name: "快捷命令" }));
      await user.type(screen.getByRole("combobox", { name: "搜索命令" }), "copy diagnostic");
      await user.click(screen.getByRole("option", { name: "复制诊断信息" }));

      expect(writeText).toHaveBeenCalledTimes(1);
      const json = writeText.mock.calls[0][0];
      expect(JSON.parse(json)).toMatchObject({ schemaVersion: 1, workDir: "custom", report: { lastCheck: "能用了" } });
      expect(json).not.toMatch(/private-account|private-directory|private-report-secret/);
      expect(api.action).not.toHaveBeenCalled();
      if (destination === "manual fallback") {
        const fallback = within(await screen.findByRole("dialog", { name: "脱敏诊断信息" })).getByRole("textbox", { name: "脱敏诊断 JSON" });
        expect(fallback).toHaveAttribute("readonly");
        expect(fallback).toHaveValue(json);
      } else {
        expect(await screen.findByText("已复制脱敏诊断信息")).toBeVisible();
      }
    } finally {
      writeText.mockRestore();
    }
  });

  it("keeps CLI launch usable while GUI is downloading in the background", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      tools: [
        { agent: "claude", cliInstalled: true, guiInstalled: false, guiAvailable: true, inspected: true, guiInspected: true },
      ],
      installTasks: [{ agent: "claude", busy: true, line: "桌面版 · 正在下载：120.0 / 402.0 MB（30%）" }],
    });
    render(<App />);
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const launchBtn = within(claude).getByRole("button", { name: "用命令行打开 · Claude Code" });
    expect(launchBtn).toBeEnabled();
    await userEvent.click(launchBtn);
    expect(api.action).toHaveBeenCalledWith("launch", "claude", false);
  });

  it("auto-reloads usage when the active wallet switches while on the Usage page and keeps heatmap to one tab stop", async () => {
    let publish!: (state: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => {
      publish = callback;
      return api.unlisten;
    });
    const personalState: DesktopState = {
      ...fixture(),
      revision: 1,
      workspace: { kind: "personal", label: "个人工作区" },
      accountLabel: "alice@example.com",
    };
    const personalUsageState: DesktopState = {
      ...personalState,
      revision: 2,
      usage: {
        range: "24h",
        costCny: "1.20",
        requests: 2,
        tokens: 500,
        promptTokens: 300,
        completionTokens: 200,
        heatmap: [
          { date: "2026-11-22", requests: 1, tokens: 200, costCny: "0.40" },
          { date: "2026-11-23", requests: 1, tokens: 300, costCny: "0.80" },
        ],
        logs: [],
      },
    };
    const teamUsageState: DesktopState = {
      ...fixture(),
      revision: 4,
      workspace: { kind: "team", label: "研发团队", teamId: 7 },
      accountLabel: "alice@example.com",
      usage: {
        range: "24h",
        costCny: "9.50",
        requests: 5,
        tokens: 1200,
        promptTokens: 800,
        completionTokens: 400,
        heatmap: [
          { date: "2026-11-22", requests: 2, tokens: 400, costCny: "3.00" },
          { date: "2026-11-23", requests: 3, tokens: 800, costCny: "6.50" },
        ],
        logs: [],
      },
    };
    api.state.mockResolvedValue(personalState);
    api.usage.mockResolvedValueOnce(personalUsageState).mockResolvedValueOnce(teamUsageState);

    render(<App />);
    await goTo("用量");
    expect(await screen.findByText("¥1.20")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /查看更多分析/ }));

    // Verify heatmap uses roving tabIndex: exactly 1 tabIndex=0 cell across the entire grid
    const grid = screen.getByRole("grid", { name: "近 365 天活跃度日历，使用方向键浏览日期" });
    const tabbableCells = grid.querySelectorAll("[tabindex='0']");
    expect(tabbableCells.length).toBe(1);

    // Simulate backend wallet switch pushing usage=undefined with new workspace
    act(() => {
      publish({
        ...fixture(),
        revision: 3,
        workspace: { kind: "team", label: "研发团队", teamId: 7 },
        accountLabel: "alice@example.com",
        usage: undefined,
      });
    });

    await waitFor(() => expect(api.usage).toHaveBeenCalledTimes(2));
    expect(await screen.findByText("¥9.50")).toBeInTheDocument();
  });

  it("exposes 恢复默认 for custom workDir even when recentDirs is empty", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      workDir: "/Users/alice/Projects/thesis",
      recentDirs: [],
    });
    api.setWorkDir.mockResolvedValue({
      ...fixture(),
      workDir: "/Users/alice/Desktop/接上AI工作区",
      recentDirs: [],
      view: { screen: "home", notice: "已恢复默认工作区" },
    });
    render(<App />);
    await goTo("设置");
    const workDirCard = await screen.findByRole("region", { name: "高级设置" });
    const resetBtn = within(workDirCard).getByRole("button", { name: "恢复默认" });
    await userEvent.click(resetBtn);
    expect(api.setWorkDir).toHaveBeenCalledWith("");
  });

  it("shows prominent update banner, sidebar version badge, and dialog when an update is found", async () => {
    api.appCheck.mockResolvedValue({
      available: true,
      version: "0.2.0-beta.12",
      notes: "新增官方 Skill 广场一键安装",
    });
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "检查更新" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("更新至 0.2.0-beta.12")).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "关闭" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    // No banner on Home: the settings gear carries a dot, and Settings opens the dialog again.
    expect(screen.queryByText(/接上AI 有新版本/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "设置（有更新）" }));
    expect(screen.getByText(/可更新到 0.2.0-beta.12。新增官方 Skill 广场一键安装/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "接上AI有更新 0.2.0-beta.12" }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
  });

  it("offers a compatible desktop recommendation only on explicit confirmation for the current tier", async () => {
    const claude = {
      enabled: true, version: 1, agent: "claude_code", tier: "stable", default_model: "cli-only",
      models: [
        { id: "cli-only", desktop_id: "", is_recommended: true },
        { id: "hidden", desktop_id: "claude-other", visibility: "hide", is_recommended: true },
        { id: "claude-sonnet-5-5", display_name: "Claude Sonnet 5.5", is_recommended: true, input_cny: 3 },
      ],
    };
    const state = { ...fixture(), catalogs: { claude } };
    api.state.mockResolvedValue(state);
    api.selectModel.mockResolvedValue({ ...state, catalogs: { claude: { ...claude, desktop_model: "claude-sonnet-5-5" } } });
    render(<App />);
    const accept = await screen.findByRole("button", { name: "使用推荐模型 Claude Sonnet 5.5" });
    expect(screen.getByText(/输入 ¥3/)).toBeVisible();
    expect(api.selectModel).not.toHaveBeenCalled();
    await userEvent.click(accept);
    expect(api.selectModel).toHaveBeenCalledTimes(1);
    expect(api.selectModel).toHaveBeenCalledWith("claude", { mode: "desktop", model: "claude-sonnet-5-5", tier: "stable" });
    await waitFor(() => expect(screen.queryByRole("button", { name: /使用推荐模型/ })).toBeNull());
  });

  it("switches Claude between native and CN mode on home card and sets default model on Models page", async () => {
    const initialCatalog = {
      enabled: true,
      source: "curated",
      version: 1,
      agent: "claude_code",
      tier: "stable",
      desktop_model: "claude-sonnet-5-5",
      default_model: "claude-sonnet-5-5",
      active_model: "claude-sonnet-5-5",
      claude_mode: "native",
      cn_alternatives: [
        { id: "deepseek-v3.2", display_name: "DeepSeek V3.2", vendor: "DeepSeek", is_cn_alternative: true },
        { id: "glm-5.3", display_name: "GLM 5.3", vendor: "Zhipu", is_cn_alternative: true },
      ],
      models: [
        { id: "claude-sonnet-5-5", display_name: "Claude Sonnet 5.5", vendor: "Anthropic", is_latest: true, role_label: "日常主力" },
        { id: "deepseek-v3.2", display_name: "DeepSeek V3.2", vendor: "DeepSeek", desktop_id: "claude-jieshang-ds", is_cn_alternative: true, role_label: "国模省钱" },
        { id: "glm-5.3", display_name: "GLM 5.3", vendor: "Zhipu", is_cn_alternative: true, role_label: "国模省钱" },
      ],
    };
    const withCatalog: DesktopState = {
      ...fixture(),
      catalogs: { claude: initialCatalog },
    };
    const afterCn: DesktopState = {
      ...withCatalog,
      view: { screen: "home", agent: "claude", notice: "已将 Claude Code 默认模型切换为 国产省钱平替（deepseek-v3.2），新开的会话立即生效。" },
      catalogs: { claude: { ...initialCatalog, active_model: "deepseek-v3.2", claude_mode: "cn", gui_model_pending: true } },
    };
    api.state.mockResolvedValue(withCatalog);
    api.catalog.mockResolvedValue(withCatalog);
    api.selectModel.mockRejectedValueOnce("暂时读不到当前线路的模型列表").mockResolvedValue(afterCn);

    render(<App />);
    const claudeCard = within(await openDetail("Claude Code"));
    const mode = within(claudeCard.getByRole("group", { name: "Claude Code 模型模式" }));
    await userEvent.click(mode.getByRole("button", { name: "国产省钱" }));
    expect((await screen.findAllByText("暂时读不到当前线路的模型列表"))[0]).toBeVisible();
    expect(mode.getByRole("button", { name: "原版 Claude" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(claudeCard.getAllByRole("button", { name: "重试" })[0]);
    expect(api.selectModel).toHaveBeenCalledWith("claude", { mode: "cn", model: "deepseek-v3.2" });

    expect(await claudeCard.findByRole("button", { name: "已退出，同步并打开" })).toBeEnabled();

    // The CN switcher in the detail page lets the user pick glm-5.3 directly
    await userEvent.click(claudeCard.getByRole("button", { name: "GLM 5.3" }));
    expect(api.selectModel).toHaveBeenLastCalledWith("claude", { mode: "cn", model: "glm-5.3" });

    // The full model list sits on the same page: 当前线路 · 优选 (not 稳定线路) and 设为默认 works
    expect(await screen.findByText("当前档位 · 优选")).toBeInTheDocument();
    expect(screen.queryByText("稳定线路")).toBeNull();
    const setDefaultBtns = screen.getAllByRole("button", { name: "设为命令行默认" });
    await userEvent.click(setDefaultBtns[0]);
    expect(api.selectModel).toHaveBeenLastCalledWith("claude", { model: "claude-sonnet-5-5", mode: undefined });

    expect(screen.getByText("桌面默认")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "将 DeepSeek V3.2 设为桌面默认" }));
    expect(api.selectModel).toHaveBeenLastCalledWith("claude", { model: "deepseek-v3.2", mode: "desktop", tier: "stable" });
  });

  it("resets ModelsPage filters across assistant/catalog changes and shows empty search recovery", async () => {
    let publish!: (state: DesktopState) => void;
    api.subscribe.mockImplementation(async (callback) => {
      publish = callback;
      return api.unlisten;
    });
    const bothConnected: DesktopState = {
      ...fixture(),
      revision: 1,
      statuses: [
        {
          agent: "claude",
          name: "Claude Code",
          state: "ok",
          badge: "能用了",
          tier: "balanced",
          tiers: [
            { name: "economy", label: "省钱" },
            { name: "balanced", label: "均衡", recommended: true },
            { name: "stable", label: "优选" },
          ],
        },
        {
          agent: "codex",
          name: "Codex",
          state: "ok",
          badge: "能用了",
          tier: "balanced",
          tiers: [
            { name: "economy", label: "省钱" },
            { name: "balanced", label: "均衡", recommended: true },
          ],
        },
      ],
      catalogs: {
        claude: {
          enabled: true,
          version: 1,
          agent: "claude_code",
          tier: "balanced",
          default_model: "claude-sonnet-4-5",
          models: [
            { id: "claude-sonnet-4-5", display_name: "Claude Sonnet 4.5", vendor: "Anthropic" },
            { id: "deepseek-v3.2", display_name: "DeepSeek V3.2", vendor: "DeepSeek", is_cn_alternative: true },
          ],
        },
        codex: {
          enabled: true,
          version: 1,
          agent: "codex",
          tier: "balanced",
          default_model: "gpt-5.4",
          models: [{ id: "gpt-5.4", display_name: "GPT 5.4", vendor: "OpenAI" }],
        },
      },
    };
    api.state.mockResolvedValue(bothConnected);
    api.catalog.mockResolvedValue(bothConnected);

    render(<App />);
    // Home shows an explicit per-assistant billing disclosure next to the tier selectors
    expect(await screen.findByText(/每个助手单独设置，只影响这个助手之后的花费/)).toBeInTheDocument();

    await openDetail("Claude Code");
    expect(await screen.findByText("当前档位 · 均衡")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "切换线路查看模型" })).toBeNull();
    expect(screen.getByRole("group", { name: "Claude Code 切换计费线路" })).toBeInTheDocument();
    expect(screen.getByText(/后续请求直接按新档位计费/)).toBeInTheDocument();

    const modelTierGroup = screen.getByRole("group", { name: "Claude Code 切换计费线路" });
    expect(within(modelTierGroup).getByRole("button", { name: "均衡" })).toHaveAttribute("aria-pressed", "true");
    const models = () => within(screen.getByRole("region", { name: "本档全部模型" }));

    // 1. Select CN filter on Claude -> switch to Codex -> GPT 5.4 immediately visible
    await userEvent.click(screen.getByRole("button", { name: "国产省钱平替" }));
    expect(models().queryByText("Claude Sonnet 4.5")).toBeNull();
    expect(models().getByText("DeepSeek V3.2")).toBeInTheDocument();

    const agentSwitcher = screen.getByRole("group", { name: "选择助手" });
    await userEvent.click(within(agentSwitcher).getByRole("button", { name: "Codex" }));
    expect(await models().findByText("GPT 5.4")).toBeInTheDocument();

    // 2. Search with no match -> shows 没有匹配的模型 + 清除筛选
    const search = screen.getByRole("searchbox", { name: "搜索可用模型" });
    await userEvent.type(search, "no-such-model-xyz");
    expect(screen.getByText("没有匹配的模型")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "清除筛选" }));
    expect(models().getByText("GPT 5.4")).toBeInTheDocument();

    // 3. Switch back to Claude, select CN filter, then catalog updates to a tier with NO CN models -> auto-falls back to all models
    await userEvent.click(within(agentSwitcher).getByRole("button", { name: "Claude" }));
    await userEvent.click(await screen.findByRole("button", { name: "国产省钱平替" }));
    expect(models().queryByText("Claude Sonnet 4.5")).toBeNull();

    act(() => {
      publish({
        ...bothConnected,
        revision: 2,
        catalogs: {
          ...bothConnected.catalogs,
          claude: {
            enabled: true,
            version: 2,
            agent: "claude_code",
            tier: "stable",
            default_model: "claude-sonnet-4-5",
            models: [{ id: "claude-sonnet-4-5", display_name: "Claude Sonnet 4.5", vendor: "Anthropic" }],
          },
        },
      });
    });
    expect(await models().findByText("Claude Sonnet 4.5")).toBeInTheDocument();
    expect(api.switchTier).not.toHaveBeenCalled();
  });

  it("shows locked tier and reason on home card and retains Node fallback notice in InstallSteps", async () => {
    api.state.mockResolvedValue({
      ...fixture(),
      statuses: [
        {
          agent: "claude",
          name: "Claude Code",
          state: "ok",
          badge: "能用了",
          tier: "balanced",
          tierLocked: true,
          tierLockReason: "团队已锁定默认线路，如需调整请联系管理员。",
          tiers: [{ name: "balanced", label: "均衡", recommended: true }],
        },
        { agent: "codex", name: "Codex", state: "nocli", badge: "还没安装" },
      ],
      tools: [
        {
          agent: "codex",
          cliInstalled: false,
          guiInstalled: false,
          guiAvailable: true,
          inspected: true,
          guiInspected: true,
          cliInstall: {
            status: "running",
            source: "official",
            phase: "download",
            notice: "国内镜像暂不可用，正在从 Node.js 官方源继续下载",
            message: "正在下载：10.0 / 30.0 MB（33%） · 2.0 MB/s",
          },
        },
      ],
      installTasks: [{ agent: "codex", busy: true, line: "CLI · 正在下载：10.0 / 30.0 MB（33%） · 2.0 MB/s" }],
    });

    render(<App />);
    const wallet = await screen.findByRole("region", { name: "账户余额" });
    expect(within(wallet).getByText("当前档位 · 均衡")).toBeInTheDocument();
    expect(within(wallet).getByText("团队已锁定")).toBeInTheDocument();
    expect(within(wallet).getByText("团队已锁定默认线路，如需调整请联系管理员。")).toBeInTheDocument();
    expect(within(wallet).queryByRole("group", { name: "Claude Code 线路档位" })).toBeNull();
    // A locked tier is not an outage: Claude stays launchable.
    expect(within(screen.getByRole("article", { name: "Claude Code" })).getByText(/^可以使用/)).toBeInTheDocument();

    const codexCard = screen.getByRole("article", { name: "Codex" });
    expect(within(codexCard).getByText("来源：官方安装包")).toBeInTheDocument();
    expect(within(codexCard).getByText("国内镜像暂不可用，正在从 Node.js 官方源继续下载")).toBeInTheDocument();
    expect(within(codexCard).getAllByText(/10\.0 \/ 30\.0 MB/).length).toBeGreaterThan(0);
  });
});
