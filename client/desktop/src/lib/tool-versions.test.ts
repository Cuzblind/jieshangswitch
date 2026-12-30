import { describe, expect, it } from "vitest";
import { versionGap, versionWarnings, versionNotice, type Tool } from "./tool-versions";

const claude: Tool = {
  agent: "claude", cliInstalled: true, guiAvailable: true, guiInstalled: true,
  cliVersion: "2.1.121", guiVersion: "19.9903.1.0", runtimeVersion: "2.1.280",
};

describe("model requirements", () => {
  it("never tells the user to reinstall for old session evidence or an unrelated CLI", () => {
    const codex: Tool = { ...claude, agent: "codex", runtimeAt: "2026-12-20T00:00:00Z", runtimeVersion: "0.176.1" };
    const catalog = { enabled: true, tier: "balanced", version: 1, agent: "codex", default_model: "gpt",
      models: [{ id: "gpt", min_runtime_version: "0.177.0", min_cli_version: "0.178.0" }] };
    expect(versionNotice(codex, catalog)).toBeUndefined();
    const notice = versionNotice({ ...codex, cliVersion: "0.176.0" }, catalog);
    expect(notice?.title).toContain("命令行");
    expect(notice?.title).not.toContain("桌面版");
    expect(notice?.body).not.toMatch(/点「更新」/);
  });
  it("checks CLI separately and accepts equality at the desktop threshold", () => {
    const opus = { id: "claude-opus-5-5" };
    expect(versionGap(claude, opus, "gui")).toBeUndefined();
    expect(versionGap(claude, opus, "cli")).toContain("命令行 2.1.121");
    expect(versionGap(claude, { id: "claude-sonnet-5-5" }, "cli")).toBeUndefined();
    expect(versionGap(claude, { id: "claude-opus-5-5-other" }, "cli")).toBeUndefined();
  });
  it("uses only valid, declared GPT floors and keeps uncertain versions inconclusive", () => {
    const codex: Tool = { ...claude, agent: "codex", cliVersion: "0.9.0", runtimeVersion: "0.10.0" };
    const model = { id: "test-gpt", min_cli_version: "0.10.0", min_runtime_version: "0.9.0" };
    expect(versionGap(codex, {id: model.id}, "cli")).toBeUndefined();
    expect(versionGap(codex, model, "cli")).toContain("0.10.0");
    expect(versionGap(codex, model, "gui")).toBeUndefined();
    expect(versionGap({...codex, runtimeVersion: undefined}, model, "gui")).toBeUndefined();
    expect(versionGap(codex, {...model, min_cli_version: "2.bad"}, "cli")).toBeUndefined();
  });
  it("separates a broken default from a heads-up about another model", () => {
    const old: Tool = { ...claude, runtimeVersion: "2.1.121" };
    const catalog = (desktop: string) => ({
      enabled: true, version: 1, agent: "claude", tier: "balanced", desktop_model: desktop, default_model: desktop,
      models: [{ id: "claude-sonnet-5-5" }, { id: "claude-opus-5-5", display_name: "Opus 5.5" }],
    });
    const sonnet = versionWarnings(old, catalog("claude-sonnet-5-5"));
    expect(sonnet.gui).toBeUndefined();
    expect(sonnet.guiOther).toContain("2.1.280");
    expect(sonnet.otherModel).toBe("Opus 5.5");
    const opus = versionWarnings(old, catalog("claude-opus-5-5"));
    expect(opus.gui).toContain("2.1.280");
    expect(opus.guiOther).toBeUndefined();
  });
});
