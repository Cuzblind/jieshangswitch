import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { PromptsPanel } from "./components/PromptsPanel";
import type { Prompt } from "./lib/desktop";
import { PROMPT_TEMPLATES } from "./lib/prompt-templates";
import { diffPromptLines, parsePromptLibrary, splitPromptLibrary, serializePromptLibrary } from "./lib/prompt-transfer";

const prompts: Prompt[] = [
  { id: "p-1", name: "论文写作", content: "学术语气", enabled: true, updatedAt: "" },
  { id: "p-2", name: "代码审查", content: "先读测试", enabled: false, updatedAt: "" },
];

describe("PromptsPanel", () => {
  it("names the target file and marks the prompt in use", () => {
    render(<PromptsPanel agent="claude" prompts={prompts} busy={false} run={vi.fn()} />);
    expect(screen.getByText(/CLAUDE\.md/)).toBeInTheDocument();
    expect(screen.getByText("论文写作")).toBeInTheDocument();
    expect(screen.getByText("使用中")).toBeInTheDocument();
  });

  it("uses AGENTS.md for Codex", () => {
    render(<PromptsPanel agent="codex" prompts={[]} busy={false} run={vi.fn()} />);
    expect(screen.getByText(/AGENTS\.md/)).toBeInTheDocument();
  });

  it("disables the active prompt by sending an empty id, and only offers delete for inactive ones", async () => {
    const run = vi.fn();
    render(<PromptsPanel agent="claude" prompts={prompts} busy={false} run={run} />);
    await userEvent.click(screen.getByRole("button", { name: "停用" }));
    expect(run).toHaveBeenCalledWith("prompt-enable", { promptId: "" });
    expect(screen.getAllByRole("button", { name: "删除" })).toHaveLength(1);
    await userEvent.click(screen.getByRole("button", { name: "删除" }));
    expect(run).not.toHaveBeenCalledWith("prompt-delete", { promptId: "p-2" });
    await userEvent.click(screen.getByRole("button", { name: "取消" }));
    expect(run).not.toHaveBeenCalledWith("prompt-delete", { promptId: "p-2" });
    await userEvent.click(screen.getByRole("button", { name: "删除" }));
    expect(screen.getByRole("button", { name: "确认删除" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "启用" }));
    expect(screen.queryByRole("button", { name: "确认删除" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "删除" }));
    await userEvent.click(screen.getByRole("button", { name: "确认删除" }));
    expect(run).toHaveBeenCalledWith("prompt-delete", { promptId: "p-2" });
  });

  it("locks every control while busy", () => {
    render(<PromptsPanel agent="claude" prompts={prompts} busy run={vi.fn()} />);
    for (const button of screen.getAllByRole("button")) expect(button).toBeDisabled();
  });

  it("offers categorized templates and opens the selected preset as an editable draft", async () => {
    const run = vi.fn().mockResolvedValue(true);
    render(<PromptsPanel agent="claude" prompts={[]} busy={false} run={run} />);
    const library = within(screen.getByRole("region", { name: "提示词模板" }));
    expect(library.getAllByRole("button").length).toBeGreaterThanOrEqual(8);
    const template = PROMPT_TEMPLATES.find((item) => item.name === "深度架构设计")!;
    expect(library.getAllByText(template.category).length).toBeGreaterThan(0);
    await userEvent.click(library.getByRole("button", { name: /深度架构设计/ }));
    expect(screen.getByLabelText("提示词名称")).toHaveValue(template.name);
    expect(screen.getByLabelText("提示词内容")).toHaveValue(template.content);
    expect(run).not.toHaveBeenCalled();
  });

  it("counts Unicode characters and UTF-8 bytes and blocks saves only past the byte limit", async () => {
    const run = vi.fn().mockResolvedValue(true);
    render(<PromptsPanel agent="codex" prompts={[]} busy={false} run={run} />);
    await userEvent.click(screen.getByRole("button", { name: "新建提示词" }));
    const name = "😀".repeat(80);
    const content = screen.getByLabelText("提示词内容");
    const save = screen.getByRole("button", { name: "保存" });
    fireEvent.change(screen.getByLabelText("提示词名称"), { target: { value: name } });
    fireEvent.change(content, { target: { value: "hello汉😀" } });
    expect(screen.getByText("7 字符 · 12 B（上限 32 KiB）· ~4 tokens（估算）")).toBeVisible();

    const limit = "汉".repeat(10_922) + "ab";
    fireEvent.change(content, { target: { value: limit + "c" } });
    expect(screen.getByText(/32769 B.*已超出上限/)).toBeVisible();
    expect(save).toBeDisabled();
    fireEvent.change(content, { target: { value: limit } });
    expect(screen.getByText(/32768 B/)).toBeVisible();
    expect(save).toBeEnabled();
    await userEvent.click(save);
    expect(run).toHaveBeenCalledWith("prompt-save", { promptId: undefined, name, content: limit });
  });

  it("combines case-insensitive name or content search with the status filter", async () => {
    const user = userEvent.setup();
    render(<PromptsPanel agent="claude" prompts={[
      ...prompts,
      { id: "p-3", name: "英文写作", content: "Write in English", enabled: false, updatedAt: "" },
    ]} busy={false} run={vi.fn()} />);
    const search = screen.getByRole("searchbox", { name: "搜索提示词" });
    const filter = within(screen.getByRole("group", { name: "提示词状态筛选" }));
    await user.type(search, "ENGLISH");
    expect(screen.getByText("英文写作")).toBeVisible();
    expect(screen.queryByText("论文写作")).toBeNull();
    await user.click(filter.getByRole("button", { name: "使用中" }));
    expect(screen.getByText("没有匹配的提示词")).toBeVisible();
    await user.clear(search);
    await user.type(search, "论文");
    expect(screen.getByText("论文写作")).toBeVisible();
    await user.click(filter.getByRole("button", { name: "未启用" }));
    expect(screen.queryByText("论文写作")).toBeNull();
  });

  it("previews headings, lists and fenced code while displaying raw HTML as text", async () => {
    const user = userEvent.setup();
    render(<PromptsPanel agent="claude" prompts={[]} busy={false} run={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: "新建提示词" }));
    const source = "# 标题\n- 第一项\n- 第二项\n\n3. 第三项\n\n```text\n<div>代码</div>\n```\n<em>原样文本</em>";
    fireEvent.change(screen.getByLabelText("提示词内容"), { target: { value: source } });
    const views = within(screen.getByRole("group", { name: "提示词编辑视图" }));
    await user.click(views.getByRole("button", { name: "安全预览" }));
    const preview = screen.getByRole("region", { name: "安全预览" });
    expect(within(preview).getByRole("heading", { name: "标题" })).toBeVisible();
    expect(within(preview).getAllByRole("listitem")).toHaveLength(3);
    expect(preview.querySelector("ol")).toHaveAttribute("start", "3");
    expect(preview.querySelector("pre code")).toHaveTextContent("<div>代码</div>");
    expect(preview.querySelector("em")).toBeNull();
    expect(within(preview).getByText("<em>原样文本</em>")).toBeVisible();
    await user.click(views.getByRole("button", { name: "编辑内容" }));
    expect(screen.getByLabelText("提示词内容")).toHaveValue(source);
  });

  it("compares saved candidates and unsaved edits with the same enabled prompt", async () => {
    const user = userEvent.setup();
    const run = vi.fn();
    render(<PromptsPanel agent="claude" prompts={[
      { ...prompts[0], content: "共同开头\n旧规则\n共同结尾\n" },
      { ...prompts[1], content: "共同开头\n新规则\n共同结尾\n" },
    ]} busy={false} run={run} />);
    const candidate = within(screen.getByText("代码审查").closest("li")!);
    await user.click(candidate.getByRole("button", { name: "对比当前生效" }));
    const comparison = within(candidate.getByRole("region", { name: "提示词逐行差异" }));
    expect(comparison.getByText(/当前生效「论文写作」/)).toBeVisible();
    expect(comparison.getByText("− 旧规则")).toBeVisible();
    expect(comparison.getByText("+ 新规则")).toBeVisible();
    expect(comparison.getByText("共同结尾")).toBeVisible();
    await user.click(candidate.getByRole("button", { name: "对比当前生效" }));
    await user.click(candidate.getByRole("button", { name: "编辑" }));
    fireEvent.change(screen.getByLabelText("提示词内容"), { target: { value: "共同开头\n草稿规则\n共同结尾\n" } });
    const editorViews = within(screen.getByRole("group", { name: "提示词编辑视图" }));
    await user.click(editorViews.getByRole("button", { name: "对比当前生效" }));
    expect(screen.getByText("+ 草稿规则")).toBeVisible();
    expect(run).not.toHaveBeenCalled();
  });

  it("skips the saved-prompt diff when the active content exceeds 64 KiB in UTF-8", async () => {
    const user = userEvent.setup();
    render(<PromptsPanel agent="claude" prompts={[
      { ...prompts[0], content: "文".repeat(21_846) }, prompts[1],
    ]} busy={false} run={vi.fn()} />);
    const candidate = within(screen.getByText("代码审查").closest("li")!);
    await user.click(candidate.getByRole("button", { name: "对比当前生效" }));
    const comparison = candidate.getByRole("region", { name: "提示词逐行差异" });
    expect(comparison).toHaveTextContent("内容超出实时对比上限（64 KiB / 1000 行），精简后可查看逐行差异");
    expect(comparison.querySelector("pre")).toBeNull();
  });

  it("compares a 1000-line draft and skips a 1001-line draft", async () => {
    const user = userEvent.setup();
    render(<PromptsPanel agent="claude" prompts={prompts} busy={false} run={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: "新建提示词" }));
    const views = within(screen.getByRole("group", { name: "提示词编辑视图" }));
    const limit = /内容超出实时对比上限/;
    fireEvent.change(screen.getByLabelText("提示词内容"), { target: { value: "line\n".repeat(1000) } });
    await user.click(views.getByRole("button", { name: "对比当前生效" }));
    expect(screen.queryByText(limit)).not.toBeInTheDocument();
    expect(screen.getByRole("region", { name: "提示词逐行差异" }).querySelector("pre")).not.toBeNull();
    await user.click(views.getByRole("button", { name: "编辑内容" }));
    fireEvent.change(screen.getByLabelText("提示词内容"), { target: { value: "line\n".repeat(1000) + "line" } });
    await user.click(views.getByRole("button", { name: "对比当前生效" }));
    expect(screen.getByText(limit)).toBeVisible();
  });

  it("duplicates the active prompt into a fresh draft without changing the original", async () => {
    const user = userEvent.setup();
    const run = vi.fn().mockResolvedValue(true);
    render(<PromptsPanel agent="claude" prompts={prompts} busy={false} run={run} />);
    const original = within(screen.getByText("论文写作").closest("li")!);
    await user.click(original.getByRole("button", { name: "复制一份" }));
    expect(screen.getByLabelText("提示词名称")).toHaveValue("论文写作（副本）");
    expect(screen.getByLabelText("提示词内容")).toHaveValue("学术语气");
    expect(original.getByText("使用中")).toBeVisible();
    expect(run).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(run).toHaveBeenCalledWith("prompt-save", { promptId: undefined, name: "论文写作（副本）", content: "学术语气" });
  });

  it("copies a versioned full library even with a status filter applied", async () => {
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue(undefined);
    try {
      render(<PromptsPanel agent="codex" prompts={prompts} busy={false} run={vi.fn()} />);
      await user.click(screen.getByRole("button", { name: "未启用" }));
      await user.click(screen.getByRole("button", { name: "导出提示词库 (JSON)" }));
      const json = JSON.parse(writeText.mock.calls[0][0]);
      expect(json).toEqual({ schemaVersion: 1, agent: "codex", exportedAt: expect.any(String), prompts });
      expect(Number.isNaN(Date.parse(json.exportedAt))).toBe(false);
      expect(screen.getByRole("status")).toHaveTextContent("已复制到剪贴板");
    } finally {
      writeText.mockRestore();
    }
  });

  it("falls back to downloading the JSON library if clipboard access fails", async () => {
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("clipboard unavailable"));
    const createObjectURL = vi.fn<(blob: Blob) => string>(() => "blob:prompts");
    vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL, revokeObjectURL: vi.fn() }));
    let filename = "";
    const download = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      filename = this.download;
    });
    try {
      render(<PromptsPanel agent="claude" prompts={prompts} busy={false} run={vi.fn()} />);
      await user.click(screen.getByRole("button", { name: "导出提示词库 (JSON)" }));
      expect(screen.getByRole("status")).toHaveTextContent("已开始下载提示词库 JSON");
      expect(filename).toBe("jieshangai-prompts-claude.json");
      expect(createObjectURL.mock.calls[0][0].type).toBe("application/json");
    } finally {
      writeText.mockRestore();
      download.mockRestore();
      vi.unstubAllGlobals();
    }
  });

  it("reports invalid files and saves valid import entries in order as disabled drafts", async () => {
    const user = userEvent.setup();
    let completeFirst!: (saved: boolean) => void;
    const run = vi.fn()
      .mockImplementationOnce(() => new Promise<boolean>((resolve) => { completeFirst = resolve; }))
      .mockResolvedValueOnce(false)
      .mockResolvedValue(true);
    render(<PromptsPanel agent="codex" prompts={prompts} busy={false} run={run} />);
    await user.click(screen.getByRole("button", { name: "导入 JSON" }));
    const input = screen.getByLabelText("提示词库 JSON");
    const importButton = screen.getByRole("button", { name: "开始导入" });
    fireEvent.change(input, { target: { value: "{" } });
    await user.click(importButton);
    expect(screen.getByRole("alert")).toHaveTextContent("JSON 格式有误");
    fireEvent.change(input, { target: { value: '{"schemaVersion":2,"prompts":[]}' } });
    await user.click(importButton);
    expect(screen.getByRole("alert")).toHaveTextContent("需要版本 1");
    expect(run).not.toHaveBeenCalled();

    fireEvent.change(input, { target: { value: JSON.stringify({
      schemaVersion: 1,
      agent: "claude",
      exportedAt: new Date().toISOString(),
      prompts: [
        prompts[0],
        { name: " ", content: "" },
        { name: "超长", content: "汉".repeat(10_923) },
        { name: "内容类型", content: 7 },
        { name: "x".repeat(81), content: "" },
        { name: "空内容", content: "", enabled: true },
      ],
    }) } });
    await user.click(importButton);
    expect(run).toHaveBeenCalledTimes(1);
    expect(run).toHaveBeenCalledWith("prompt-save", { name: "论文写作", content: "学术语气" });
    expect(importButton).toBeDisabled();
    expect(screen.getByText("正在逐条保存…")).toBeVisible();
    await act(async () => completeFirst(true));
    expect(run).toHaveBeenNthCalledWith(2, "prompt-save", { name: "空内容", content: "" });
    expect(screen.getByText("已导入 1 条 · 无效 4 条 · 保存失败 1 条")).toBeVisible();
    expect(screen.getByText(/第 3 条 超长 · 内容超过 32 KiB/)).toBeVisible();
    expect(screen.getByText(/第 4 条 内容类型 · 内容必须是文本/)).toBeVisible();
    expect(screen.getByText(/第 5 条 .*名称最多 80 个字符/)).toBeVisible();
    await user.click(screen.getByRole("button", { name: "重试失败条目" }));
    await waitFor(() => expect(screen.getByText("已导入 2 条 · 无效 4 条 · 保存失败 0 条")).toBeVisible());
    expect(run).toHaveBeenCalledTimes(3);
    expect(run).toHaveBeenLastCalledWith("prompt-save", { name: "空内容", content: "" });
  });

  it("stops dispatching imports when the assistant panel unmounts", async () => {
    const user = userEvent.setup();
    let complete!: (saved: boolean) => void;
    const run = vi.fn().mockImplementation(() => new Promise<boolean>((resolve) => { complete = resolve; }));
    const { unmount } = render(<PromptsPanel agent="claude" prompts={[]} busy={false} run={run} />);
    await user.click(screen.getByRole("button", { name: "导入 JSON" }));
    fireEvent.change(screen.getByLabelText("提示词库 JSON"), {
      target: { value: JSON.stringify({ schemaVersion: 1, prompts }) },
    });
    await user.click(screen.getByRole("button", { name: "开始导入" }));
    expect(run).toHaveBeenCalledTimes(1);
    unmount();
    await act(async () => complete(true));
    expect(run).toHaveBeenCalledTimes(1);
  });

  it("keeps a new assistant's import running when a cancelled batch finishes", async () => {
    const user = userEvent.setup();
    let finishOld!: (saved: boolean) => void;
    let finishNew!: (saved: boolean) => void;
    const oldRun = vi.fn().mockImplementation(() => new Promise<boolean>((resolve) => { finishOld = resolve; }));
    const newRun = vi.fn().mockImplementation(() => new Promise<boolean>((resolve) => { finishNew = resolve; }));
    const { rerender } = render(<PromptsPanel agent="claude" prompts={[]} busy={false} run={oldRun} />);
    await user.click(screen.getByRole("button", { name: "导入 JSON" }));
    const json = screen.getByLabelText("提示词库 JSON");
    fireEvent.change(json, { target: { value: JSON.stringify({ schemaVersion: 1, prompts }) } });
    const start = screen.getByRole("button", { name: "开始导入" });
    await user.click(start);
    expect(oldRun).toHaveBeenCalledTimes(1);

    rerender(<PromptsPanel agent="codex" prompts={[]} busy={false} run={newRun} />);
    fireEvent.change(json, { target: { value: JSON.stringify({ schemaVersion: 1, prompts: [prompts[1]] }) } });
    await user.click(start);
    expect(newRun).toHaveBeenCalledTimes(1);
    await act(async () => finishOld(false));
    expect(oldRun).toHaveBeenCalledTimes(1);
    expect(screen.getByText("正在逐条保存…")).toBeVisible();
    expect(screen.queryByText(/保存失败/)).not.toBeInTheDocument();
    await act(async () => finishNew(true));
    expect(screen.getByText("已导入 1 条 · 无效 0 条 · 保存失败 0 条")).toBeVisible();
  });
});

describe("prompt library and diff utilities", () => {
  it("accepts the exact 32 KiB limit and preserves an 80-code-point name", () => {
    const draft = { name: "😀".repeat(80), content: "😀".repeat(8192) };
    expect(parsePromptLibrary(JSON.stringify({ schemaVersion: 1, prompts: [draft, null] }))).toEqual([
      { row: 1, draft }, { row: 2, name: "", error: "条目必须是对象" },
    ]);
  });

  it("keeps the original export and offers a lossless split for large external edits", () => {
    const source = { ...prompts[0], name: "长".repeat(80), content: "a".repeat(32767) + "🌍\r\n汉".repeat(5000) };
    const library = [source, prompts[1]];
    render(<PromptsPanel agent="claude" prompts={library} busy={false} run={vi.fn()} />);
    expect(screen.getByText(/1 条提示词超过 32 KiB/)).toBeVisible();
    expect(screen.getByRole("button",{name:"分段导出 JSON"})).toBeEnabled();
    expect(JSON.parse(serializePromptLibrary("claude",library)).prompts[0].content).toBe(source.content);
    const parts = splitPromptLibrary(library);
    expect(parts.at(-1)).toEqual(prompts[1]);
    const entries=parsePromptLibrary(serializePromptLibrary("claude",parts));
    expect(entries.every(entry=>"draft" in entry)).toBe(true);
    expect(parts.slice(0,-1).map(p=>p.content).join("")).toBe(source.content);
    expect(parts.slice(0,-1).every(p=>!p.enabled && Array.from(p.name).length<=80)).toBe(true);
  });

  it("preserves exact line endings and aligns an unchanged line inside a large rewrite", () => {
    const before = "旧\n".repeat(400) + "保留\n" + "甲\r\n".repeat(400) + "结尾";
    const after = "新\n".repeat(400) + "保留\n" + "甲\n".repeat(400) + "结尾\n";
    const diff = diffPromptLines(before, after);
    expect(diff.filter((line) => line.type === "same")).toEqual([{ type: "same", text: "保留\n" }]);
    expect(diff.filter((line) => line.type !== "added").map((line) => line.text).join("")).toBe(before);
    expect(diff.filter((line) => line.type !== "removed").map((line) => line.text).join("")).toBe(after);
  });
});
