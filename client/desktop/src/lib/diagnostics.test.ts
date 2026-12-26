import { describe, expect, it } from "vitest";
import type { DesktopState } from "./desktop";
import { buildDiagnosticJsonBundle, gatewayFailureRows } from "./diagnostics";
import { batchUpdates } from "./install-feedback";
import type { Tool } from "./tool-versions";

const codex: Tool = {
  agent: "codex", cliVersion: "0.178.0", cliInstalled: true, guiAvailable: true, guiInstalled: true,
  guiVersion: "26.1209.5187.0", latestGui: "26.1215.5372.0",
};
function diagnose(overrides: Partial<Tool> = {}, state: Partial<DesktopState> = {}) {
  const tool = { ...codex, ...overrides };
  return buildDiagnosticJsonBundle({
    os: "Windows", version: "0.2.0-beta.27", authorized: true, support: true, view: { screen: "home" },
    engineReady: true, tools: [tool],
    statuses: [{ agent: tool.agent, state: "ok", configured: true, badge: "", name: "PRIVATE" }],
    ...state,
  });
}
const failed = (code: string) => ({
  status: "failed", operation: "update" as const, targetVersion: codex.latestGui,
  failure: { code, message: "PRIVATE", appxParentAccess: "PRIVATE" },
});

describe("offline diagnostic guidance", () => {
  it.each([
    ["network", "下载源"], ["dns", "下载源"], ["tls", "验证"], ["integrity", "验证"], ["signature", "验证"],
    ["disk", "空间"], ["permission", "权限"], ["filesystem", "占用"], ["registration", "Windows 未能完成注册"],
    ["busy", "保存工作"], ["policy", "管理员"], ["channel", "原渠道"], ["unsupported", "系统"],
    ["probe", "查不到安装状态"], ["PRIVATE", "上次操作没有完成"],
  ])("classifies %s without copying untrusted messages", (code, text) => {
    const data = diagnose({ guiInstall: failed(code) });
    expect(data.advice).toHaveLength(1);
    expect(data.advice[0]).toContain(text);
    expect(JSON.stringify(data)).not.toMatch(/PRIVATE/);
  });

  it("keeps unconfirmed and unhealthy packages out of one-click desktop updates", () => {
    for (const issue of [{ guiProbeFailed: true }, { guiRegistrationIssue: true }]) {
      const data = diagnose({ ...issue, guiInstall: failed("permission") });
      expect(data.advice.join("")).not.toMatch(/尝试打开|重新安装/);
      const tool = { ...codex, ...issue, guiVersion: undefined, updateAvailable: true, latestCli: "0.179.0" };
      expect(batchUpdates([tool])).toMatchObject({ items: [{ agent: "codex", mode: "cli" }], label: "更新其他组件" });
      expect(batchUpdates([{ ...tool, cliExternal: true }]).items).toEqual([]);
    }
  });

  it("retires a resolved failure, even when another newer update exists", () => {
    const data = diagnose({ guiInstall: failed("permission"), guiVersion: codex.latestGui, latestGui: "27.0.0.0" });
    expect(data.assistants[1].guiFailure).toBeUndefined();
    expect(data.advice).toEqual([]);
    expect(diagnose({ guiInstall: failed("network") }, {
      installTasks: [{ agent: "codex", busy: true, line: "PRIVATE" }],
    }).advice).toEqual([]);
  });

  it("reports one inconclusive CLI lookup without recommending an install or a gateway repair", () => {
    const report = diagnose({ cliProbeFailed: true }, { toolUpdates: { checking: false, error: "PRIVATE" } });
    expect(report.assistants[1].cli).toEqual({ state: "unknown", version: "0.178.0" });
    expect(report.advice).toHaveLength(1);
    expect(report.advice[0]).toMatch(/Codex 命令行.*重新检查.*无需重复安装/);
    expect(JSON.stringify(report)).not.toContain("PRIVATE");
  });

  it("distinguishes connectivity from an installation problem without inferring a specific upstream", () => {
    const session = (state: string) => ({ agent: "codex" as const, configured: true, name: "", badge: "", state });
    expect(diagnose({}, { statuses: [session("offline")] }).advice.join("")).toMatch(/本机配置仍在.*无需重装/);
    expect(diagnose({}, { statuses: [session("expired")] }).advice.join("")).toContain("重新连接账户");
    expect(diagnose({}, { statuses: [session("checking")] }).advice).toEqual([]);
    expect(diagnose({}, { statuses: [session("withdrawn")] }).advice.join("")).toContain("权限");
    expect(diagnose({}, { statuses: [session("conflict")] }).advice.join("")).toContain("配置");
    expect(diagnose({}, { toolUpdates: { checking: false, error: "PRIVATE" } }).advice.join("")).toContain("重新检查更新");
    expect(diagnose({}, { engineError: "PRIVATE" }).advice.join("")).toContain("引擎");
  });

  it("checks the actual desktop engine separately from CLI and package versions, without exporting model names", () => {
    const claude = { agent: "claude" as const, cliVersion: "2.1.347", guiVersion: "19.9903.1.0", runtimeVersion: "2.1.121" };
    const catalog = { agent: "claude", enabled: true, version: 1, tier: "PRIVATE", default_model: "claude-opus-5-5",
      desktop_model: "claude-opus-5-5", models: [{ id: "claude-opus-5-5", display_name: "PRIVATE" }] };
    const data = diagnose(claude, { catalogs: { claude: catalog } });
    expect(data.assistants[0]).toMatchObject({ runtimeVersion: "2.1.121", guiVersionGap: true });
    expect(data.advice).toHaveLength(1);
    expect(data.advice[0]).toMatch(/桌面运行版本.*新建会话/);
    expect(JSON.stringify(data)).not.toMatch(/PRIVATE/);
    expect(diagnose({ ...claude, runtimeVersion: undefined }, { catalogs: { claude: catalog } }).advice).toEqual([]);
    const gpt = { ...catalog, agent: "codex", default_model: "PRIVATE", models: [{ id: "PRIVATE", min_cli_version: "0.179.0" }] };
    expect(diagnose({}, { catalogs: { codex: gpt } }).advice[0]).toMatch(/Codex 命令行.*兼容模型/);
  });
});

describe("local gateway request history", () => {
  const valid = { endpoint: "/v1/responses", at: "2026-12-24T17:10:00Z", outcome: "HTTP 503", elapsedMs: 40, attempts: 1 };
  it("exports only named endpoints, normalized timings and known outcomes", () => {
    const extra = { ...valid, secret: "PRIVATE" };
    const data = diagnose({}, { gatewayChecks: [extra, { ...valid, outcome: "HTTP 200" },
      { ...valid, endpoint: "/v1/messages?account=PRIVATE" }, { ...valid, endpoint: "/PRIVATE" },
      { ...valid, endpoint: "/api/status", outcome: "HTTP 503 PRIVATE" },
      { ...valid, endpoint: "/api/install/usage", elapsedMs: -1 },
      { ...valid, endpoint: "/v1/models", attempts: 99 },
      { ...valid, endpoint: "/v1/models", at: "PRIVATE" }] });
    expect(data.gatewayChecks).toEqual([{ ...valid, at: "2026-12-24T17:10:00.000Z" }]);
    expect(data.advice).toEqual([]);
    expect(JSON.stringify(data)).not.toContain("PRIVATE");
  });
  it.each([
    ["HTTP 503", "网关或上游"], ["HTTP 429", "请求过多"], ["HTTP 403", "权限"], ["HTTP 400", "请求"],
    ["DNS", "域名"], ["TLS", "证书"], ["代理", "代理"], ["超时", "超时"], ["连接中断", "连接中断"], ["响应异常", "响应异常"],
  ])("explains %s as historical evidence without changing installation status", (outcome, expected) => {
    const data = diagnose({}, {gatewayChecks: [{...valid, outcome}]});
    expect(gatewayFailureRows(data.gatewayChecks)[0].text).toContain(expected);
    expect(data.advice).toHaveLength(0);
  });
  it("does not infer failed service from a successful check or a pasted report", () => {
    const data = diagnose({}, {gatewayChecks: [{...valid, outcome: "HTTP 200"}], report: "/v1/responses · HTTP 503 · 总耗时 90ms"});
    expect(gatewayFailureRows(data.gatewayChecks)).toEqual([]);
    expect(data.advice).toHaveLength(0);
  });
});
