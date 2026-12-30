import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { SkillsPanel } from "@/components/SkillsPanel";
import type { RemoteSkillsCatalog, Skill } from "@/lib/desktop";

const skills: Skill[] = [
  { dir: "paper", name: "论文写作", description: "学术语气", enabled: true, managed: true },
  { dir: "sheet", name: "表格", enabled: false, managed: true },
  { dir: "mine", name: "自己的", enabled: true, managed: false },
  { dir: "clash", name: "冲突", enabled: false, managed: true, conflict: true },
];

describe("SkillsPanel", () => {
  it("names the target directory per assistant", () => {
    const { unmount } = render(<SkillsPanel agent="claude" skills={[]} busy={false} run={vi.fn()} />);
    expect(screen.getAllByText(/~\/\.claude\/skills/).length).toBeGreaterThan(0);
    unmount();
    render(<SkillsPanel agent="codex" skills={[]} busy={false} run={vi.fn()} />);
    expect(screen.getAllByText(/~\/\.codex\/skills/).length).toBeGreaterThan(0);
  });

  it("imports from a zip through the native picker without sending a path", async () => {
    const run = vi.fn().mockResolvedValue(true);
    render(<SkillsPanel agent="codex" skills={[]} busy={false} run={run} />);
    await userEvent.click(screen.getByRole("button", { name: "从 ZIP 导入" }));
    expect(run).toHaveBeenLastCalledWith("skill-import-zip", "");
  });

  it("explains a folder that cannot be managed instead of offering a failing button", () => {
    render(
      <SkillsPanel
        agent="claude"
        skills={[{ dir: "link", name: "链接的", enabled: true, managed: false, unsupported: "这是链接文件夹，暂不支持纳入管理" }]}
        busy={false}
        run={vi.fn()}
      />,
    );
    expect(screen.getByText("这是链接文件夹，暂不支持纳入管理")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "纳入管理 · 链接的" })).toBeNull();
  });

  it("sends the folder name and only offers delete for disabled managed skills", async () => {
    const run = vi.fn().mockResolvedValue(true);
    render(<SkillsPanel agent="claude" skills={skills} busy={false} run={run} />);
    expect(screen.getByText("学术语气")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "删除 · 论文写作" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "停用 · 论文写作" }));
    expect(run).toHaveBeenLastCalledWith("skill-disable", "paper");
    await userEvent.click(screen.getByRole("button", { name: "启用 · 表格" }));
    expect(run).toHaveBeenLastCalledWith("skill-enable", "sheet");
    await userEvent.click(screen.getByRole("button", { name: "删除 · 表格" }));
    expect(run).not.toHaveBeenLastCalledWith("skill-delete", "sheet");
    await userEvent.click(screen.getByRole("button", { name: "启用 · 表格" }));
    expect(screen.queryByRole("button", { name: "确认删除" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "删除 · 表格" }));
    await userEvent.click(screen.getByRole("button", { name: "确认删除" }));
    expect(run).toHaveBeenLastCalledWith("skill-delete", "sheet");
    await userEvent.click(screen.getByRole("button", { name: "纳入管理 · 自己的" }));
    expect(run).toHaveBeenLastCalledWith("skill-import", "mine");
    expect(screen.getByRole("button", { name: "启用 · 冲突" })).toBeDisabled();
  });

  it("renders the official Skill Store with one-click install, copy command, and locked recharge actions", async () => {
    const run = vi.fn().mockResolvedValue(true);
    const onRecharge = vi.fn();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    const catalog: RemoteSkillsCatalog = {
      categories: [
        { id: "literature", label: "文献调研" },
        { id: "figure", label: "科研绘图" },
      ],
      items: [
        {
          id: 1,
          slug: "lit-helper",
          title: "文献综述助手",
          category: "literature",
          tier: "free",
          summary: "自动梳理文献脉络",
          supported_agents: ["claude", "codex"],
          install_command: "npx skills add lab/lit-helper",
          has_install_command: true,
          has_zip: true,
          zip_size_bytes: 2048,
          zip_sha256: "abc",
          has_preset: false,
          unlocked: true,
          install_count: 25,
          sort_order: 1,
          updated_at: 1,
        },
        {
          id: 2,
          slug: "paper",
          title: "论文写作",
          category: "literature",
          tier: "free",
          summary: "已在本地安装",
          supported_agents: ["claude"],
          has_zip: true,
          zip_size_bytes: 1024,
          zip_sha256: "def",
          has_preset: false,
          unlocked: true,
          install_count: 180,
          sort_order: 2,
          updated_at: 1,
        },
        {
          id: 3,
          slug: "nature-plot",
          title: "Nature 科研配色绘图",
          category: "figure",
          tier: "premium",
          summary: "期刊级矢量图模板",
          supported_agents: ["codex"],
          has_zip: true,
          zip_size_bytes: 4096,
          zip_sha256: "ghi",
          has_preset: false,
          unlocked: false,
          install_count: 420,
          sort_order: 3,
          updated_at: 1,
        },
      ],
      entitlement: {
        authenticated: true,
        paid_fen: 0,
        threshold_fen: 3000,
        is_team_member: false,
        premium_unlocked: false,
      },
    };

    render(
      <SkillsPanel
        agent="claude"
        skills={skills}
        busy={false}
        run={run}
        catalog={catalog}
        connected={true}
        onRecharge={onRecharge}
      />,
    );

    expect(screen.getByText("官方 Skill 广场")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "精品 Skill 解锁进度" })).toHaveTextContent("累计充值满 ¥30");
    expect(screen.getByText("已安装")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "一键安装 · 论文写作" })).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "一键安装 · 文献综述助手" }));
    expect(run).toHaveBeenCalledWith("skill-install-remote", "lit-helper");

    await userEvent.click(screen.getByRole("button", { name: "复制命令 · 文献综述助手" }));
    expect(writeText).toHaveBeenCalledWith("npx skills add lab/lit-helper");

    expect(screen.getByText("不支持 Claude Code")).toBeVisible();
    expect(screen.queryByRole("button", { name: "去充值解锁 · Nature 科研配色绘图" })).toBeNull();
    expect(onRecharge).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "科研绘图" }));
    expect(screen.getByText("Nature 科研配色绘图")).toBeInTheDocument();
    expect(screen.queryByText("文献综述助手")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "全部" }));
    await userEvent.click(screen.getByRole("button", { name: "热门" }));
    expect(screen.getByText("#1")).toBeInTheDocument();
    expect(screen.getByText("420 次")).toBeInTheDocument();
  });

  it("searches the local and official libraries with one query and filters local status independently", async () => {
    const user = userEvent.setup();
    const catalog: RemoteSkillsCatalog = {
      categories: [{ id: "research", label: "学术" }],
      items: [{
        id: 1, slug: "research-notes", title: "研究笔记", category: "research", tier: "free",
        summary: "按主题组织资料", supported_agents: ["claude"], has_zip: true, zip_size_bytes: 100,
        zip_sha256: "digest", has_preset: false, unlocked: true, sort_order: 1, updated_at: 1,
      }],
      entitlement: { authenticated: true, paid_fen: 0, threshold_fen: 0, is_team_member: false, premium_unlocked: true },
    };
    render(<SkillsPanel agent="claude" skills={skills} busy={false} run={vi.fn()} catalog={catalog} />);
    const search = screen.getByRole("searchbox", { name: "搜索 Skills" });
    const status = within(screen.getByRole("radiogroup", { name: "本地 Skill 状态筛选" }));
    await user.type(search, "学术");
    expect(screen.getByText("论文写作")).toBeVisible();
    expect(screen.getByText("研究笔记")).toBeVisible();
    expect(screen.queryByText("表格")).toBeNull();

    await user.click(status.getByRole("radio", { name: "未启用" }));
    expect(screen.getByText("没有匹配的本地 Skill")).toBeVisible();
    expect(screen.getByText("研究笔记")).toBeVisible();
    await user.clear(search);
    expect(screen.getByText("表格")).toBeVisible();
    expect(screen.queryByRole("button", { name: "启用 · 冲突" })).toBeNull();
    await user.type(search, "SHEET");
    expect(screen.getByText("表格")).toBeVisible();
    expect(screen.queryByText("研究笔记")).toBeNull();
    await user.clear(search);
    await user.type(search, "research-notes");
    const official = within(screen.getByRole("region", { name: "官方 Skill 广场" }));
    await user.click(official.getByRole("button", { name: "详情 · 研究笔记" }));
    const details = within(official.getByRole("region", { name: "研究笔记 详情" }));
    expect(details.getByText("~/.claude/skills/research-notes")).toBeVisible();
    expect(details.getByText("按主题组织资料")).toBeVisible();

    await user.clear(search);
    await user.click(status.getByRole("radio", { name: "冲突" }));
    expect(screen.getByRole("button", { name: "启用 · 冲突" })).toBeDisabled();
    expect(screen.queryByText("表格")).toBeNull();
    await user.click(status.getByRole("radio", { name: "未由接上AI 管理" }));
    expect(screen.getByText("自己的")).toBeVisible();
    expect(screen.queryByText("论文写作")).toBeNull();
    await user.click(status.getByRole("radio", { name: "已启用" }));
    expect(screen.getByText("论文写作")).toBeVisible();
    expect(screen.queryByText("自己的")).toBeNull();
  });

  it("shows provenance, full descriptions, exact conflict recovery and the ZIP checklist", async () => {
    const user = userEvent.setup();
    const hosted = { ...skills[0], source: "remote" };
    const imported: Skill = { ...skills[1], origin: "claude", description: "整理列名。\n检查缺失值和重复项。" };
    render(<SkillsPanel agent="codex" skills={[hosted, imported, ...skills.slice(2)]} busy={false} run={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: "详情 · 论文写作" }));
    expect(screen.getByRole("region", { name: "论文写作 详情" })).toHaveTextContent("官方广场 · 由接上AI 管理");
    await user.click(screen.getByRole("button", { name: "详情 · 表格" }));
    const details = within(screen.getByRole("region", { name: "表格 详情" }));
    expect(details.getByText("从 Claude Code 导入 · 由接上AI 管理")).toBeVisible();
    expect(details.getByText("~/.jieshangai/skills/files/sheet")).toBeVisible();
    expect(details.getByText("整理列名。 检查缺失值和重复项。")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "详情 · 自己的" }));
    expect(screen.getByRole("region", { name: "自己的 详情" })).toHaveTextContent("未由接上AI 管理");
    await user.click(screen.getByRole("button", { name: "详情 · 冲突" }));
    const conflict = within(screen.getByRole("region", { name: "冲突 详情" }));
    expect(conflict.getAllByText("~/.codex/skills/clash")).toHaveLength(2);
    expect(conflict.getByText(/先将现有文件或文件夹移到助手的 Skills 目录之外/)).toBeVisible();
    expect(conflict.getByText(/重新打开 Skills 页面/)).toHaveTextContent("点击「启用」");

    const checklist = screen.getByText("导入要求");
    await user.click(checklist);
    expect(checklist.closest("details")).toHaveAttribute("open");
    expect(within(checklist.closest("details")!).getByText("SKILL.md")).toBeVisible();
    expect(within(checklist.closest("details")!).getByText(/放在最外层/)).toBeVisible();
  });

  it("enables selected managed skills sequentially and continues after an item fails", async () => {
    const user = userEvent.setup();
    const more: Skill[] = [
      ...skills,
      { dir: "charts", name: "绘图", enabled: false, managed: true },
      { dir: "cite", name: "引用", enabled: false, managed: true },
    ];
    let finishFirst!: (success: boolean) => void;
    const run = vi.fn()
      .mockImplementationOnce(() => new Promise<boolean>((resolve) => { finishFirst = resolve; }))
      .mockResolvedValue(true);
    render(<SkillsPanel agent="claude" skills={more} busy={false} run={run} />);
    expect(screen.queryByRole("checkbox", { name: "选择 自己的" })).toBeNull();
    expect(screen.queryByRole("checkbox", { name: "选择 冲突" })).toBeNull();
    for (const name of ["表格", "绘图", "引用", "论文写作"]) {
      await user.click(screen.getByRole("checkbox", { name: `选择 ${name}` }));
    }
    await user.click(screen.getByRole("button", { name: "批量启用" }));
    const progress = within(screen.getByRole("region", { name: "Skill 批量操作结果" }));
    expect(progress.getByRole("status")).toHaveTextContent("已处理 0/3 · 正在处理「表格」");
    expect(progress.getByRole("progressbar")).toHaveAttribute("max", "3");
    expect(run.mock.calls).toEqual([["skill-enable", "sheet"]]);
    expect(screen.getByRole("button", { name: "批量停用" })).toBeDisabled();
    await act(async () => finishFirst(false));
    await waitFor(() => expect(progress.getByRole("status")).toHaveTextContent("成功 2 项 · 失败 1 项"));
    expect(run.mock.calls).toEqual([["skill-enable", "sheet"], ["skill-enable", "charts"], ["skill-enable", "cite"]]);
    expect(progress.getByText("表格 · 失败")).toBeVisible();
    expect(progress.getByText("绘图 · 成功")).toBeVisible();
    expect(progress.getByText("引用 · 成功")).toBeVisible();
    expect(screen.getByRole("checkbox", { name: "选择 表格" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "选择 绘图" })).not.toBeChecked();
  });

  it("disables only selected enabled skills and stops before starting the next item", async () => {
    const user = userEvent.setup();
    const more: Skill[] = [...skills, { dir: "charts", name: "绘图", enabled: true, managed: true }];
    let finishFirst!: (success: boolean) => void;
    const run = vi.fn()
      .mockImplementationOnce(() => new Promise<boolean>((resolve) => { finishFirst = resolve; }))
      .mockResolvedValue(true);
    const { rerender } = render(<SkillsPanel agent="claude" skills={more} busy={false} run={run} />);
    for (const name of ["论文写作", "绘图", "表格"]) {
      await user.click(screen.getByRole("checkbox", { name: `选择 ${name}` }));
    }
    await user.click(screen.getByRole("button", { name: "批量停用" }));
    rerender(<SkillsPanel agent="claude" skills={more} busy run={run} />);
    const progress = within(screen.getByRole("region", { name: "Skill 批量操作结果" }));
    expect(run.mock.calls).toEqual([["skill-disable", "paper"]]);
    await user.click(progress.getByRole("button", { name: "停止" }));
    expect(progress.getByRole("status")).toHaveTextContent("正在停止，等待「论文写作」完成");
    await act(async () => finishFirst(true));
    expect(progress.getByRole("status")).toHaveTextContent("已停止 · 成功 1 项 · 失败 0 项 · 未执行 1 项");
    expect(progress.getByText("论文写作 · 成功")).toBeVisible();
    expect(progress.getByText("绘图 · 未执行")).toBeVisible();
    expect(run).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("checkbox", { name: "选择 绘图" })).toBeChecked();

    rerender(<SkillsPanel agent="claude" skills={more} busy={false} run={run} />);
    await user.click(screen.getByRole("button", { name: "批量停用" }));
    expect(run).toHaveBeenLastCalledWith("skill-disable", "charts");
    expect(progress.getByRole("status")).toHaveTextContent("批量停用完成 · 成功 1 项 · 失败 0 项");
  });

  it("stops dispatching batch actions when the assistant panel unmounts", async () => {
    const user = userEvent.setup();
    const more: Skill[] = [...skills, { dir: "charts", name: "绘图", enabled: false, managed: true }];
    let complete!: (success: boolean) => void;
    const run = vi.fn()
      .mockImplementationOnce(() => new Promise<boolean>((resolve) => { complete = resolve; }))
      .mockResolvedValue(true);
    const { unmount } = render(<SkillsPanel agent="claude" skills={more} busy={false} run={run} />);
    await user.click(screen.getByRole("checkbox", { name: "选择 表格" }));
    await user.click(screen.getByRole("checkbox", { name: "选择 绘图" }));
    await user.click(screen.getByRole("button", { name: "批量启用" }));
    expect(run).toHaveBeenCalledTimes(1);
    unmount();
    await act(async () => complete(true));
    expect(run).toHaveBeenCalledTimes(1);
  });

  it("does not resume an old batch or publish its results after switching away and back", async () => {
    const user = userEvent.setup();
    const oldSkills: Skill[] = [...skills, { dir: "charts", name: "绘图", enabled: true, managed: true }];
    let complete!: (success: boolean) => void;
    const run = vi.fn().mockImplementationOnce(() => new Promise<boolean>((resolve) => { complete = resolve; }));
    const props = { skills: oldSkills, busy: false, run };
    const { rerender } = render(<SkillsPanel agent="claude" {...props} />);
    await user.click(screen.getByRole("checkbox", { name: "选择 论文写作" }));
    await user.click(screen.getByRole("checkbox", { name: "选择 绘图" }));
    await user.click(screen.getByRole("button", { name: "批量停用" }));
    expect(run.mock.calls).toEqual([["skill-disable", "paper"]]);

    rerender(<SkillsPanel agent="codex" {...props} />);
    rerender(<SkillsPanel agent="claude" {...props} />);
    await user.click(screen.getByRole("checkbox", { name: "选择 论文写作" }));
    await act(async () => complete(true));
    expect(run.mock.calls).toEqual([["skill-disable", "paper"]]);
    expect(screen.getByRole("checkbox", { name: "选择 论文写作" })).toBeChecked();
    expect(screen.queryByRole("region", { name: "Skill 批量操作结果" })).not.toBeInTheDocument();
  });
});
