import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, ChevronDown, Code2, Copy, Globe, Plus, Sparkles, SquareTerminal } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Banner, BannerDescription, BannerTitle } from "@/components/ui/banner";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { FluidHoverHighlight } from "@/components/fluid-hover-highlight";
import { useFluidHover } from "@/hooks/use-fluid-hover";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import {
  formatMcpExportSnippet,
  parseMcpArguments,
  parseMcpImportJson,
  parseMcpValues,
  redactMcpArgs,
  redactMcpUrl,
  validateMcpSaveSize,
  type McpExportTarget,
} from "@/lib/mcp-import";
import { MCP_PRESETS } from "@/lib/mcp-presets";
import { useShape } from "@/lib/shape-context";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import type { Agent, McpInput, McpServer } from "@/lib/desktop";

type Run = (
  action: "mcp-save" | "mcp-enable" | "mcp-disable" | "mcp-delete",
  args: { promptId?: string; mcp?: McpInput },
) => Promise<boolean>;

type Transport = McpServer["type"];

interface Draft {
  id: string;
  name: string;
  type: Transport;
  command: string;
  args: string;
  argsJson?: boolean;
  env: string;
  envJson?: boolean;
  cwd: string;
  url: string;
  headers: string;
  nameOnlyClone?: boolean;
}

const blank: Draft = { id: "", name: "", type: "stdio", command: "", args: "", env: "", cwd: "", url: "", headers: "" };

const transports: Array<{ value: Transport; label: string }> = [
  { value: "stdio", label: "本地命令" },
  { value: "http", label: "HTTP" },
  { value: "sse", label: "SSE" },
];

const blankValues = (values?: Record<string, string>) =>
  Object.fromEntries(Object.keys(values ?? {}).map((key) => [key, ""]));

const toPairs = (values?: Record<string, string>) =>
  Object.entries(values ?? {}).map(([key, value]) => `${key}=${value}`).join("\n");

function toDraft(s: McpInput): Draft {
  const args = s.args ?? [];
  const argsJson = args.some((arg) => arg === "" || /[\r\n]/.test(arg));
  const envJson = Object.values(s.env ?? {}).some((value) => /[\r\n]/.test(value));
  return {
    id: s.id,
    name: s.name,
    type: s.type === "http" || s.type === "sse" ? s.type : "stdio",
    command: s.command ?? "",
    args: argsJson ? JSON.stringify(args, null, 2) : args.join("\n"),
    argsJson,
    env: envJson ? JSON.stringify(s.env, null, 2) : toPairs(s.env),
    envJson,
    cwd: s.cwd ?? "",
    url: s.url ?? "",
    headers: toPairs(s.headers),
  };
}

function storedDraft(s: McpServer): Draft {
  return toDraft({ ...s, env: blankValues(s.env), headers: blankValues(s.headers) });
}

function cloneName(name: string, servers: McpServer[]): string {
  const names = new Set(servers.map((server) => server.name));
  const base = name.replace(/[^A-Za-z0-9_-]+/g, "-") || "mcp";
  let suffix = "-copy";
  let candidate = base.slice(0, 40 - suffix.length) + suffix;
  for (let index = 2; names.has(candidate); index++) {
    suffix = `-copy-${index}`;
    candidate = base.slice(0, 40 - suffix.length) + suffix;
  }
  return candidate;
}

function pairs(text: string, what: string): Record<string, string> | string {
  const entries: [string, string][] = [];
  for (const line of text.split("\n").filter((value) => value.trim())) {
    const at = line.indexOf("=");
    const key = line.slice(0, at).trim();
    if (at < 0 || !key) return `${what}要写成 名称=值`;
    entries.push([key, line.slice(at + 1)]);
  }
  return Object.fromEntries(entries);
}

function parseFieldJson(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

function toInput(d: Draft): McpInput | string {
  if (d.type !== "stdio") {
    const headers = pairs(d.headers, "请求头");
    if (typeof headers === "string") return headers;
    const input: McpInput = { id: d.id, name: d.name.trim(), type: d.type, url: d.url.trim() };
    if (Object.keys(headers).length > 0) input.headers = headers;
    return input;
  }
  const env = d.envJson ? parseMcpValues(parseFieldJson(d.env), "env") : pairs(d.env, "环境变量");
  if (typeof env === "string") return env;
  const args = parseMcpArguments(d.argsJson ? parseFieldJson(d.args) : d.args.split("\n").filter(Boolean));
  if (typeof args === "string") return args;
  const input: McpInput = {
    id: d.id,
    name: d.name.trim(),
    type: "stdio",
    command: d.command.trim(),
    args,
    env,
  };
  if (d.cwd.trim()) input.cwd = d.cwd.trim();
  return input;
}

function summary(s: McpServer): string {
  if (s.external) return "你自己添加的服务，这里只显示，不会改动";
  if (s.summaryOnly) return "配置较大，编辑或复制时读取完整内容";
  if (s.type === "sse") return `SSE · ${redactMcpUrl(s.url ?? "")}`;
  if (s.type === "http") return redactMcpUrl(s.url ?? "");
  return [s.command, ...redactMcpArgs(s.args ?? [])].join(" ");
}

const filters = [
  { label: "全部", match: () => true },
  { label: "已启用", match: (s: McpServer) => s.enabled },
  { label: "本地 stdio", match: (s: McpServer) => s.type === "stdio" },
  { label: "远程 HTTP/SSE", match: (s: McpServer) => s.type === "http" || s.type === "sse" },
  { label: "冲突", match: (s: McpServer) => s.conflict === true },
] as const;

const exportFormats: Array<{ target: McpExportTarget; label: string }> = [
  { target: "claude-json", label: "Claude JSON" },
  { target: "codex-toml", label: "Codex TOML" },
];

function McpImportPanel({
  agent,
  servers,
  busy,
  importing,
  setImporting,
  onClose,
  onPrefill,
  onSave,
}: {
  agent: Agent;
  servers: McpServer[];
  busy: boolean;
  importing: boolean;
  setImporting: (value: boolean) => void;
  onClose: () => void;
  onPrefill: (input: McpInput) => void;
  onSave: (input: McpInput) => Promise<boolean>;
}) {
  const [raw, setRaw] = useState("");
  const [reviewing, setReviewing] = useState(false);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [results, setResults] = useState<Record<number, "saved" | "failed">>({});
  const mountedRef = useRef(false);
  const agentRef = useRef(agent);
  const importRun = useRef<symbol | null>(null);

  useLayoutEffect(() => {
    mountedRef.current = true;
    if (agentRef.current !== agent) {
      agentRef.current = agent;
      setReviewing(false);
      setSelected(new Set());
      setResults({});
      setImporting(false);
    }
    return () => {
      mountedRef.current = false;
      importRun.current = null;
    };
  }, [agent, setImporting]);
  const parsed = useMemo(() => parseMcpImportJson(raw), [raw]);
  const existingNames = new Set(servers.map((server) => server.name));
  const candidates = parsed.items.flatMap(({ input }, index) =>
    input && !existingNames.has(input.name) && results[index] !== "saved" ? [{ input, index }] : [],
  );
  const checked = candidates.filter(({ index }) => selected.has(index));
  const prefill = parsed.items.length === 1 && !parsed.items[0].warnings.length && !parsed.warnings?.length
    ? candidates[0]?.input
    : undefined;
  const savedCount = Object.values(results).filter((result) => result === "saved").length;
  const failedCount = Object.values(results).filter((result) => result === "failed").length;
  const blocked = busy || importing;

  async function importSelected() {
    if (importRun.current || blocked || !checked.length || !mountedRef.current || agentRef.current !== agent) return;
    const token = Symbol();
    importRun.current = token;
    const isCurrent = () => mountedRef.current && agentRef.current === agent && importRun.current === token;
    setImporting(true);
    try {
      for (const { index, input } of checked) {
        if (!isCurrent()) return;
        let saved = false;
        try {
          saved = await onSave(input);
        } catch {
          // A rejected save is reported on its own row, just like a false result.
        }
        if (!isCurrent()) return;
        setResults((previous) => ({ ...previous, [index]: saved ? "saved" : "failed" }));
      }
    } finally {
      if (isCurrent()) {
        importRun.current = null;
        setImporting(false);
      }
    }
  }

  return (
    <Elevated offset={2} shadowLevel={1} className="rounded-xl">
      <Card id="mcp-import" className="flex flex-col gap-3 rounded-xl p-4">
        <Field>
          <FieldLabel htmlFor="mcp-json-import">粘贴标准 MCP JSON</FieldLabel>
          <Textarea
            id="mcp-json-import"
            rows={5}
            spellCheck={false}
            value={raw}
            disabled={blocked}
            placeholder={'{\n  "mcpServers": {\n    "fetch": { "command": "uvx", "args": ["mcp-server-fetch"] }\n  }\n}'}
            onChange={(e) => {
              setRaw(e.target.value);
              setReviewing(false);
              setResults({});
            }}
          />
          <FieldDescription>支持 mcpServers、服务名映射和单个配置。导入后可逐项启用。</FieldDescription>
        </Field>
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="ghost" size="compact" disabled={blocked} onClick={onClose}>取消</Button>
          {prefill && (
            <Button variant="tertiary" size="compact" disabled={blocked} onClick={() => onPrefill(prefill)}>
              解析并填充表单
            </Button>
          )}
          <Button
            variant="primary"
            size="compact"
            disabled={blocked || !raw.trim() || reviewing}
            onClick={() => {
              setSelected(new Set(candidates.map(({ index }) => index)));
              setReviewing(true);
            }}
          >
            预览导入
          </Button>
        </div>
        {reviewing && parsed.error && <FieldError>{parsed.error}</FieldError>}
        {reviewing && parsed.warnings?.map((warning) => (
          <p key={warning} className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>{warning}</p>
        ))}
        {reviewing && parsed.items.length > 0 && (
          <div aria-label="导入预览" role="group" className="flex flex-col gap-2 border-t border-border/70 pt-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className={cn(typeClass("caption"), "text-muted-foreground")}>已选 {checked.length} 项，共 {parsed.items.length} 项</span>
              <Button
                variant="ghost"
                size="compact"
                disabled={blocked || candidates.length === 0}
                onClick={() => setSelected(new Set(checked.length === candidates.length ? [] : candidates.map(({ index }) => index)))}
              >
                {checked.length > 0 && checked.length === candidates.length ? "清空选择" : "选择全部可导入项"}
              </Button>
            </div>
            <ul className="m-0 list-none divide-y divide-border/70 rounded-lg border border-border p-0">
              {parsed.items.map((item, index) => {
                const result = results[index];
                const conflict = !!item.input && existingNames.has(item.name) && result !== "saved";
                const available = !!item.input && !conflict && result !== "saved";
                const issue = conflict ? "已有同名服务。" : item.errors.join(" ");
                const label = item.name || "未命名服务";
                const connection = item.input?.command || redactMcpUrl(item.input?.url ?? "");
                return (
                  <li key={index} className="flex items-start gap-3 px-3 py-2">
                    <input
                      type="checkbox"
                      aria-label={`选择导入 · ${label}`}
                      checked={available && selected.has(index)}
                      disabled={blocked || !available}
                      className="mt-1"
                      onChange={(e) => {
                        const next = new Set(selected);
                        if (e.target.checked) next.add(index);
                        else next.delete(index);
                        setSelected(next);
                      }}
                    />
                    <div className="flex min-w-0 flex-1 flex-col gap-0.5 break-words">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className={cn(typeClass("body"), "text-foreground")}>{label}</span>
                        {item.input && <Badge variant="solid" color="gray" size="compact">{item.input.type.toUpperCase()}</Badge>}
                        {result === "saved" && <Badge variant="solid" color="green" size="compact">已导入</Badge>}
                        {result === "failed" && <Badge variant="solid" color="amber" size="compact">导入失败</Badge>}
                      </div>
                      {connection && <code className={cn(typeClass("caption"), "truncate text-muted-foreground")}>{connection}</code>}
                      {issue && <span className={cn(typeClass("caption"), "text-destructive")}>{issue}</span>}
                      {item.warnings.map((warning) => (
                        <span key={warning} className={cn(typeClass("caption"), "text-muted-foreground")}>{warning}</span>
                      ))}
                    </div>
                  </li>
                );
              })}
            </ul>
            <div className="flex flex-wrap items-center justify-end gap-2">
              <span role="status" className={cn(typeClass("caption"), "mr-auto text-muted-foreground")}>
                {importing
                  ? "正在依次保存所选服务…"
                  : savedCount + failedCount > 0
                    ? `导入成功 ${savedCount} 项，失败 ${failedCount} 项。已导入的服务为停用草稿。`
                    : ""}
              </span>
              <Button variant="primary" size="compact" disabled={blocked || checked.length === 0} onClick={() => void importSelected()}>
                导入所选（{checked.length}）
              </Button>
            </div>
          </div>
        )}
      </Card>
    </Elevated>
  );
}

// MCP servers are stored locally and written into ~/.claude.json or
// ~/.codex/config.toml by the engine only while enabled.
export function McpPanel({
  agent,
  servers,
  readDetail,
  busy,
  claudeRunning = false,
  run,
}: {
  agent: Agent;
  servers: McpServer[];
  readDetail?: (id: string) => Promise<McpServer>;
  busy: boolean;
  claudeRunning?: boolean;
  run: Run;
}) {
  const [draft, setDraft] = useState<Draft | null>(null);
  const [jsonImportOpen, setJsonImportOpen] = useState(false);
  const [importing, setImporting] = useState(false);
  // With nothing set up yet, the templates are the easiest way in: open them.
  const [presetsOpen, setPresetsOpen] = useState(servers.length === 0);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<(typeof filters)[number]>(filters[0]);
  const [exportFeedback, setExportFeedback] = useState<{ message: string; snippet?: string }>();
  const [copying, setCopying] = useState(false);
  const [formError, setFormError] = useState("");
  const [confirmDeleteId, setConfirmDeleteId] = useState("");
  const transportRef = useRef<HTMLDivElement>(null);
  const transportHover = useFluidHover(transportRef, { axis: "x" });
  const shape = useShape();

  const target = agent === "claude" ? "~/.claude.json" : "~/.codex/config.toml";
  const [reading, setReading] = useState(false);
  const [readError, setReadError] = useState("");
  const editingSource = useRef<McpServer | null>(null);
  const blocked = busy || importing || reading;
  const needle = query.trim().toLowerCase();
  const visible = servers.filter((s) =>
    filter.match(s) && [s.name, s.command, s.url].some((field) => field?.toLowerCase().includes(needle)),
  );
  const exportable = servers.some((s) => s.summaryOnly || (s.type === "stdio" ? s.command : (s.type === "http" || s.type === "sse") && s.url));
  const saveMcp = (mcp: McpInput) => run("mcp-save", { mcp });
  const openDraft = (next: Draft) => {
    setFormError("");
    setJsonImportOpen(false);
    setDraft(next);
  };
  const clone = (server: McpServer) => {
    const next = storedDraft({
      ...server,
      id: "",
      name: cloneName(server.name, servers),
      args: redactMcpArgs(server.args ?? []),
      url: redactMcpUrl(server.url ?? ""),
    });
    openDraft({ ...next, nameOnlyClone: server.external && !next.command && !next.url });
  };
  const edit = (patch: Partial<Draft>) => setDraft((d) => (d ? { ...d, ...patch } : d));
  const complete = async (row: McpServer) => {
    if (!row.summaryOnly) return row;
    const detail = await readDetail?.(row.id);
    if (!detail || detail.id !== row.id || detail.summaryOnly || detail.external || detail.name !== row.name) {
      throw new Error("MCP 配置已变化");
    }
    return detail;
  };
  async function selectRow(row: McpServer, duplicate: boolean) {
    setReading(true);
    setReadError("");
    try {
      const detail = row.summaryOnly ? await complete(row) : row;
      if (duplicate) clone(detail);
      else {
        editingSource.current = detail;
        openDraft(storedDraft(detail));
      }
    } catch {
      setReadError("未能读取完整配置，请刷新列表后再试。");
    } finally {
      setReading(false);
    }
  }
  const ready =
    !!draft?.name.trim() && (draft.type === "stdio" ? !!draft.command.trim() : !!draft.url.trim());
  const save = async () => {
    if (!draft || blocked || !ready) return;
    const input = toInput(draft);
    if (typeof input === "string") {
      setFormError(input);
      return;
    }
    const original = input.id && editingSource.current;
    if (original && original.id === input.id) {
      const remote = input.type !== "stdio";
      const changed = original.type !== input.type || (original.url ?? "") !== (input.url ?? "") || (original.command ?? "") !== (input.command ?? "") ||
        (original.cwd ?? "") !== (input.cwd ?? "") || JSON.stringify(original.args ?? []) !== JSON.stringify(input.args ?? []);
      const values = remote ? input.headers : input.env;
      const previous = remote ? original.headers : original.env;
      if (changed && Object.entries(values ?? {}).some(([key, value]) => !value && Object.hasOwn(previous ?? {}, key))) {
        setFormError(remote ? "地址或连接方式已更改，请重新填写请求头或删除对应行。" : "命令、参数或工作目录已更改，请重新填写环境变量或删除对应行。");
        return;
      }
    }
    const sizeError = validateMcpSaveSize(input);
    if (sizeError) {
      setFormError(sizeError);
      return;
    }
    setFormError("");
    if (await saveMcp(input)) setDraft(null);
  };

  async function copyExport(format: (typeof exportFormats)[number]) {
    setCopying(true);
    let snippet: string;
    try {
      const rows = [];
      for (const row of servers) rows.push(row.summaryOnly ? await complete(row) : row);
      snippet = formatMcpExportSnippet(rows, format.target);
    } catch {
      setCopying(false);
      setExportFeedback({ message: "未能读取完整配置，未复制。请刷新列表后重试。" });
      return;
    }
    try {
      await navigator.clipboard.writeText(snippet);
      setExportFeedback({ message: `已复制脱敏 ${format.label}` });
    } catch {
      setExportFeedback({ message: `无法访问剪贴板，请手动复制 ${format.label}。`, snippet });
    } finally {
      setCopying(false);
    }
  }

  return (
    <section aria-label="MCP 服务" className="flex flex-col gap-4">
      <div className={cn(typeClass("caption"), "m-0 text-muted-foreground")} title={`写入 ${target}`}>
        让 {agent === "claude" ? "Claude" : "Codex"} 连接浏览器、文件、数据库等外部工具，新对话生效。第一次改动前会自动备份，你自己加的服务不会被覆盖。
        <details className="ml-1 inline-block align-top">
          <summary className="cursor-pointer text-muted-foreground hover:text-foreground">保存在哪里？</summary>
          <code className="mt-1 block break-all">{target}</code>
        </details>
      </div>

      {claudeRunning && (
        <Banner status="warning" contrast="low" size="compact" icon={AlertTriangle}>
          <BannerTitle>检测到 Claude Code 正在运行</BannerTitle>
          <BannerDescription>
            修改 MCP 配置前请先关闭 Claude Code，否则正在运行的进程可能会覆盖刚写入的配置。
          </BannerDescription>
        </Banner>
      )}

      {readError && <p role="alert" className="text-sm text-destructive">{readError}</p>}
      {servers.length > 0 && (
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <Input
              type="search"
              aria-label="搜索 MCP 服务"
              placeholder="搜索名称、命令或地址"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              className="min-w-40 flex-1"
            />
            {exportable && (
              <div className="flex flex-wrap gap-1.5" role="group" aria-label="复制脱敏配置">
                {exportFormats.map((format) => (
                  <Button
                    key={format.target}
                    variant="tertiary"
                    size="compact"
                    leadingIcon={Copy}
                    title="复制当前助手的脱敏配置，私密参数、路径和凭据使用占位符"
                    disabled={copying}
                    onClick={() => void copyExport(format)}
                  >
                    复制 {format.label}
                  </Button>
                ))}
              </div>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="筛选 MCP 服务">
            {filters.map((option) => (
              <Button
                key={option.label}
                variant={filter === option ? "secondary" : "ghost"}
                size="compact"
                aria-pressed={filter === option}
                onClick={() => setFilter(option)}
              >
                {option.label}
              </Button>
            ))}
          </div>
          {exportFeedback && (
            <div className="flex flex-col gap-1">
              <span role="status" className={cn(typeClass("caption"), "text-muted-foreground")}>
                {exportFeedback.message}
              </span>
              {exportFeedback.snippet && (
                <Textarea aria-label="脱敏配置片段" rows={5} readOnly value={exportFeedback.snippet} />
              )}
            </div>
          )}
        </div>
      )}

      {servers.length === 0 && draft === null && (
        <Elevated offset={2} shadowLevel={1} className="rounded-xl">
          <Card className="flex flex-col items-center gap-1 rounded-xl px-6 py-10 text-center">
            <p className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
              还没有 MCP 服务
            </p>
            <small className={cn(typeClass("caption"), "text-muted-foreground")}>
              在下方「精选模板」里选一个，按提示填写后保存并启用，比如浏览器、文件、数据库。
            </small>
          </Card>
        </Elevated>
      )}

      {servers.length > 0 && visible.length === 0 && (
        <Card className="rounded-xl px-4 py-6 text-center">
          <p className={cn(typeClass("body"), "m-0 text-muted-foreground")}>没有符合搜索条件的服务</p>
        </Card>
      )}

      {visible.length > 0 && (
        <Elevated offset={2} shadowLevel={2} className="rounded-xl">
          <Card className="rounded-xl px-4 py-1">
            <ul className="m-0 flex flex-col divide-y divide-border/70 p-0 list-none">
              {visible.map((s) => (
                <li key={s.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted-foreground ring-1 ring-border">
                      {s.type === "stdio" ? <SquareTerminal size={15} aria-hidden="true" /> : <Globe size={15} aria-hidden="true" />}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className={cn(typeClass("body"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                          {s.name}
                        </span>
                        {s.enabled && !s.external && (
                          <Badge variant="dot" color="green" size="compact">
                            使用中
                          </Badge>
                        )}
                        {s.external && (
                          <Badge variant="solid" color="gray" size="compact">
                            外部
                          </Badge>
                        )}
                        {s.conflict && (
                          <Badge variant="solid" color="amber" size="compact">
                            名称冲突
                          </Badge>
                        )}
                      </div>
                      <code className={cn(typeClass("caption"), "block truncate font-mono text-muted-foreground")}>
                        {summary(s)}
                      </code>
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-1">
                    <Button
                      variant="ghost"
                      size="compact"
                      disabled={blocked}
                      onClick={() => void selectRow(s, true)}
                    >
                      复制一份<span className="sr-only"> · {s.name}</span>
                    </Button>
                    {!s.external && (
                      <>
                        <Button
                          variant="ghost"
                          size="compact"
                          disabled={blocked}
                          onClick={() => void selectRow(s, false)}
                        >
                          编辑<span className="sr-only"> · {s.name}</span>
                        </Button>
                        <Button
                          variant="tertiary"
                          size="compact"
                          disabled={blocked || s.conflict}
                          onClick={() => void run(s.enabled ? "mcp-disable" : "mcp-enable", { promptId: s.id })}
                        >
                          {s.enabled ? "停用" : "启用"}
                          <span className="sr-only"> · {s.name}</span>
                        </Button>
                        {confirmDeleteId === s.id ? (
                          <div className="flex items-center gap-1">
                            <Button
                              variant="destructive"
                              size="compact"
                              disabled={blocked}
                              onClick={() => {
                                setConfirmDeleteId("");
                                void run("mcp-delete", { promptId: s.id });
                              }}
                            >
                              确认删除
                            </Button>
                            <Button variant="ghost" size="compact" onClick={() => setConfirmDeleteId("")}>
                              取消
                            </Button>
                          </div>
                        ) : (
                          <Button
                            variant="ghost"
                            size="compact"
                            disabled={blocked}
                            onClick={() => setConfirmDeleteId(s.id)}
                          >
                            删除<span className="sr-only"> · {s.name}</span>
                          </Button>
                        )}
                      </>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          </Card>
        </Elevated>
      )}

      {draft === null ? (
        <div className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="tertiary"
              leadingIcon={Plus}
              disabled={blocked}
              onClick={() => openDraft(blank)}
            >
              添加 MCP 服务
            </Button>
            <Button
              variant="ghost"
              leadingIcon={Code2}
              disabled={blocked}
              aria-expanded={jsonImportOpen}
              aria-controls={jsonImportOpen ? "mcp-import" : undefined}
              onClick={() => setJsonImportOpen((value) => !value)}
            >
              从 JSON 导入
            </Button>
          </div>

          {jsonImportOpen && (
            <McpImportPanel
              agent={agent}
              servers={servers}
              busy={busy}
              importing={importing}
              setImporting={setImporting}
              onClose={() => setJsonImportOpen(false)}
              onPrefill={(input) => openDraft(toDraft(input))}
              onSave={saveMcp}
            />
          )}

          <Card className="rounded-xl p-2">
            <Button
              className={cn("w-full justify-start", presetsOpen && "[&_svg:last-of-type]:rotate-180")}
              variant="ghost"
              leadingIcon={Sparkles}
              trailingIcon={ChevronDown}
              aria-expanded={presetsOpen}
              aria-controls={presetsOpen ? "mcp-presets" : undefined}
              onClick={() => setPresetsOpen((value) => !value)}
            >
              精选模板
            </Button>
            {presetsOpen && (
              <div id="mcp-presets" className="grid grid-cols-1 gap-2 p-2 sm:grid-cols-2">
                {MCP_PRESETS.map((preset) => (
                  <button
                    key={preset.config.name}
                    type="button"
                    disabled={blocked}
                    onClick={() => openDraft(toDraft({ ...preset.config, id: "" }))}
                    className="flex flex-col items-start gap-1 rounded-lg border border-border bg-surface-1 p-3 text-left transition-colors hover:bg-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--focus-ring)] disabled:opacity-50"
                  >
                    <span className="flex w-full flex-wrap items-center justify-between gap-1.5">
                      <span className={cn(typeClass("body"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                        {preset.label}
                      </span>
                      <Badge variant="solid" color="gray" size="compact">{preset.category}</Badge>
                    </span>
                    <span className={cn(typeClass("caption"), "text-muted-foreground")}>{preset.description}</span>
                    <span className={cn(typeClass("caption"), "text-foreground")}>需要 {preset.requirements}</span>
                    <span className={cn(typeClass("caption"), "text-muted-foreground")}>{preset.permissions}</span>
                  </button>
                ))}
              </div>
            )}
          </Card>
        </div>
      ) : (
        <Elevated offset={2} shadowLevel={2} className="rounded-xl">
          <Card className="rounded-xl p-5">
            <form
              className="flex flex-col gap-3"
              onSubmit={(e) => {
                e.preventDefault();
                void save();
              }}
            >
              <Field>
                <FieldLabel htmlFor="mcp-name">名称</FieldLabel>
                <Input
                  id="mcp-name"
                  autoFocus
                  value={draft.name}
                  maxLength={40}
                  placeholder="例如 filesystem"
                  onChange={(e) => edit({ name: e.target.value })}
                />
                {draft.nameOnlyClone && <FieldDescription>此外部服务仅提供名称。请为副本填写连接信息。</FieldDescription>}
              </Field>

              <div
                ref={transportRef}
                role="group"
                aria-label="连接方式"
                className="relative inline-flex w-fit items-center gap-0.5 rounded-lg bg-surface-2 p-0.5 ring-1 ring-border"
                {...transportHover.handlers}
              >
                <FluidHoverHighlight hover={transportHover} className={cn(shape.bg, "z-0")} />
                {transports.map((t, index) => {
                  const active = draft.type === t.value;
                  return (
                    <button
                      key={t.value}
                      ref={(el) => transportHover.registerItem(index, el)}
                      type="button"
                      aria-pressed={active}
                      onClick={() => edit({ type: t.value })}
                      className={cn(
                        "relative z-10 inline-flex h-7 items-center rounded-md px-3 whitespace-nowrap transition-colors duration-80",
                        typeClass("caption"),
                        active ? "choice-active" : "choice-idle",
                      )}
                      style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
                    >
                      {t.label}
                    </button>
                  );
                })}
              </div>

              {draft.type === "stdio" ? (
                <>
                  <Field>
                    <FieldLabel htmlFor="mcp-cmd">命令</FieldLabel>
                    <Input
                      id="mcp-cmd"
                      value={draft.command}
                      placeholder="例如 npx"
                      onChange={(e) => edit({ command: e.target.value })}
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="mcp-args">{draft.argsJson ? "参数（JSON 数组）" : "参数（每行一个）"}</FieldLabel>
                    <Textarea
                      id="mcp-args"
                      rows={3}
                      value={draft.args}
                      placeholder={"-y\n@modelcontextprotocol/server-filesystem"}
                      onChange={(e) => edit({ args: e.target.value })}
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="mcp-env">
                      {draft.envJson ? "环境变量（JSON 对象）" : "环境变量（每行一个 名称=值）"}
                    </FieldLabel>
                    <Textarea
                      id="mcp-env"
                      rows={2}
                      value={draft.env}
                      placeholder="API_KEY=…"
                      onChange={(e) => edit({ env: e.target.value })}
                    />
                    {draft.id && <FieldDescription>目标不变时，留空保留原值。更换命令、参数或目录后需重新填写或删除对应行。</FieldDescription>}
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="mcp-cwd">工作目录（可选）</FieldLabel>
                    <Input
                      id="mcp-cwd"
                      value={draft.cwd}
                      placeholder="留空则由助手决定"
                      onChange={(e) => edit({ cwd: e.target.value })}
                    />
                  </Field>
                </>
              ) : (
                <>
                  <Field>
                    <FieldLabel htmlFor="mcp-url">地址</FieldLabel>
                    <Input
                      id="mcp-url"
                      value={draft.url}
                      placeholder={draft.type === "sse" ? "https://example.com/sse" : "https://example.com/mcp"}
                      onChange={(e) => edit({ url: e.target.value })}
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="mcp-headers">请求头（每行一个 名称=值）</FieldLabel>
                    <Textarea
                      id="mcp-headers"
                      rows={2}
                      value={draft.headers}
                      placeholder="Authorization=Bearer …"
                      onChange={(e) => edit({ headers: e.target.value })}
                    />
                    {draft.id && <FieldDescription>目标不变时，留空保留原值。更换地址或连接方式后需重新填写或删除对应行。</FieldDescription>}
                  </Field>
                </>
              )}

              {formError && <FieldError>{formError}</FieldError>}

              <div className="flex items-center justify-end gap-2 pt-1">
                <Button type="button" variant="ghost" onClick={() => setDraft(null)}>
                  取消
                </Button>
                <Button type="submit" variant="primary" disabled={blocked || !ready}>
                  保存
                </Button>
              </div>
            </form>
          </Card>
        </Elevated>
      )}
    </section>
  );
}
