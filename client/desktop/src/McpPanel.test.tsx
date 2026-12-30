import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { McpPanel } from "./components/McpPanel";
import type { McpInput, McpServer } from "./lib/desktop";
import { formatMcpExportSnippet, validateMcpSaveSize } from "./lib/mcp-import";

const servers: McpServer[] = [
  { id: "m-1", name: "filesystem", type: "stdio", command: "npx", args: ["-y", "fs"], env: { TOKEN: "" }, enabled: true },
  { id: "ext:mine", name: "mine", type: "http", url: "https://x", enabled: true, external: true },
];
const largeArgs = Array.from({ length: 64 }, () => '"'.repeat(2048));

describe("McpPanel", () => {
  it("names the target file and leaves external servers read-only", () => {
    render(<McpPanel agent="codex" servers={servers} busy={false} run={vi.fn()} />);
    expect(screen.getByText(/config\.toml/)).toBeInTheDocument();
    expect(screen.getByText("外部")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "停用 · filesystem" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "停用 · mine" })).not.toBeInTheDocument();
  });

  it("disables an enabled server by id", async () => {
    const run = vi.fn().mockResolvedValue(true);
    render(<McpPanel agent="claude" servers={servers} busy={false} run={run} />);
    await userEvent.click(screen.getByRole("button", { name: "停用 · filesystem" }));
    expect(run).toHaveBeenCalledWith("mcp-disable", { promptId: "m-1" });
  });

  it("saves a local command server with arguments and env", async () => {
    const run = vi.fn().mockResolvedValue(true);
    render(<McpPanel agent="claude" servers={[]} busy={false} run={run} />);
    await userEvent.click(screen.getByRole("button", { name: "添加 MCP 服务" }));
    await userEvent.type(screen.getByLabelText("名称"), "db");
    await userEvent.type(screen.getByLabelText("命令"), "uvx");
    await userEvent.type(screen.getByLabelText("参数（每行一个）"), "mcp-db{enter}--ro");
    await userEvent.type(screen.getByLabelText("环境变量（每行一个 名称=值）"), "KEY=abc");
    await userEvent.click(screen.getByRole("button", { name: "保存" }));
    expect(run).toHaveBeenCalledWith("mcp-save", {
      mcp: { id: "", name: "db", type: "stdio", command: "uvx", args: ["mcp-db", "--ro"], env: { KEY: "abc" } },
    });
  });

  it("rejects an env line without a value separator", async () => {
    const run = vi.fn();
    render(<McpPanel agent="claude" servers={[]} busy={false} run={run} />);
    await userEvent.click(screen.getByRole("button", { name: "添加 MCP 服务" }));
    await userEvent.type(screen.getByLabelText("名称"), "db");
    await userEvent.type(screen.getByLabelText("命令"), "uvx");
    await userEvent.type(screen.getByLabelText("环境变量（每行一个 名称=值）"), "BROKEN");
    await userEvent.click(screen.getByRole("button", { name: "保存" }));
    expect(screen.getByRole("alert")).toHaveTextContent("名称=值");
    expect(run).not.toHaveBeenCalled();
  });

  it("imports a standard mcpServers JSON snippet and warns when Claude is running", async () => {
    const run = vi.fn().mockResolvedValue(true);
    render(<McpPanel agent="claude" servers={[]} busy={false} claudeRunning run={run} />);
    expect(screen.getByText("检测到 Claude Code 正在运行")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "从 JSON 导入" }));
    const jsonBox = screen.getByLabelText(/粘贴标准 MCP JSON/);
    await userEvent.click(jsonBox);
    await userEvent.paste('{"mcpServers":{"fetch":{"command":"uvx","args":["mcp-server-fetch"]}}}');
    await userEvent.click(screen.getByRole("button", { name: "解析并填充表单" }));

    expect(screen.getByLabelText("名称")).toHaveValue("fetch");
    expect(screen.getByLabelText("命令")).toHaveValue("uvx");
    await userEvent.click(screen.getByRole("button", { name: "保存" }));
    expect(run).toHaveBeenCalledWith("mcp-save", {
      mcp: { id: "", name: "fetch", type: "stdio", command: "uvx", args: ["mcp-server-fetch"], env: {} },
    });
  });

  it("reviews mixed JSON and saves only selected valid rows in sequence, with retry after partial success", async () => {
    const user = userEvent.setup();
    let finishFirst!: (success: boolean) => void;
    const firstSave = new Promise<boolean>((resolve) => { finishFirst = resolve; });
    const run = vi.fn()
      .mockReturnValueOnce(firstSave)
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true);
    const args = ["  --flag  ", "", "line one\nline two", "文件"];

    render(<McpPanel agent="claude" servers={servers} busy={false} run={run} />);
    await user.click(screen.getByRole("button", { name: "从 JSON 导入" }));
    await user.click(screen.getByLabelText("粘贴标准 MCP JSON"));
    await user.paste(JSON.stringify({
      mcpServers: {
        local: { command: "node", args, env: { CONFIG: " first\nsecond " }, enabled: true },
        events: { type: "sse", serverUrl: "https://mcp.example.com/sse", headers: { Authorization: "Bearer test" } },
        broken: { command: "node", args: [{ nested: true }] },
        filesystem: { command: "node" },
        skipped: { command: "uvx" },
      },
    }));
    await user.click(screen.getByRole("button", { name: "预览导入" }));

    const preview = within(screen.getByRole("group", { name: "导入预览" }));
    expect(preview.getByText("已忽略字段 enabled。")).toBeInTheDocument();
    expect(preview.getByText(/args 的第 1 项必须是有效字符串/)).toBeInTheDocument();
    expect(preview.getByText("已有同名服务。")).toBeInTheDocument();
    expect(preview.getByRole("checkbox", { name: "选择导入 · broken" })).toBeDisabled();
    expect(preview.getByRole("checkbox", { name: "选择导入 · filesystem" })).toBeDisabled();
    expect(run).not.toHaveBeenCalled();
    await user.click(preview.getByRole("checkbox", { name: "选择导入 · skipped" }));
    await user.click(preview.getByRole("button", { name: "导入所选（2）" }));

    expect(run).toHaveBeenCalledTimes(1);
    expect(run).toHaveBeenCalledWith("mcp-save", {
      mcp: { id: "", name: "local", type: "stdio", command: "node", args, env: { CONFIG: " first\nsecond " } },
    });
    expect(preview.getByRole("button", { name: "导入所选（2）" })).toBeDisabled();
    await act(async () => finishFirst(true));
    const remote: McpInput = {
      id: "", name: "events", type: "sse", url: "https://mcp.example.com/sse", headers: { Authorization: "Bearer test" },
    };
    expect(run).toHaveBeenNthCalledWith(2, "mcp-save", { mcp: remote });
    expect(preview.getByRole("status")).toHaveTextContent("导入成功 1 项，失败 1 项。");
    expect(preview.getByRole("checkbox", { name: "选择导入 · local" })).toBeDisabled();

    await user.click(preview.getByRole("button", { name: "导入所选（1）" }));
    expect(run).toHaveBeenCalledTimes(3);
    expect(run).toHaveBeenNthCalledWith(3, "mcp-save", { mcp: remote });
    expect(preview.getByRole("status")).toHaveTextContent("导入成功 2 项，失败 0 项。");
  });

  it.each(["unmount", "assistant switch"])("stops an in-flight batch after %s", async (transition) => {
    const user = userEvent.setup();
    let finish!: (saved: boolean) => void;
    const run = vi.fn().mockImplementation(() => new Promise<boolean>((resolve) => { finish = resolve; }));
    const props = { servers: [], busy: false, run };
    const { rerender, unmount } = render(<McpPanel agent="claude" {...props} />);
    await user.click(screen.getByRole("button", { name: "从 JSON 导入" }));
    fireEvent.change(screen.getByLabelText("粘贴标准 MCP JSON"), {
      target: { value: JSON.stringify({ first: { command: "uvx" }, second: { command: "npx" } }) },
    });
    await user.click(screen.getByRole("button", { name: "预览导入" }));
    await user.click(screen.getByRole("button", { name: "导入所选（2）" }));
    expect(run).toHaveBeenCalledTimes(1);

    if (transition === "unmount") unmount();
    else rerender(<McpPanel agent="codex" {...props} />);
    await act(async () => finish(true));

    expect(run).toHaveBeenCalledTimes(1);
    expect(screen.queryByText(/导入成功|正在依次保存/)).not.toBeInTheDocument();
    if (transition === "assistant switch") expect(screen.getByRole("button", { name: "预览导入" })).toBeEnabled();
  });

  it("marks oversized requests in the import preview and only sends valid entries", async () => {
    const run = vi.fn().mockResolvedValue(true);
    const user = userEvent.setup();
    render(<McpPanel agent="claude" servers={[]} busy={false} run={run} />);
    await user.click(screen.getByRole("button", { name: "从 JSON 导入" }));
    fireEvent.change(screen.getByLabelText("粘贴标准 MCP JSON"), {
      target: { value: JSON.stringify({ large: { command: "npm", args: largeArgs }, small: { command: "uvx" } }) },
    });
    await user.click(screen.getByRole("button", { name: "预览导入" }));

    expect(screen.getByText(/保存请求超过 256 KiB/)).toBeVisible();
    expect(screen.getByRole("checkbox", { name: "选择导入 · large" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "导入所选（1）" }));
    expect(run).toHaveBeenCalledTimes(1);
    expect(run).toHaveBeenCalledWith("mcp-save", { mcp: { id: "", name: "small", type: "stdio", command: "uvx", args: [], env: {} } });
  });

  it("rejects a manually entered oversized request before saving", async () => {
    const run = vi.fn().mockResolvedValue(true);
    const user = userEvent.setup();
    render(<McpPanel agent="codex" servers={[]} busy={false} run={run} />);
    await user.click(screen.getByRole("button", { name: "添加 MCP 服务" }));
    await user.type(screen.getByLabelText("名称"), "large");
    await user.type(screen.getByLabelText("命令"), "uvx");
    const args = screen.getByLabelText("参数（每行一个）");
    fireEvent.change(args, { target: { value: largeArgs.join("\n") } });
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(screen.getByRole("alert")).toHaveTextContent("保存请求超过 256 KiB");
    expect(run).not.toHaveBeenCalled();
    fireEvent.change(args, { target: { value: "mcp-server-fetch" } });
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(run).toHaveBeenCalledTimes(1);
  });

  it("combines case-insensitive name, command and URL search with transport and status filters", async () => {
    const user = userEvent.setup();
    render(
      <McpPanel
        agent="claude"
        servers={[
          ...servers,
          { id: "events", name: "events", type: "sse", url: "https://stream.example/sse", enabled: false, conflict: true },
        ]}
        busy={false}
        run={vi.fn()}
      />,
    );

    const search = screen.getByRole("searchbox", { name: "搜索 MCP 服务" });
    await user.type(search, "NPX");
    expect(screen.getByText("filesystem")).toBeInTheDocument();
    expect(screen.queryByText("mine")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "远程 HTTP/SSE" }));
    expect(screen.getByText("没有符合搜索条件的服务")).toBeInTheDocument();
    await user.clear(search);
    expect(screen.getByText("mine")).toBeInTheDocument();
    expect(screen.getByText("events")).toBeInTheDocument();
    expect(screen.queryByText("filesystem")).not.toBeInTheDocument();
    await user.type(search, "STREAM.EXAMPLE");
    expect(screen.getByText("events")).toBeInTheDocument();
    expect(screen.queryByText("mine")).not.toBeInTheDocument();
    await user.clear(search);
    await user.click(screen.getByRole("button", { name: "冲突" }));
    expect(screen.getByText("events")).toBeInTheDocument();
    expect(screen.queryByText("mine")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "已启用" }));
    expect(screen.getByText("mine")).toBeInTheDocument();
    expect(screen.queryByText("events")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "本地 stdio" }));
    expect(screen.getByText("filesystem")).toBeInTheDocument();
    expect(screen.queryByText("mine")).not.toBeInTheDocument();
    await user.type(search, "filesystem");
    expect(screen.getByText("filesystem")).toBeInTheDocument();
  });

  it("prefills a preset and waits for Save before creating the draft", async () => {
    const user = userEvent.setup();
    const run = vi.fn().mockResolvedValue(true);
    render(<McpPanel agent="codex" servers={[]} busy={false} run={run} />);

    // With no servers yet, the templates start open.
    const presets = screen.getByRole("button", { name: "精选模板" });
    expect(presets).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("模板使用受限模式。请使用仅能读取所需表的数据库账号。")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^PostgreSQL/ }));
    expect(screen.getByLabelText("名称")).toHaveValue("postgres");
    expect(screen.getByLabelText("命令")).toHaveValue("uvx");
    expect(screen.getByLabelText("参数（每行一个）")).toHaveValue("postgres-mcp\n--access-mode=restricted");
    const env = screen.getByLabelText("环境变量（每行一个 名称=值）");
    expect(env).toHaveValue("DATABASE_URI=");
    expect(run).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(run).toHaveBeenCalledTimes(1);
    expect(run).toHaveBeenCalledWith("mcp-save", {
      mcp: {
        id: "", name: "postgres", type: "stdio", command: "uvx",
        args: ["postgres-mcp", "--access-mode=restricted"], env: { DATABASE_URI: "" },
      },
    });
  });

  it("clones a stdio server into a fresh draft with exact arguments and blank environment values", async () => {
    const user = userEvent.setup();
    const run = vi.fn().mockResolvedValue(true);
    const args = ["  spaced  ", "", "first\nsecond"];
    const source = { ...servers[0], args, env: { TOKEN: "original-token" }, cwd: "/tmp/project" };
    render(<McpPanel agent="claude" servers={[source]} busy={false} run={run} />);

    await user.click(screen.getByRole("button", { name: "复制一份 · filesystem" }));
    expect(screen.getByLabelText("名称")).toHaveValue("filesystem-copy");
    expect(screen.getByLabelText("参数（JSON 数组）")).toHaveValue(JSON.stringify(args, null, 2));
    expect(screen.getByLabelText("环境变量（每行一个 名称=值）")).toHaveValue("TOKEN=");
    expect(run).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(run).toHaveBeenCalledTimes(1);
    expect(run).toHaveBeenCalledWith("mcp-save", {
      mcp: {
        id: "", name: "filesystem-copy", type: "stdio", command: "npx",
        args, env: { TOKEN: "" }, cwd: "/tmp/project",
      },
    });
  });

  it("copies redacted snippets in both formats for all configured servers", async () => {
    const user = userEvent.setup();
    const run = vi.fn();
    const fixtures: McpServer[] = [
      { ...servers[0], env: { TOKEN: "private-env-value" } },
      {
        id: "remote", name: "remote", type: "http", url: "https://mcp.example.com/mcp",
        headers: { Authorization: "private-header-value" }, enabled: false,
      },
      { id: "ext:opaque", name: "opaque", type: "http", enabled: true, external: true },
    ];
    render(<McpPanel agent="codex" servers={fixtures} busy={false} run={run} />);
    await user.click(screen.getByRole("button", { name: "本地 stdio" }));
    await user.click(screen.getByRole("button", { name: "复制 Claude JSON" }));

    const json = await navigator.clipboard.readText();
    expect(JSON.parse(json)).toEqual({
      mcpServers: {
        filesystem: { type: "stdio", command: "npx", args: ["-y", "<REDACTED_ARG>"], env: { TOKEN: "<REDACTED_ENV_TOKEN>" } },
        remote: {
          type: "http", url: "https://mcp.example.com/mcp",
          headers: { Authorization: "<REDACTED_HEADER_AUTHORIZATION>" },
        },
      },
    });
    expect(screen.getByRole("status")).toHaveTextContent("已复制脱敏 Claude JSON");

    await user.click(screen.getByRole("button", { name: "复制 Codex TOML" }));
    const toml = await navigator.clipboard.readText();
    expect(toml).toContain('[mcp_servers.filesystem]\ncommand = "npx"\nargs = ["-y", "<REDACTED_ARG>"]');
    expect(toml).toContain('[mcp_servers.filesystem.env]\nTOKEN = "<REDACTED_ENV_TOKEN>"');
    expect(toml).toContain('[mcp_servers.remote]\nurl = "https://mcp.example.com/mcp"');
    expect(toml).toContain('[mcp_servers.remote.http_headers]\nAuthorization = "<REDACTED_HEADER_AUTHORIZATION>"');
    expect(toml).not.toMatch(/private-env-value|private-header-value|opaque/);
    expect(screen.getByRole("status")).toHaveTextContent("已复制脱敏 Codex TOML");
    expect(run).not.toHaveBeenCalled();
  });

  it("offers a redacted snippet for manual copying when the clipboard is unavailable", async () => {
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("permission denied"));
    try {
      render(
        <McpPanel
          agent="claude"
          servers={[{ ...servers[0], env: { TOKEN: "private-env-value" } }]}
          busy={false}
          run={vi.fn()}
        />,
      );
      await user.click(screen.getByRole("button", { name: "复制 Claude JSON" }));
      expect(screen.getByRole("status")).toHaveTextContent("无法访问剪贴板");
      const snippet = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "脱敏配置片段" });
      expect(snippet).toHaveAttribute("readonly");
      expect(snippet.value).toContain("<REDACTED_ENV_TOKEN>");
      expect(snippet.value).not.toContain("private-env-value");
    } finally {
      writeText.mockRestore();
    }
  });
});

it("checks the exact UTF-8 wire limit with JSON escaping and request metadata", () => {
  const args = [...largeArgs.slice(1), "中文"];
  const mcp: McpInput = { id: "", name: "limit", type: "stdio", command: "uvx", args, env: {} };
  const draft = { id: "0".repeat(64), action: "mcp-save", agent: "claude", mcp };
  const request = {
    ...draft,
    mcp: { ...mcp, url: "", headers: {}, cwd: "" },
    confirm: false, promptId: "", name: "", content: "", skillDir: "", skillZip: "",
    tier: "", model: "", mode: "", range: "", workDir: "", approval: "",
  };
  const remaining = 256 * 1024 - new TextEncoder().encode(JSON.stringify(request)).length;
  args[63] += '"'.repeat(Math.floor(remaining / 2)) + "x".repeat(remaining % 2);
  expect(validateMcpSaveSize(mcp)).toBeUndefined();
  args[63] += "x";
  expect(new TextEncoder().encode(JSON.stringify(draft)).length).toBeLessThan(256 * 1024);
  expect(validateMcpSaveSize(mcp)).toMatch(/超过 256 KiB/);
});

it("exports only known CLI arguments and static URL segments in both formats", () => {
  const safeArgs = ["-y", "--yes", "--stdio", "--read-only", "@modelcontextprotocol/server-filesystem", "@playwright/mcp@latest", "@upstash/context7-mcp", "mcp-server-fetch"];
  const privateArgs = ["session-abcd", "private=assignment", "--profile=account-private", "--credential", "mcp-server-private"];
  const paths = ["/Users/export-user/research", "/home/export-user/research", "C:\\Users\\export-user", "~/export-user", "--path=/tmp/export-user"];
  const opaquePath = "zy9puNsKd87Li42dkXlongID";
  const fixtures: McpServer[] = [
    {
      id: "local", name: "local", type: "stdio", command: "C:\\Users\\export-user\\uvx.exe", cwd: "~/export-user/research",
      args: [...safeArgs, ...privateArgs, ...paths], env: { API_KEY: "private-env-value" }, enabled: true,
    },
    {
      id: "remote", name: "remote", type: "http", enabled: true, headers: { Authorization: "private-header-value" },
      url: `https://private-user:private-pass@example.com/api/mcp/${opaquePath}/%70rivate-short?private-query=private-value#private-fragment`,
    },
  ];
  const json = formatMcpExportSnippet(fixtures, "claude-json");
  expect(JSON.parse(json).mcpServers.local).toMatchObject({
    command: "<LOCAL_PATH>", cwd: "<LOCAL_WORKDIR>",
    args: [...safeArgs, ...privateArgs.map(() => "<REDACTED_ARG>"), ...paths.map(() => "<LOCAL_PATH>")],
  });
  const toml = formatMcpExportSnippet(fixtures, "codex-toml");
  expect(toml).toContain('command = "<LOCAL_PATH>"');
  expect(toml).toContain('cwd = "<LOCAL_WORKDIR>"');
  for (const snippet of [json, toml]) {
    for (const secret of [...privateArgs, "export-user", opaquePath, "%70rivate-short", "private-short", "private-user", "private-pass", "private-query", "private-value", "private-fragment", "private-env-value", "private-header-value"]) {
      expect(snippet).not.toContain(secret);
    }
    expect(snippet).toContain("/api/mcp/%3CREDACTED_PATH_SEGMENT%3E");
  }
});

it("refuses to carry masked values to a new command and accepts replacement values", async () => {
  const run = vi.fn().mockResolvedValue(true);
  render(<McpPanel agent="codex" servers={[servers[0]]} busy={false} run={run} />);
  await userEvent.click(screen.getByRole("button", { name: /编辑.*filesystem/ }));
  fireEvent.change(screen.getByDisplayValue("npx"), { target: { value: "new-command" } });
  await userEvent.click(screen.getByRole("button", { name: "保存" }));
  expect(run).not.toHaveBeenCalled();
  expect(screen.getByText(/请重新填写环境变量/)).toBeVisible();
  fireEvent.change(screen.getByDisplayValue("TOKEN="), { target: { value: "TOKEN=new-key" } });
  await userEvent.click(screen.getByRole("button", { name: "保存" }));
  expect(run).toHaveBeenCalledOnce();
});

it("loads complete arguments on demand and refuses an unrelated or missing detail", async () => {
  const run = vi.fn().mockResolvedValue(true);
  const readDetail = vi.fn().mockResolvedValueOnce({ ...servers[0], id: "stale" }).mockResolvedValueOnce(servers[0]);
  const rows = [{ id: "m-1", name: "filesystem", type: "stdio", enabled: true, summaryOnly: true } as const];
  render(<McpPanel agent="codex" servers={rows} busy={false} run={run} readDetail={readDetail} />);
  await userEvent.click(screen.getByRole("button", { name: /编辑.*filesystem/ }));
  expect(await screen.findByText(/未能读取完整配置/)).toBeVisible();
  expect(screen.queryByDisplayValue("npx")).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: /编辑.*filesystem/ }));
  expect(await screen.findByDisplayValue("npx")).toBeVisible();
  await userEvent.click(screen.getByRole("button", { name: "保存" }));
  expect(run).toHaveBeenCalledWith("mcp-save", { mcp: { id: "m-1", name: "filesystem", type: "stdio", command: "npx", args: ["-y", "fs"], env: { TOKEN: "" } } });
});
