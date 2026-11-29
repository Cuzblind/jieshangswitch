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
