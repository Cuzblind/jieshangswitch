import { describe, expect, it } from "vitest";
import { batchUpdates, installFeedback } from "./install-feedback";
import { buildDiagnosticJsonBundle } from "./diagnostics";
import type { Tool } from "./tool-versions";
import type { DesktopState } from "./desktop";

const codex: Tool = {
  agent: "codex", guiAvailable: true, guiInstalled: true, guiVersion: "26.1212.4238.0", latestGui: "26.1215.2850.0",
  cliInstalled: true, cliVersion: "0.178.0", latestCli: "0.179.0",
  guiInstall: {
    status: "failed", operation: "update", targetVersion: "26.1215.2850.0",
    failure: { code: "registration", message: "Windows 未能注册桌面版", nativeCode: "0X80073CF6" },
  },
};

describe("component recovery", () => {
  it("distinguishes an update failure from a problem with the installed desktop", () => {
    expect(installFeedback(codex).rawError).toContain("未能注册新版本");
    expect(installFeedback({ ...codex, guiRegistrationIssue: true }).rawError).not.toContain("尝试打开");
    const specific = { ...codex.guiInstall!.failure!, code: "service", message: "系统服务不可用" };
    expect(installFeedback({ ...codex, guiInstall: { ...codex.guiInstall!, failure: specific } }).rawError).toBe(specific.message);
  });

  it("exports only known permission states for confirmed execution alias failures", () => {
    const diagnostic = (appxAliasDenied: boolean) => buildDiagnosticJsonBundle({
      version: "0.2.0-beta.26", os: "Windows", view: { screen: "home" }, authorized: true, support: true, statuses: [],
      tools: [{ ...codex, guiInstall: { ...codex.guiInstall!, failure: {
        ...codex.guiInstall!.failure!, code: "permission", appxAliasDenied,
        appxParentAccess: "no-both", appxProfileAccess: "user-only", appxAliasAccess: "PRIVATE",
      } } }],
    }).assistants.find(entry => entry.agent === "codex")?.guiFailure;
    expect(diagnostic(true)).toMatchObject({ appxProfileAccess: "user-only", appxParentAccess: "no-both", appxAliasDenied: true });
    expect(JSON.stringify(diagnostic(true))).not.toContain("PRIVATE");
    expect(JSON.stringify(diagnostic(false))).not.toMatch(/no-both|user-only|PRIVATE|appxAliasDenied/);
  });

  it("exports only whole, codes-only registration records", () => {
    const event = { at: "2026-12-20T12:00:00Z", agent: "codex", component: "gui", stage: "registration", source: "appx", result: "failed" };
    const log = ["0x80073CF6,0X80070005", "PRIVATE 0x80070070", "0x80070001,PRIVATE"].map(output => JSON.stringify({ ...event, output })).join("\n");
    const state: DesktopState = {
      version: "0.2.0-beta.26", os: "Windows", view: { screen: "home" }, authorized: true, support: true, statuses: [],
      report: JSON.stringify({ log }, null, 2),
    };
    const data = buildDiagnosticJsonBundle(state);
    expect(data.report?.installerEvents.map(e => e.appxCodes)).toEqual([["0x80073CF6", "0X80070005"], undefined, undefined]);
    expect(JSON.stringify(data)).not.toMatch(/private|80070070|80070001/i);
  });

  it("leaves a failed Windows desktop for explicit retry and keeps unrelated updates", () => {
    const broken = { ...codex, cliExternal: true, updateAvailable: true };
    expect(batchUpdates([broken]).items).toHaveLength(0);
    const normal: Tool = { ...codex, agent: "claude", guiInstall: undefined, updateAvailable: true };
    expect(batchUpdates([broken, normal]).items).toMatchObject([{ agent: "claude" }]);
    expect(batchUpdates([normal]).label).toEqual("全部更新");
  });

  it("offers one explicit retry at a time after both components fail", () => {
    const both = { ...codex, cliInstall: { status: "failed", operation: "update" as const, targetVersion: codex.latestCli,
      failure: { code: "network", message: "下载没有完成" } } };
    expect(installFeedback(both).retryMode).toEqual("gui");
    expect(installFeedback({ ...both, guiInstall: undefined }).retryMode).toEqual("cli");
  });

  it("does not offer an install when a version lookup is missing", () => {
    expect(installFeedback({ ...codex, latestGui: undefined })).toMatchObject({ retryUpdate: true, checkFirst: true });
    expect(installFeedback({ ...codex, guiExternal: true })).toMatchObject({ retryUpdate: true, checkFirst: true });
  });

  it("uses the actual failed component even if both were updated", () => {
    expect(installFeedback(codex, { agent: "codex", busy: false, component: "update", line: "", error: "failed" }))
      .toMatchObject({ retryUpdate: true, retryMode: "gui", registration: true });
    expect(installFeedback(codex, { agent: "codex", busy: false, component: "update-cli", line: "", error: "CLI failed" }))
      .toMatchObject({ rawError: "CLI failed", errorCode: "", retryMode: "cli", registration: false });
  });

  it("retires the repaired task without hiding a failure on the other component", () => {
    const recovered = { status: "ready", phase: "rechecked" };
    const task = { agent: "codex" as const, busy: false, line: "", error: "old failure" };
    expect(installFeedback({ ...codex, cliInstall: recovered }, { ...task, component: "update-cli" }))
      .toMatchObject({ registration: true, failedPart: "gui", retryMode: "gui", task: undefined });
    expect(installFeedback({ ...codex, guiInstall: recovered, cliInstall: {
      status: "failed", operation: "update", failure: { code: "network", message: "下载失败" },
    } }, { ...task, component: "update-gui" }))
      .toMatchObject({ rawError: "下载失败", failedPart: "cli", retryMode: "cli", task: undefined });
  });

  it("does not send an update to a missing app or repeat an already successful one", () => {
    expect(installFeedback({ ...codex, guiInstalled: false, guiVersion: undefined })).toMatchObject({ retryUpdate: false });
    expect(installFeedback({ ...codex, guiVersion: "26.1215.2850.0", latestGui: "26.1220.0.0" }).rawError).toBe("");
    expect(installFeedback({ ...codex, guiInstall: { ...codex.guiInstall!, operation: "install" } }).rawError).toBe("");
  });

  it("includes only validated facts from this deployment in the exported report", () => {
    const state: DesktopState = {
      version: "0.2.0-beta.26", os: "Windows", view: { screen: "home" }, authorized: true, support: true, statuses: [],
      tools: [{ ...codex, guiProbeFailed: true, guiInstall: { ...codex.guiInstall!, updatedAt: "2026-12-20T12:00:00Z", source: "mirror",
        failure: { ...codex.guiInstall!.failure!, appxCodes: ["0x80070005", "PRIVATE", "0X80070070PRIVATE"],
          appxExtension: "windows.firewallrules", message: "PRIVATE" } },
        cliInstall: { status: "failed", phase: "PRIVATE", source: "PRIVATE", targetVersion: "PRIVATE",
          failure: { code: "PRIVATE", nativeCode: "PRIVATE", message: "PRIVATE", appxExtension: "windows.private" } } }],
    };
    const data = buildDiagnosticJsonBundle(state);
    expect(data.assistants[1]).toMatchObject({ guiProbeFailed: true, gui: { state: "unknown", version: codex.guiVersion } });
    expect(data.assistants[1].guiFailure).toMatchObject({
      at: "2026-12-20T12:00:00.000Z", operation: "update", target: "26.1215.2850.0", source: "mirror",
      nativeCode: "0X80073CF6", appxCodes: ["0x80070005"], appxExtension: "windows.firewallrules",
    });
    expect(JSON.stringify(data)).not.toMatch(/private/i);
  });
});
