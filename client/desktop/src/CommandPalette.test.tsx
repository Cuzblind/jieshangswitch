import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { CommandPalette } from "./components/CommandPalette";
import { buildCommands } from "./lib/command-palette";
import type { DesktopState } from "./lib/desktop";

const native = vi.hoisted(() => ({ invoke: vi.fn(), listen: vi.fn() }));
vi.mock("@tauri-apps/api/core", () => ({ invoke: native.invoke }));
vi.mock("@tauri-apps/api/event", () => ({ listen: native.listen }));

function snapshot(): DesktopState {
  return {
    view: { screen: "home" },
    statuses: [
      {
        agent: "claude", name: "Claude Code", state: "ok", badge: "能用了", installed: true, configured: true,
        tier: "balanced", tiers: [{ name: "balanced", label: "均衡" }, { name: "economy", label: "省钱" }],
      },
      { agent: "codex", name: "Codex", state: "none", badge: "还没接", installed: true, configured: false },
    ],
    tools: [
      { agent: "claude", cliInstalled: true, guiInstalled: true, guiAvailable: true },
      { agent: "codex", cliInstalled: true, guiInstalled: true, guiAvailable: true },
    ],
    version: "0.2.0-beta.20",
    os: "Windows",
    authorized: true,
    support: false,
    engineReady: true,
    balance: { text: "余额 ¥12.30", low: false },
    workDir: "C:\\Work\\current",
    recentDirs: ["C:\\Work\\current", "C:\\Work\\research"],
  };
}

beforeEach(() => {
  vi.resetAllMocks();
  localStorage.clear();
  localStorage.setItem("jieshangai:tool-update-check", String(Date.now()));
  localStorage.setItem("jieshangai:client-update-check", String(Date.now()));
  native.listen.mockResolvedValue(vi.fn());
  native.invoke.mockImplementation(async (command) => command === "check_app_update" ? { available: false } : snapshot());
});

async function start() {
  render(<App />);
  await screen.findByText("余额 ¥12.30");
}

async function palette() {
  const dialog = await screen.findByRole("dialog", { name: "命令面板" });
  await waitFor(() => expect(dialog).toBeVisible());
  return dialog;
}
const search = () => screen.getByRole("combobox", { name: "搜索命令" });
const option = (name: string | RegExp) => within(screen.getByRole("listbox", { name: "命令" })).getByRole("option", { name });

describe("global command palette", () => {
  it("offers only launch and connection checks while the gateway is offline", () => {
    const state = snapshot();
    state.statuses[0].state = "offline";
    const commands = () => buildCommands({
      state, busy: false, switching: false, unavailable: false, installing: false, balanceLoading: false, clientChecking: false,
    }).filter(c => c.id.startsWith("claude-")).map(c => c.id);
    expect(commands()).toEqual(["claude-launch-gui", "claude-launch", "claude-check"]);
    for (const status of ["expired", "disabled", "stopped", "conflict"]) {
      state.statuses[0].state = status;
      expect(commands()).not.toContain("claude-launch-gui");
      expect(commands()).not.toContain("claude-launch");
    }
  });

  it.each(["Meta", "Control"])("toggles with %s+K and restores focus on Escape", async (modifier) => {
    const user = userEvent.setup();
    await start();
    const settings = screen.getByRole("button", { name: "设置" });
    settings.focus();

    await user.keyboard(`{${modifier}>}k{/${modifier}}`);
    await palette();
    expect(search()).toHaveFocus();
    await user.keyboard(`{${modifier}>}k{/${modifier}}`);
    expect(screen.queryByRole("dialog", { name: "命令面板" })).not.toBeInTheDocument();
    await waitFor(() => expect(settings).toHaveFocus());

    await user.keyboard(`{${modifier}>}k{/${modifier}}`);
    await palette();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(settings).toHaveFocus());
  });

  it.each(["input", "textarea", "contenteditable"])("preserves macOS Ctrl+K in a %s", async (kind) => {
    const platform = vi.spyOn(navigator, "platform", "get").mockReturnValue("MacIntel");
    try {
      render(<>
        {kind === "input" && <input aria-label="编辑区" />}
        {kind === "textarea" && <textarea aria-label="编辑区" />}
        {kind === "contenteditable" && <div contentEditable="plaintext-only" suppressContentEditableWarning><span aria-label="编辑区">正文</span></div>}
        <CommandPalette commands={[]} blocked={false} onExecute={vi.fn()} />
      </>);
      const editor = screen.getByLabelText("编辑区");
      expect(fireEvent.keyDown(editor, { key: "k", ctrlKey: true })).toBe(true);
      expect(fireEvent.keyDown(editor, { key: "k", ctrlKey: true, metaKey: true })).toBe(true);
      expect(screen.queryByRole("dialog", { name: "命令面板" })).not.toBeInTheDocument();
      expect(fireEvent.keyDown(editor, { key: "k", metaKey: true })).toBe(false);
      await palette();
      expect(fireEvent.keyDown(search(), { key: "k", ctrlKey: true })).toBe(true);
      expect(screen.getByRole("dialog", { name: "命令面板" })).toBeVisible();
    } finally {
      platform.mockRestore();
    }
  });

  it("opens with Ctrl+K inside a Windows text field", async () => {
    render(<>
      <input aria-label="编辑区" />
      <CommandPalette commands={[]} blocked={false} os="Windows" onExecute={vi.fn()} />
    </>);
    expect(fireEvent.keyDown(screen.getByLabelText("编辑区"), { key: "k", ctrlKey: true })).toBe(false);
    await palette();
  });

  it("filters Chinese and English commands and performs zero IPC or preference mutations on dismiss", async () => {
    const user = userEvent.setup();
    await start();
    native.invoke.mockClear();
    await user.click(screen.getByRole("button", { name: "快捷命令" }));
    await palette();
    await user.type(search(), "用量");
    expect(option("用量与花费")).toBeVisible();
    expect(screen.getAllByRole("option")).toHaveLength(1);

    await user.clear(search());
    await user.type(search(), "CLAUDE terminal");
    expect(option("在命令行中打开 · Claude Code")).toBeVisible();
    expect(screen.getAllByRole("option")).toHaveLength(1);
    await user.clear(search());
    await user.type(search(), "no such command");
    expect(screen.getByText("没有匹配的命令")).toBeVisible();
    await user.keyboard("{Enter}{Escape}");

    expect(screen.queryByRole("dialog", { name: "命令面板" })).not.toBeInTheDocument();
    expect(native.invoke).not.toHaveBeenCalled();
    expect(localStorage.getItem("jieshangai:theme")).toBeNull();
    expect(screen.getByRole("button", { name: "首页" })).toHaveAttribute("aria-current", "page");
  });

  it("navigates with arrows, Home and End and executes the highlighted page once", async () => {
    const user = userEvent.setup();
    await start();
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    expect(option("首页")).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{ArrowDown}");
    expect(option("用量与花费")).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{End}");
    expect(option("打开接上AI网页")).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{ArrowUp}");
    expect(option("打开定价网页")).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{Home}");
    expect(search()).toHaveAttribute("aria-activedescendant", option("首页").id);
    await user.type(search(), "settings");
    await user.keyboard("{Enter}");

    expect(await screen.findByRole("region", { name: "设置" })).toBeVisible();
    expect(screen.queryByRole("dialog", { name: "命令面板" })).not.toBeInTheDocument();
    expect(native.invoke.mock.calls.map(([command]) => command).filter((command) => !String(command).startsWith("tray_"))).toEqual(["desktop_state"]);
  });

  it("routes clicked assistant and directory commands through the existing native actions", async () => {
    const user = userEvent.setup();
    await start();
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    await user.type(search(), "claude economy");
    await user.click(option("切换档位 · Claude Code · 省钱"));
    expect(native.invoke).toHaveBeenCalledWith("desktop_action", { action: "switch-tier", agent: "claude", confirm: false, tier: "economy" });

    await user.keyboard("{Control>}k{/Control}");
    await palette();
    await user.type(search(), "recent research");
    await user.keyboard("{Enter}");
    expect(native.invoke).toHaveBeenCalledWith("desktop_action", { action: "set-work-dir", confirm: false, workDir: "C:\\Work\\research" });
  });

  it("gates assistant commands on status, installation, configuration and tier lock", () => {
    const state = snapshot();
    const idle = { busy: false, switching: false, unavailable: false, installing: false, balanceLoading: false, clientChecking: false };
    const ids = (flags = idle) => buildCommands({ state, ...flags }).map(({ id }) => id);
    expect(ids()).toEqual(expect.arrayContaining(["claude-launch-gui", "claude-launch", "claude-check", "claude-test-chat", "claude-tier-economy", "refresh", "balance", "reset-dir"]));
    expect(ids()).not.toContain("claude-tier-balanced");
    const previous = state.catalogs;
    state.catalogs = { claude: { enabled: true, version: 1, agent: "claude", tier: "balanced", default_model: "retired", needs_replacement: true, models: [] } };
    expect(ids()).not.toContain("claude-test-chat");
    expect(ids()).not.toContain("claude-launch");
    expect(ids()).not.toContain("claude-launch-gui");
    expect(ids()).toContain("claude-check");
    state.catalogs = previous;
    expect(ids().some((id) => id.startsWith("codex-"))).toBe(false);
    state.statuses[0].tierLocked = true;
    expect(ids()).not.toContain("claude-tier-economy");
    expect(ids()).toContain("claude-launch");
    state.statuses[0].configured = false;
    expect(ids().some((id) => id.startsWith("claude-"))).toBe(false);
    state.statuses[0].configured = true;
    state.statuses[0].installed = false;
    state.tools![0].guiInspected = false;
    expect(ids()).not.toContain("claude-launch");
    expect(ids()).not.toContain("claude-launch-gui");
    for (const flag of ["busy", "switching", "unavailable", "installing"] as const) {
      const available = ids({ ...idle, [flag]: true });
      expect(available).not.toContain("refresh");
      expect(available).not.toContain("pick-dir");
      expect(available).toContain("settings");
    }
  });

  it("ignores composing and repeating key events while opening and navigating", async () => {
    const user = userEvent.setup();
    await start();
    fireEvent.keyDown(document.body, { key: "k", ctrlKey: true, isComposing: true });
    fireEvent.keyDown(document.body, { key: "k", ctrlKey: true, repeat: true });
    expect(screen.queryByRole("dialog", { name: "命令面板" })).not.toBeInTheDocument();

    await user.keyboard("{Control>}k{/Control}");
    await palette();
    fireEvent.keyDown(search(), { key: "ArrowDown", repeat: true });
    expect(option("首页")).toHaveAttribute("aria-selected", "true");
    fireEvent.compositionStart(search());
    fireEvent.keyDown(search(), { key: "ArrowDown" });
    fireEvent.keyDown(search(), { key: "Enter" });
    fireEvent.keyDown(search(), { key: "Escape", isComposing: true });
    fireEvent.keyDown(search(), { key: "k", ctrlKey: true });
    expect(option("首页")).toHaveAttribute("aria-selected", "true");
    expect(search()).toHaveFocus();
    fireEvent.compositionEnd(search(), { data: "设置" });
    await user.type(search(), "设置");
    fireEvent.keyDown(search(), { key: "Enter", keyCode: 229 });
    fireEvent.keyDown(search(), { key: "Enter", repeat: true });
    expect(search()).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("region", { name: "设置" })).toBeVisible();
  });

  it("yields to a native confirmation even when the palette was already open", async () => {
    const user = userEvent.setup();
    await start();
    const [, receive] = native.listen.mock.calls.find(([event]) => event === "desktop_progress")!;
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    act(() => receive({ payload: { ...snapshot(), view: { screen: "confirm", line: "确认操作", action: "restore-confirm" } } }));

    const confirmation = await screen.findByRole("dialog", { name: "请确认" });
    await user.keyboard("{Control>}k{/Control}");
    expect(screen.queryByRole("dialog", { name: "命令面板" })).not.toBeInTheDocument();
    await waitFor(() => expect(confirmation).toBeVisible());
  });

  it("blocks the shortcut while a client update dialog is open", async () => {
    const user = userEvent.setup();
    await start();
    await user.keyboard("{Meta>}k{/Meta}");
    await palette();
    await user.type(search(), "client update");
    await user.keyboard("{Enter}");
    const update = await screen.findByRole("dialog", { name: "接上AI已是最新版本" });
    await user.keyboard("{Meta>}k{/Meta}");
    await waitFor(() => expect(update).toBeVisible());
    expect(screen.queryByRole("dialog", { name: "命令面板" })).not.toBeInTheDocument();
    expect(native.invoke).not.toHaveBeenCalledWith("apply_app_update", expect.anything());
  });
});
