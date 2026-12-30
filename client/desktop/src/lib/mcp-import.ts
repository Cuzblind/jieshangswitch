import type { McpInput, McpServer } from "@/lib/desktop";

type Transport = McpServer["type"];
export type McpExportTarget = "claude-json" | "codex-toml";

export interface McpImportItem {
  name: string;
  input: McpInput | null;
  errors: string[];
  warnings: string[];
}

interface McpImportResult {
  items: McpImportItem[];
  error?: string;
  warnings?: string[];
}

// Match the desktop engine's limits so invalid drafts are caught in preview.
const namePattern = /^[A-Za-z0-9_-]{1,40}$/;
const envName = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;
const headerName = /^[A-Za-z0-9-]{1,64}$/;
const encoder = new TextEncoder();
const wireLimit = 256 * 1024;

export function validateMcpSaveSize(mcp: McpInput): string | undefined {
  // The Tauri bridge fills in defaults for omitted fields before serializing to the engine.
  const request = JSON.stringify({
    id: "0".repeat(64),
    action: "mcp-save",
    agent: "claude",
    confirm: false,
    promptId: "",
    name: "",
    content: "",
    mcp: {
      ...mcp,
      command: mcp.command ?? "",
      args: mcp.args ?? [],
      env: mcp.env ?? {},
      url: mcp.url ?? "",
      headers: mcp.headers ?? {},
      cwd: mcp.cwd ?? "",
    },
    skillDir: "",
    skillZip: "",
    tier: "",
    model: "",
    mode: "",
    range: "",
    workDir: "",
    approval: "",
  });
  if (encoder.encode(request).length > wireLimit) return "MCP 配置保存请求超过 256 KiB，请缩减参数、环境变量或请求头。";
}

function validText(value: unknown, maxBytes: number): value is string {
  return typeof value === "string" && !/[\0\uD800-\uDFFF]/u.test(value) && encoder.encode(value).length <= maxBytes;
}

function isObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function parseTransport(value: unknown): Transport | undefined {
  if (typeof value !== "string") return;
  switch (value.toLowerCase().replace(/[-_]/g, "")) {
    case "stdio": return "stdio";
    case "http":
    case "streamablehttp": return "http";
    case "sse": return "sse";
  }
}

export function parseMcpArguments(value: unknown): string[] | string {
  if (!Array.isArray(value)) return "args 必须是字符串数组。";
  if (value.length > 64) return "args 最多可包含 64 个参数。";
  const invalid = value.findIndex((arg) => !validText(arg, 2048));
  if (invalid !== -1) return `args 的第 ${invalid + 1} 项必须是有效字符串，且不超过 2048 字节。`;
  return value;
}

export function parseMcpValues(value: unknown, field: "env" | "headers"): Record<string, string> | string {
  if (!isObject(value)) return `${field} 必须是键值对象。`;
  const entries = Object.entries(value);
  if (entries.length > 32) return `${field} 最多可包含 32 项。`;
  const pattern = field === "env" ? envName : headerName;
  for (const [key, item] of entries) {
    if (!pattern.test(key) || !validText(item, 4096) || (field === "headers" && /[\r\n]/.test(item))) {
      return `${field} 包含无效名称或非字符串、过长的值。`;
    }
  }
  return value as Record<string, string>;
}

function validRemoteUrl(value: string): boolean {
  if (!validText(value, 2048) || !/^https?:\/\/[^/?#\\]+/i.test(value) || /[\s\\]/.test(value)) return false;
  try {
    return Boolean(new URL(value).hostname);
  } catch {
    return false;
  }
}

function parseItem(key: string | undefined, value: unknown): McpImportItem {
  const name = (key ?? (isObject(value) && typeof value.name === "string" ? value.name : "custom-mcp")).trim();
  const errors: string[] = [];
  const warnings: string[] = [];
  const invalid = { name, errors, warnings, input: null };
  if (!isObject(value)) {
    errors.push("服务配置必须是 JSON 对象。");
    return invalid;
  }

  if (!namePattern.test(name) || (key === undefined && Object.hasOwn(value, "name") && typeof value.name !== "string")) {
    errors.push("名称须由 1–40 个英文字母、数字、连字符或下划线组成。");
  }

  const type = parseTransport(value.type);
  const transport = parseTransport(value.transport);
  if ((Object.hasOwn(value, "type") && !type) || (Object.hasOwn(value, "transport") && !transport)) {
    errors.push("连接方式须为 stdio、HTTP（Streamable HTTP）或 SSE。");
  }
  if (type && transport && type !== transport) errors.push("type 与 transport 指定了不同的连接方式。");
  const hasUrl = Object.hasOwn(value, "url") || Object.hasOwn(value, "serverUrl");
  if (!type && !transport && hasUrl && Object.hasOwn(value, "command")) {
    errors.push("同时提供了 command 和 url，请明确指定连接方式。");
  }

  const mode = type ?? transport ?? (hasUrl ? "http" : "stdio");
  const supported = mode === "stdio" ? ["command", "args", "env", "cwd"] : ["url", "serverUrl", "headers"];
  for (const field of Object.keys(value)) {
    if (field === "type" || field === "transport" || supported.includes(field)) continue;
    if (field === "name") {
      if (key !== undefined && value.name !== key) warnings.push("已使用服务映射的键作为名称，忽略内嵌 name。");
      continue;
    }
    warnings.push(`已忽略字段 ${field}。`);
  }

  const input: McpInput = { id: "", name, type: mode };
  if (mode === "stdio") {
    const command = typeof value.command === "string" ? value.command.trim() : "";
    if (!command || !validText(command, 1024) || /[\r\n]/.test(command)) errors.push("请填写有效的 command。");
    input.command = command;
    const args = Object.hasOwn(value, "args") ? parseMcpArguments(value.args) : [];
    if (typeof args === "string") errors.push(args);
    else input.args = args;

    if (Object.hasOwn(value, "cwd")) {
      const cwd = typeof value.cwd === "string" ? value.cwd.trim() : value.cwd;
      if (!validText(cwd, 1024) || /[\r\n]/.test(cwd)) errors.push("cwd 必须是有效的工作目录字符串。");
      else if (cwd) input.cwd = cwd;
    }
  } else {
    if (Object.hasOwn(value, "url") && Object.hasOwn(value, "serverUrl") && value.url !== value.serverUrl) {
      errors.push("url 与 serverUrl 指定了不同的地址。");
    }
    const address = Object.hasOwn(value, "url") ? value.url : value.serverUrl;
    const url = typeof address === "string" ? address.trim() : "";
    if (!validRemoteUrl(url)) errors.push("请填写有效的 HTTP 或 HTTPS url。");
    input.url = url;
  }

  const field = mode === "stdio" ? "env" : "headers";
  const values = Object.hasOwn(value, field) ? parseMcpValues(value[field], field) : {};
  if (typeof values === "string") errors.push(values);
  else if (field === "env" || Object.keys(values).length) input[field] = values;

  if (!errors.length) {
    const sizeError = validateMcpSaveSize(input);
    if (sizeError) errors.push(sizeError);
  }
  return errors.length ? invalid : { name, errors, warnings, input };
}

export function parseMcpImportJson(raw: string): McpImportResult {
  let value: unknown;
  try {
    value = JSON.parse(raw.trim());
  } catch {
    return { items: [], error: "JSON 格式有误，请粘贴完整的 MCP 配置。" };
  }
  if (!isObject(value)) return { items: [], error: "请粘贴 JSON 对象。" };

  let items: McpImportItem[];
  let warnings: string[] | undefined;
  if (Object.hasOwn(value, "mcpServers")) {
    if (!isObject(value.mcpServers)) return { items: [], error: "mcpServers 必须是以服务名为键的对象。" };
    items = Object.entries(value.mcpServers).map(([key, entry]) => parseItem(key, entry));
    warnings = Object.keys(value).filter((key) => key !== "mcpServers").map((key) => `已忽略顶层字段 ${key}。`);
  } else if (["command", "url", "serverUrl", "type", "transport", "name"].some((key) => Object.hasOwn(value, key) && !isObject(value[key]))) {
    items = [parseItem(undefined, value)];
  } else {
    items = Object.entries(value).map(([key, entry]) => parseItem(key, entry));
  }

  if (!items.length) return { items, error: "没有找到服务配置。" };
  const names = new Set<string>();
  for (const item of items) {
    if (!item.input) continue;
    if (names.has(item.name)) {
      item.errors.push("导入内容中已有同名服务。");
      item.input = null;
    } else {
      names.add(item.name);
    }
  }
  return warnings?.length ? { items, warnings } : { items };
}

function redactedValues(values: Record<string, string> | undefined, kind: "ENV" | "HEADER"): Record<string, string> | undefined {
  const keys = Object.keys(values ?? {});
  return keys.length ? Object.fromEntries(keys.map((key) => [key, `<REDACTED_${kind}_${key.toUpperCase()}>`])) : undefined;
}

const credentialArg = /^(?:--?)?(?:[\w-]*[-_])?(?:api[-_]?key|auth(?:orization)?|token|password|passwd|secret|database[-_](?:url|uri)|dsn|headers?)(?:=|$)/i;
const publicRouteSegment = /^(?:api|mcp|sse|stream|streamable-http|http|events|readonly|read-only|messages|v[1-9]\d?)$/i;
const localPath = /^(?:["'])?(?:[\\/]|[a-z]:[\\/]|~(?:[^\\/\s]+)?(?:[\\/]|$)|\$HOME(?:[\\/]|$)|\$\{HOME\}|%USERPROFILE%|file:)/i;
const safeExportFlags = new Set(["-y", "--yes", "--stdio", "--read-only", "--readonly", "--isolated", "--"]);
const publicLauncher = /^(?:node|npm|npx|pnpm|pnpx|bun|bunx|deno|uv|uvx|docker|podman|python(?:3(?:\.\d{1,2})?)?|pipx|ruby|java)(?:\.exe|\.cmd)?$/i;
const publicMcpPackage = /^(?:@modelcontextprotocol\/server-[a-z0-9-]+|@playwright\/mcp|@upstash\/context7-mcp|mcp-server-[a-z0-9-]+|postgres-mcp)(?:(?:@|==)\d{1,6}(?:\.\d{1,6}){0,2}|@latest)?$/;

export function redactMcpUrl(value: string, mode: "preview" | "export" = "preview"): string {
  if (!/^[\w+.-]+:\/\//.test(value)) return mode === "export" ? "<REDACTED_URL>" : value;
  try {
    const url = new URL(value);
    if (mode === "export") {
      if (url.protocol !== "https:" && url.protocol !== "http:") return "<REDACTED_URL>";
      // Only keep known static routes. A private path segment can be short or percent-encoded.
      url.pathname = url.pathname.split("/").map((part) =>
        !part || publicRouteSegment.test(part) ? part : "<REDACTED_PATH_SEGMENT>",
      ).join("/");
    } else if (!url.username && !url.password && !url.search && !url.hash) {
      return value;
    }
    if (url.username) url.username = "<REDACTED_USERNAME>";
    if (url.password) url.password = "<REDACTED_PASSWORD>";
    if (url.search) {
      if (mode === "export") {
        url.search = "<REDACTED_QUERY_VALUE>";
      } else {
        const params = new URLSearchParams();
        for (const key of url.searchParams.keys()) params.append(key, "<REDACTED_QUERY_VALUE>");
        url.search = params.toString();
      }
    }
    if (url.hash) url.hash = "<REDACTED_FRAGMENT>";
    return url.href;
  } catch {
    // An unparseable URL might still contain credentials.
    return "<REDACTED_URL>";
  }
}

export function redactMcpArgs(args: string[]): string[] {
  let redactNext = false;
  return args.map((arg) => {
    if (redactNext) {
      redactNext = false;
      return "<REDACTED_ARG_VALUE>";
    }
    const equals = arg.indexOf("=");
    if (credentialArg.test(arg.trimStart())) {
      if (equals !== -1) return `${arg.slice(0, equals + 1)}<REDACTED_ARG_VALUE>`;
      redactNext = arg.startsWith("-");
    }
    const url = redactMcpUrl(arg);
    if (url !== arg || equals === -1) return url;
    return arg.slice(0, equals + 1) + redactMcpUrl(arg.slice(equals + 1));
  });
}

function redactExportArgs(args: readonly string[]): string[] {
  let mayBeFlagValue = false;
  return args.map((arg) => {
    const value = arg.trim();
    const equals = value.indexOf("=");
    const safeFlag = safeExportFlags.has(value);
    const canKeep = safeFlag || (!mayBeFlagValue && publicMcpPackage.test(value));
    // An unrecognized flag may take a separate value that resembles a package specifier.
    mayBeFlagValue = !safeFlag && equals === -1 && /^--?[a-z]/i.test(value);
    const hasLocalPath = localPath.test(value) || (equals > 0 && localPath.test(value.slice(equals + 1).trimStart()));
    if (hasLocalPath) return "<LOCAL_PATH>";
    return canKeep ? value : "<REDACTED_ARG>";
  });
}

type ExportEntry =
  | { type: "stdio"; command: string; args: string[]; cwd?: string; env?: Record<string, string> }
  | { type: "http" | "sse"; url: string; headers?: Record<string, string> };

function makeExportEntries(servers: readonly McpServer[]) {
  return servers.flatMap<[string, ExportEntry]>((server) => {
    if (server.type === "stdio" && server.command) {
      const command = server.command.trim();
      const isPath = localPath.test(command) || /[\\/]/.test(command);
      const knownCommand = publicLauncher.test(command) || publicMcpPackage.test(command);
      return [[server.name, {
        type: server.type,
        command: isPath ? "<LOCAL_PATH>" : knownCommand ? command : "<REDACTED_COMMAND>",
        args: redactExportArgs(server.args ?? []),
        cwd: server.cwd ? "<LOCAL_WORKDIR>" : undefined,
        env: redactedValues(server.env, "ENV"),
      }]];
    }
    if ((server.type === "http" || server.type === "sse") && server.url) {
      return [[server.name, {
        type: server.type,
        url: redactMcpUrl(server.url, "export"),
        headers: redactedValues(server.headers, "HEADER"),
      }]];
    }
    return [];
  });
}

function tomlString(value: string): string {
  return JSON.stringify(value).replaceAll("\u007f", "\\u007F");
}

function tomlKey(key: string): string {
  return /^[A-Za-z0-9_-]+$/.test(key) ? key : tomlString(key);
}

export function formatMcpExportSnippet(servers: readonly McpServer[], target: McpExportTarget): string {
  const entries = Object.fromEntries(makeExportEntries(servers));
  if (target === "claude-json") {
    return JSON.stringify({ mcpServers: entries }, null, 2);
  }

  const tables = Object.entries(entries).map(([name, entry]) => {
    const table = `mcp_servers.${tomlKey(name)}`;
    const lines = [`[${table}]`];
    if (entry.type === "stdio") {
      lines.push(`command = ${tomlString(entry.command)}`, `args = [${entry.args.map(tomlString).join(", ")}]`);
      if (entry.cwd) lines.push(`cwd = ${tomlString(entry.cwd)}`);
    } else {
      if (entry.type === "sse") lines.push("# Codex 需要此服务的 Streamable HTTP 地址。");
      lines.push(`url = ${tomlString(entry.url)}`);
    }
    const values = entry.type === "stdio" ? entry.env : entry.headers;
    if (values) {
      lines.push("", `[${table}.${entry.type === "stdio" ? "env" : "http_headers"}]`);
      for (const [key, value] of Object.entries(values)) lines.push(`${tomlKey(key)} = ${tomlString(value)}`);
    }
    return lines.join("\n");
  });
  return tables.length ? tables.join("\n\n") + "\n" : "";
}
