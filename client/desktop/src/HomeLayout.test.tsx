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
    expect(await codex.findByText("连接待确认")).toBeVisible();
    expect(screen.queryByText("恢复助手连接")).toBeNull();
    expect(screen.queryByRole("button", { name: /一键修复|测试对话/ })).toBeNull();
    expect(screen.getByRole("button", { name: "打开桌面版 · Claude Code" })).toBeEnabled();
    await userEvent.click(codex.getByRole("button", { name: "打开桌面版 · Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "codex", false);
    await userEvent.click(codex.getByRole("button", { name: "打开命令行 · Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("launch", "codex", false);
    await userEvent.click(screen.getByRole("button", { name: "刷新余额" }));
    expect(await screen.findByText("余额 ¥33.00")).toBeVisible();
    await userEvent.click(codex.getByRole("button", { name: "更多 · Codex" }));
    expect(codex.getByRole("button", { name: /免费检查连接/ })).toBeEnabled();
  });

  it("does not let an unrelated CLI update block the installed Codex desktop", async () => {
    const saved = fixture({
      statuses: [{ agent: "codex", name: "Codex", state: "offline", badge: "连接待确认", installed: true, configured: true }],
      tools: [tool({ agent: "codex", cliInstall: { status: "running", phase: "install" }, guiInstall: { status: "ready" } })],
      installTasks: [{ agent: "codex", busy: true, line: "CLI · 正在安装" }],
    });
    api.state.mockResolvedValue(saved);
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "打开桌面版 · Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "codex", false);
  });

  it("waits for the desktop installer itself before allowing a local launch", async () => {
    api.state.mockResolvedValue(fixture({
      statuses: [{ agent: "codex", name: "Codex", state: "offline", badge: "连接待确认", installed: true, configured: true }],
      tools: [tool({ agent: "codex", cliInstall: { status: "running" }, guiInstall: { status: "running" } })],
      installTasks: [{ agent: "codex", busy: true, line: "桌面版 · 正在安装" }],
    }));
    render(<App />);
    expect(await screen.findByRole("button", { name: "打开桌面版 · Codex" })).toBeDisabled();
  });

  it("distinguishes a connected account and a written menu from Claude loading it", async () => {
    api.state.mockResolvedValue(fixture({ catalogs: { claude: {
      enabled: true, agent: "claude", version: 1, tier: "balanced", gui_model_synced: true,
      desktop_model: "gpt-6.3-astra", default_model: "claude-opus-5-5", active_model: "claude-opus-5-5",
      models: [{ id: "gpt-6.3-astra", desktop_id: "claude-jieshang-test" }, { id: "claude-opus-5-5" }],
    } } }));
    render(<App />);
    const card = within(await screen.findByRole("article", { name: "Claude Code" }));
    expect(await card.findByText("账户已连接")).toBeVisible();
    expect(card.queryByText("能用了")).toBeNull();
    await userEvent.click(card.getByRole("button", { name: "更多 · Claude Code" }));
    expect(card.getByText("已写入 2 款")).toHaveAttribute("title", expect.stringContaining("本机配置"));
    await userEvent.click(card.getByRole("button", { name: /测试对话/ }));
    const dialog = await screen.findByRole("dialog", { name: "发送一条测试消息？" });
    expect(dialog).toHaveTextContent("命令行模型 · claude-opus-5-5");
    expect(dialog).toHaveTextContent("无法确认 Claude 桌面版是否已加载模型");
    expect(api.action).not.toHaveBeenCalled();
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
    const open = await screen.findByRole("button", { name: "打开桌面版 · Claude Code" });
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
    const panel = within(await screen.findByRole("region", { name: "桌面默认模型" }));
    expect(panel.getByText("本档可用 2 款 · 待同步")).toBeVisible();
    expect(panel.getAllByRole("button")).toHaveLength(1);
    await userEvent.click(panel.getByRole("button", { name: "更换模型" }));
    const dialog = within(await screen.findByRole("dialog", { name: "省钱线路 · 桌面模型" }));
    expect(dialog.getAllByRole("listitem")).toHaveLength(2);
    expect(dialog.getByText("当前默认")).toBeVisible();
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
    expect(dialog).toBeVisible();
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
    expect(within(codex).getByText("当前线路的 GLM 暂不支持 Codex")).toBeVisible();
    expect(within(codex).getByRole("button", { name: "选择替代模型" })).toBeEnabled();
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

  it("requires explicit web authorization for expired credentials and keeps stopped connections stopped", async () => {
    const state = fixture();
    state.statuses[0] = { ...state.statuses[0], state: "stopped", badge: "已停用", configured: true };
    api.state.mockResolvedValue(state);
    api.action.mockResolvedValue(state);
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "查看账户 · Claude Code" }));
    expect(api.action).toHaveBeenLastCalledWith("open-web", "claude", false);
    await userEvent.click(screen.getByRole("button", { name: "重新授权 · Codex" }));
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

  it("keeps the desktop primary with the CLI one click away under More", async () => {
    api.state.mockResolvedValue(fixture());
    render(<App />);
    await screen.findByRole("button", { name: "打开桌面版 · Claude Code" });
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    expect(within(claude).queryByRole("button", { name: "打开命令行 · Claude Code" })).toBeNull();
    await userEvent.click(within(claude).getByRole("button", { name: "更多 · Claude Code" }));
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
    const card = within(await screen.findByRole("article", { name }));
    await userEvent.click(await card.findByRole("button", { name: /登录并安装/ }));
    expect(api.action).toHaveBeenCalledWith("switch-account", agent, false);
    await userEvent.click(await card.findByRole("button", { name: /安装并接上/ }));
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
    await screen.findByRole("button", { name: "登录并安装 · Claude Code" });
    const claude = await screen.findByRole("article", { name: "Claude Code" });
    const codex = screen.getByRole("article", { name: "Codex" });
    expect(within(claude).getByText("推荐先装")).toBeInTheDocument();
    expect(within(codex).queryByText("推荐先装")).not.toBeInTheDocument();
    expect(within(claude).queryByRole("button", { name: /打开桌面版/ })).not.toBeInTheDocument();
    expect(within(claude).queryByRole("button", { name: /检查连接/ })).not.toBeInTheDocument();
    expect(within(claude).getByRole("button", { name: "登录并安装 · Claude Code" })).toHaveClass("primary");
    expect(within(codex).getByRole("button", { name: "登录并安装 · Codex" })).not.toHaveClass("primary");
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
    await userEvent.click(await screen.findByRole("button", { name: "打开桌面版 · Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("launch-gui", "codex", false);
  });

  it("retries failed updates without starting a suite install", async () => {
    api.state.mockResolvedValue({ ...saved(), installTasks: [{ agent: "codex", component: "update", busy: false, line: "桌面版更新失败", error: "请重试" }] });
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "重试更新" }));
    expect(api.action).toHaveBeenLastCalledWith("update-tool", "codex", false);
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
    expect(await screen.findByText(/费用归属 · 团队 B · B/)).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "管理账号" }));
    await userEvent.click(await screen.findByRole("button", { name: /切换 Codex · 团队 B/ }));
    expect(api.action).toHaveBeenLastCalledWith("switch-account", "codex", false);
  });

  it("keeps scoped restore distinct from sign out", async () => {
    api.state.mockResolvedValue(saved());
    api.action.mockResolvedValue(saved());
    render(<App />);
    await userEvent.click(await screen.findByRole("button", { name: "设置" }));
    await userEvent.click(await screen.findByRole("button", { name: "仅还原 Codex" }));
    expect(api.action).toHaveBeenLastCalledWith("restore", "codex", false);
    await userEvent.click(screen.getByRole("button", { name: "退出本机并还原" }));
    expect(api.action).toHaveBeenLastCalledWith("sign-out", undefined, false);
  });
});
