import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { desktopAction, desktopSelectModel, desktopSwitchTier, type DesktopState } from "@/lib/desktop";
import { useAssistantSwitches } from "./use-assistant-switches";

vi.mock("@/lib/desktop", () => ({
  desktopAction: vi.fn(), desktopSelectModel: vi.fn(), desktopSwitchTier: vi.fn(),
}));

const state: DesktopState = {
  view: { screen: "home" }, statuses: [], version: "test", os: "Windows",
  authorized: true, support: false, connectionEpoch: 1,
};
const choice = { kind: "model", model: "kimi" } as const;
const complete: DesktopState = { ...state, view: { screen: "home", switchStatus: "done", notice: "新会话将使用 kimi。" } };
function reply() {
  let resolve!: (value: DesktopState) => void;
  const promise = new Promise<DesktopState>((done) => { resolve = done; });
  return { promise, resolve };
}
beforeEach(() => { vi.resetAllMocks(); vi.useFakeTimers(); });
afterEach(() => vi.useRealTimers());

it.each([100, 350])("delays the spinner for a %i ms switch and rejects double activation", async (duration) => {
  vi.mocked(desktopSelectModel).mockImplementation(() => new Promise((resolve) => setTimeout(() => resolve(complete), duration)));
  const { result } = renderHook(() => useAssistantSwitches(state, false, vi.fn()));
  act(() => {
    void result.current.run("claude", choice);
    void result.current.run("claude", choice);
  });
  expect(result.current.forAgent("claude")?.phase).toBe("pending");
  expect(desktopSelectModel).toHaveBeenCalledTimes(1);
  await act(() => vi.advanceTimersByTimeAsync(299));
  expect(result.current.forAgent("claude")?.phase).toBe(duration < 300 ? "done" : "pending");
  await act(() => vi.advanceTimersByTimeAsync(1));
  expect(result.current.forAgent("claude")?.phase).toBe(duration < 300 ? "done" : "slow");
  await act(() => vi.advanceTimersByTimeAsync(50));
  expect(result.current.forAgent("claude")?.phase).toBe("done");
  await act(() => vi.advanceTimersByTimeAsync(4500));
  expect(result.current.forAgent("claude")).toBeUndefined();
});

it("keeps uncertainty local to the original connection and uses a read to recover a lost reply", async () => {
  vi.mocked(desktopSwitchTier).mockRejectedValue("connection closed");
  vi.mocked(desktopAction).mockResolvedValue(complete);
  const { result, rerender } = renderHook(({ epoch }) =>
    useAssistantSwitches({ ...state, connectionEpoch: epoch }, false, vi.fn()), { initialProps: { epoch: 1 } });
  await act(() => result.current.run("claude", { kind: "tier", tier: "economy" }));
  expect(result.current.forAgent("claude")?.operation).toBe("check-tier");
  expect(result.current.forAgent("codex")).toBeUndefined();
  rerender({ epoch: 2 });
  expect(result.current.forAgent("claude")).toBeUndefined();
  act(() => result.current.retry("claude"));
  expect(desktopAction).not.toHaveBeenCalled();
  await act(() => result.current.run("claude", { kind: "tier", tier: "stable" }));
  await act(async () => result.current.retry("claude"));
  expect(desktopAction).toHaveBeenCalledWith("check-tier", "claude");
  expect(desktopSwitchTier).toHaveBeenCalledTimes(2);
});

it("ignores a superseded reply before applying state or touching the replacement switch", async () => {
  const previous = reply();
  const current = reply();
  vi.mocked(desktopSelectModel).mockReturnValueOnce(previous.promise).mockReturnValueOnce(current.promise);
  const applyState = vi.fn();
  const { result, rerender } = renderHook(({ epoch }) =>
    useAssistantSwitches({ ...state, connectionEpoch: epoch }, false, applyState), { initialProps: { epoch: 1 } });

  act(() => { void result.current.run("claude", choice); });
  rerender({ epoch: 2 });
  act(() => { void result.current.run("claude", { kind: "model", model: "sonnet" }); });
  await act(async () => previous.resolve({ ...complete, revision: 10 }));

  expect(applyState).not.toHaveBeenCalled();
  expect(result.current.forAgent("claude")).toMatchObject({ phase: "pending", choice: { model: "sonnet" } });
  const updated = { ...complete, connectionEpoch: 2, revision: 9, view: { ...complete.view, notice: "已切换到 sonnet。" } };
  await act(async () => current.resolve(updated));
  expect(applyState).toHaveBeenCalledOnce();
  expect(applyState).toHaveBeenCalledWith(updated);
  expect(result.current.forAgent("claude")).toMatchObject({ phase: "done", message: "已切换到 sonnet。" });
});

it("keeps separate assistant feedback when the older request finishes after the newest snapshot", async () => {
  const claude = reply();
  const codex = reply();
  vi.mocked(desktopSelectModel).mockReturnValueOnce(claude.promise).mockReturnValueOnce(codex.promise);
  const applyState = vi.fn();
  const { result } = renderHook(() => useAssistantSwitches(state, false, applyState));

  act(() => {
    void result.current.run("claude", choice);
    void result.current.run("codex", { kind: "model", model: "gpt" });
  });
  const latest: DesktopState = { ...complete, view: { ...complete.view, agent: "codex", notice: "Codex 已切换。" } };
  await act(async () => codex.resolve(latest));
  await act(async () => claude.resolve({ ...complete, view: { ...complete.view, agent: "claude" } }));
  expect(applyState).toHaveBeenCalledOnce();
  expect(applyState).toHaveBeenCalledWith(latest);
  expect(result.current.forAgent("claude")).toMatchObject({ phase: "done", message: complete.view.notice });
  expect(result.current.forAgent("codex")).toMatchObject({ phase: "done", message: "Codex 已切换。" });
});

it("drops a shared view owned by a different assistant and releases the pending control", async () => {
  vi.mocked(desktopSelectModel).mockResolvedValue({
    ...complete, view: { screen: "home", agent: "codex", switchStatus: "retry", notice: "Codex 切换失败。" },
  });
  const applyState = vi.fn();
  const { result } = renderHook(() => useAssistantSwitches(state, false, applyState));

  await act(() => result.current.run("claude", choice));

  expect(applyState).not.toHaveBeenCalled();
  expect(result.current.forAgent("claude")).toBeUndefined();
  expect(result.current.forAgent("codex")).toBeUndefined();
  expect(result.current.switching).toBe(false);
});
