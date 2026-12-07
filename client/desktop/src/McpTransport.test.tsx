import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { McpPanel } from "@/components/McpPanel";
import type { McpServer } from "@/lib/desktop";
import { formatMcpExportSnippet, parseMcpImportJson } from "@/lib/mcp-import";

it("adds an SSE server with request headers", async () => {
  const run = vi.fn().mockResolvedValue(true);
  render(<McpPanel agent="claude" servers={[]} busy={false} run={run} />);
  await userEvent.click(screen.getByRole("button", { name: "添加 MCP 服务" }));
  await userEvent.type(screen.getByLabelText("名称"), "events");
  await userEvent.click(screen.getByRole("button", { name: "SSE" }));
  await userEvent.type(screen.getByLabelText("地址"), "https://mcp.example.com/sse");
  await userEvent.type(screen.getByLabelText("请求头（每行一个 名称=值）"), "X-Api-Key=k2");
  await userEvent.click(screen.getByRole("button", { name: "保存" }));
  expect(run).toHaveBeenLastCalledWith("mcp-save", {
    mcp: { id: "", name: "events", type: "sse", url: "https://mcp.example.com/sse", headers: { "X-Api-Key": "k2" } },
  });
});

it("adds a local command with a working directory", async () => {
  const run = vi.fn().mockResolvedValue(true);
  render(<McpPanel agent="codex" servers={[]} busy={false} run={run} />);
  await userEvent.click(screen.getByRole("button", { name: "添加 MCP 服务" }));
  await userEvent.type(screen.getByLabelText("名称"), "files");
  await userEvent.type(screen.getByLabelText("命令"), "npx");
  await userEvent.type(screen.getByLabelText("工作目录（可选）"), "/srv/work");
  await userEvent.click(screen.getByRole("button", { name: "保存" }));
  expect(run).toHaveBeenLastCalledWith("mcp-save", {
    mcp: { id: "", name: "files", type: "stdio", command: "npx", args: [], env: {}, cwd: "/srv/work" },
  });
});

it("shows SSE servers with the network icon label", () => {
  render(
    <McpPanel
      agent="claude"
      servers={[{ id: "m-1", name: "events", type: "sse", url: "https://x/sse", enabled: true }]}
      busy={false}
      run={vi.fn()}
    />,
  );
  expect(screen.getByText("SSE · https://x/sse")).toBeInTheDocument();
});

it("parses named server maps and infers HTTP for an unnamed URL object", () => {
  const named = parseMcpImportJson(JSON.stringify({
    url: { command: "npx", env: { LABEL: "  exact  " }, cwd: "/some dir" },
    events: { transport: "streamable-http", url: "https://example.com/mcp", headers: { "X-Auth": " key " } },
    invalid: { type: "http", transport: "sse", url: "file:///tmp/api" },
  }));
  expect(named.items.map(({ input }) => input)).toEqual([
    { id: "", name: "url", type: "stdio", command: "npx", cwd: "/some dir", args: [], env: { LABEL: "  exact  " } },
    { id: "", name: "events", type: "http", url: "https://example.com/mcp", headers: { "X-Auth": " key " } },
    null,
  ]);
  expect(named.items[2].errors).toEqual(["type 与 transport 指定了不同的连接方式。", "请填写有效的 HTTP 或 HTTPS url。"]);
  expect(parseMcpImportJson('{"url":"http://localhost:3000/mcp"}').items[0].input).toEqual({
    id: "", name: "custom-mcp", type: "http", url: "http://localhost:3000/mcp",
  });
});

it("rejects malformed envelopes and nested credentials and reports ignored properties", () => {
  expect(parseMcpImportJson('{"mcpServers":null}')).toEqual({
    items: [], error: "mcpServers 必须是以服务名为键的对象。",
  });
  const result = parseMcpImportJson(JSON.stringify({
    otherSetting: "ignored",
    mcpServers: {
      invalid: { command: "node", env: { TOKEN: { nested: "private-test-value" } } },
      remote: { url: "https://example.com/mcp", env: { TOKEN: "also-ignored" }, name: "other" },
      " remote ": { url: "https://example.net/mcp" },
    },
  }));
  expect(result.warnings).toEqual(["已忽略顶层字段 otherSetting。"]);
  expect(result.items[0]).toMatchObject({ input: null, errors: ["env 包含无效名称或非字符串、过长的值。"] });
  expect(result.items[1].warnings).toEqual(["已忽略字段 env。", "已使用服务映射的键作为名称，忽略内嵌 name。"]);
  expect(result.items[2]).toMatchObject({ input: null, errors: ["导入内容中已有同名服务。"] });
});

it("clones an SSE server with a unique new name and blank headers", async () => {
  const user = userEvent.setup();
  const run = vi.fn().mockResolvedValue(true);
  const source: McpServer = {
    id: "events", name: "events", type: "sse", url: "https://mcp.example.com/sse",
    headers: { Authorization: "Bearer saved-token" }, enabled: true,
  };
  render(
    <McpPanel
      agent="claude"
      servers={[source, { ...source, id: "events-copy", name: "events-copy" }]}
      busy={false}
      run={run}
    />,
  );
  await user.click(screen.getByRole("button", { name: "复制一份 · events" }));
  expect(screen.getByLabelText("名称")).toHaveValue("events-copy-2");
  expect(screen.getByRole("button", { name: "SSE" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByLabelText("地址")).toHaveValue(source.url);
  expect(screen.getByLabelText("请求头（每行一个 名称=值）")).toHaveValue("Authorization=");
  await user.click(screen.getByRole("button", { name: "保存" }));
  expect(run).toHaveBeenCalledTimes(1);
  expect(run).toHaveBeenCalledWith("mcp-save", {
    mcp: {
      id: "", name: "events-copy-2", type: "sse", url: source.url, headers: { Authorization: "" },
    },
  });
});

it("prefills a name-only draft for an external server whose connection details are unavailable", async () => {
  const user = userEvent.setup();
  const run = vi.fn();
  render(
    <McpPanel
      agent="claude"
      servers={[{ id: "external-tools", name: "tools", type: "stdio", enabled: true, external: true }]}
      busy={false}
      run={run}
    />,
  );
  await user.click(screen.getByRole("button", { name: "复制一份 · tools" }));
  expect(screen.getByLabelText("名称")).toHaveValue("tools-copy");
  expect(screen.getByLabelText("命令")).toHaveValue("");
  expect(screen.getByText("此外部服务仅提供名称。请为副本填写连接信息。")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "保存" })).toBeDisabled();
  expect(run).not.toHaveBeenCalled();
});

it("escapes TOML and masks credentials and local paths in exported snippets", () => {
  const configs: McpServer[] = [
    {
      id: "db", name: "db.tools", type: "stdio", command: "C:\\Tools\\mcp.exe", cwd: "C:\\projects",
      args: ["", "a\nb\u007f", "-y", "@modelcontextprotocol/server-memory", "--token", "test-token", "postgres://user:test-password@example.com/db"],
      enabled: true,
    },
    {
      id: "remote", name: "remote", type: "sse",
      url: "https://user:test-url-password@example.com/sse/secret-tenant?key=test-query&key=test-query-2#test-fragment",
      enabled: false,
    },
  ];
  for (const target of ["claude-json", "codex-toml"] as const) {
    const snippet = formatMcpExportSnippet(configs, target);
    expect(snippet).not.toMatch(/test-token|test-password|test-url-password|test-query|test-fragment|secret-tenant|C:\\Tools|C:\\projects/);
    expect(snippet).toContain("<LOCAL_PATH>");
    expect(snippet).toContain("<LOCAL_WORKDIR>");
    expect(snippet).toContain("<REDACTED_ARG>");
    expect(snippet).toContain("REDACTED_PASSWORD");
    expect(snippet).toContain("REDACTED_QUERY_VALUE");
    expect(snippet).toContain("REDACTED_PATH_SEGMENT");
  }

  const toml = formatMcpExportSnippet(configs, "codex-toml");
  expect(toml).toContain('[mcp_servers."db.tools"]\ncommand = "<LOCAL_PATH>"');
  expect(toml).toContain('args = ["<REDACTED_ARG>", "<REDACTED_ARG>", "-y", "@modelcontextprotocol/server-memory", "<REDACTED_ARG>", "<REDACTED_ARG>", "<REDACTED_ARG>"]');
  expect(toml).toContain('cwd = "<LOCAL_WORKDIR>"');
  expect(toml).toContain("# Codex 需要此服务的 Streamable HTTP 地址。");
});
