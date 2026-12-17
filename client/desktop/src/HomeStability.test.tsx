import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { openDetail, pickMenu } from "./test-ui";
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
  guiInstalled: false,
  guiAvailable: true,
  inspected: true,
  cliVersion: "2.1.0",
  ...over,
});
const fixture = (over: Partial<DesktopState> = {}): DesktopState => ({
  view: { screen: "home" },
  statuses: [
    { agent: "claude", name: "Claude Code", state: "ok", badge: "能用了" },
    { agent: "codex", name: "Codex", state: "none", badge: "还没接" },
  ],
  version: "0.2.0-beta.8",
  os: "Windows",
  authorized: true,
  support: true,
  engineReady: true,
  ...over,
});

beforeEach(() => {
  vi.clearAllMocks();
  api.subscribe.mockResolvedValue(() => {});
  api.appCheck.mockResolvedValue({ available: false });
  api.appProgress.mockResolvedValue(() => {});
  api.action.mockResolvedValue(fixture());
  localStorage.clear();
});

describe("home screen stability", () => {
  it("does not call an uninspected assistant missing", async () => {
    api.state.mockResolvedValue(
      fixture({ tools: [tool({ agent: "codex", cliInstalled: false, cliVersion: undefined, inspected: false })] }),
    );
    render(<App />);
    expect(await screen.findByRole("button", { name: "正在检测 · Codex" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: "安装应用 · Codex" })).not.toBeInTheDocument();
    expect(screen.queryByText("待安装")).not.toBeInTheDocument();
  });

  it("waits for the desktop-app check before calling the desktop app missing", async () => {
    api.state.mockResolvedValue(fixture({ tools: [tool({ guiInspected: false })] }));
    render(<App />);
    await openDetail("Claude Code", "版本与组件");
    expect(await screen.findByText("2.1.0")).toBeInTheDocument();
    expect(screen.getAllByLabelText("检测中").length).toBeGreaterThan(0);
    expect(screen.queryByText("待安装")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "安装桌面版 · Claude Code" })).toBeNull();
  });

  it("retries the six-hour update check after a failed one", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      api.state.mockResolvedValue(fixture());
      api.action.mockResolvedValue(
        fixture({ toolUpdates: { checking: false, error: "部分更新源暂时无法访问，已保留上次检查结果。", checkedAt: "2026-11-02T10:00:00Z" } }),
      );
      render(<App />);
      // The first snapshot arrives long before the 3s check, as in the real app.
      await screen.findByRole("button", { name: "更多操作 · Claude Code" });
      await act(async () => {
        vi.advanceTimersByTime(3500);
      });
      await waitFor(() => expect(api.action).toHaveBeenCalledWith("check-updates"));
      expect(localStorage.getItem("jieshangai:tool-update-check")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("counts the six-hour update check once it succeeded", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      api.state.mockResolvedValue(fixture());
      api.action.mockResolvedValue(fixture({ toolUpdates: { checking: false, checkedAt: "2026-11-02T10:00:00Z" } }));
      render(<App />);
      await screen.findByRole("button", { name: "更多操作 · Claude Code" });
      await act(async () => {
        vi.advanceTimersByTime(3500);
      });
      await waitFor(() =>
        expect(localStorage.getItem("jieshangai:tool-update-check")).toBe(String(Date.parse("2026-11-02T10:00:00Z"))),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps a delayed desktop model warning until dismissed and ignores older snapshots", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      localStorage.setItem("jieshangai:tool-update-check", String(Date.now()));
      let publish!: (next: DesktopState) => void;
      api.subscribe.mockImplementationOnce(async callback => { publish = callback; return () => {}; });
      const launching = fixture({ revision: 1, view: { screen: "home", agent: "claude", noticeTone: "info", notice: "正在检查模型清单。" } });
      const failed = fixture({ revision: 2, view: { screen: "home", agent: "claude", noticeTone: "warning", notice: "Claude 未加载模型，请退出后重新打开。" } });
      api.state.mockResolvedValue(launching);
      render(<App />);
      expect(await screen.findByText("正在检查模型清单。")).toBeVisible();
      act(() => publish(failed));
      act(() => publish(launching));
      await act(() => vi.advanceTimersByTimeAsync(6000));
      expect(screen.getByRole("alert")).toHaveTextContent("Claude 未加载模型");
      await userEvent.click(screen.getByRole("button", { name: "关闭提示" }));
      act(() => publish({ ...failed, revision: 3 }));
      expect(screen.queryByRole("alert")).toBeNull();
      act(() => publish(fixture({ revision: 4, view: { screen: "home", agent: "claude", noticeTone: "success", notice: "Claude 已加载 37 款模型。" } })));
      expect(screen.getByText("Claude 已加载 37 款模型。")).toBeVisible();
      await act(() => vi.advanceTimersByTimeAsync(5000));
      expect(screen.queryByText("Claude 已加载 37 款模型。")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows the same notice again when the action is repeated", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const checked = fixture({ view: { screen: "home", notice: "连接检查通过。" } });
      api.state.mockResolvedValue(fixture());
      api.action.mockResolvedValue(checked);
      render(<App />);
      await pickMenu("Claude Code", "检查连接（免费）");
      expect(await screen.findByText("连接检查通过。")).toBeInTheDocument();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      await act(async () => {
        vi.advanceTimersByTime(4500);
      });
      await waitFor(() => expect(screen.queryByText("连接检查通过。")).not.toBeInTheDocument());
      await pickMenu("Claude Code", "检查连接（免费）");
      expect(await screen.findByText("连接检查通过。")).toBeInTheDocument();
      await act(async () => {
        vi.advanceTimersByTime(4500);
      });
      await waitFor(() => expect(screen.queryByText("连接检查通过。")).not.toBeInTheDocument());
    } finally {
      vi.useRealTimers();
    }
  });
});

it("checks again after six hours and stops when the window unmounts", async () => {
  vi.useFakeTimers();
  try {
    localStorage.setItem("jieshangai:tool-update-check", String(Date.now()));
    api.state.mockResolvedValue(fixture());
    const app = render(<App />);
    const sixHours = 6 * 60 * 60 * 1000;
    await act(() => vi.advanceTimersByTimeAsync(sixHours - 1));
    expect(api.action).not.toHaveBeenCalledWith("check-updates");
    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(api.action).toHaveBeenCalledWith("check-updates");
    app.unmount();
    api.action.mockClear();
    await act(() => vi.advanceTimersByTimeAsync(sixHours));
    expect(api.action).not.toHaveBeenCalled();
  } finally {
    vi.useRealTimers();
  }
});

it("refreshes local runtime evidence on return without triggering a network update check", async () => {
  const ready = fixture({ tools: [tool({ guiInstalled: true })] });
  api.state.mockResolvedValue(ready);
  api.action.mockResolvedValue(ready);
  const app = render(<App />);
  await screen.findByRole("button", { name: "打开 Claude · Claude Code" });
  await act(async () => {
    window.dispatchEvent(new Event("focus"));
    window.dispatchEvent(new Event("focus"));
  });
  // Wallet refresh is independent of the local runtime check.
  expect(api.action.mock.calls.filter(([action]) => action === "check-updates")).toEqual([
    ["check-updates", undefined, false, "runtime"],
  ]);
  expect(api.action).toHaveBeenCalledWith("balance-refresh");
  app.unmount();
});
