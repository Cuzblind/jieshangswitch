import { useRef, useState } from "react";
import { AlertTriangle, Code2, Globe, Plus, Sparkles, SquareTerminal } from "lucide-react";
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
  env: string;
  cwd: string;
  url: string;
  headers: string;
}

const blank: Draft = { id: "", name: "", type: "stdio", command: "", args: "", env: "", cwd: "", url: "", headers: "" };

const transports: Array<{ value: Transport; label: string }> = [
  { value: "stdio", label: "本地命令" },
  { value: "http", label: "HTTP" },
  { value: "sse", label: "SSE" },
];

// Stored values never reach the page; "KEY=" keeps the saved value.
const keysOnly = (values?: Record<string, string>) =>
  Object.keys(values ?? {})
    .map((k) => `${k}=`)
    .join("\n");

function toDraft(s: McpServer): Draft {
  return {
    id: s.id,
    name: s.name,
    type: s.type,
    command: s.command ?? "",
    args: (s.args ?? []).join("\n"),
    env: keysOnly(s.env),
    cwd: s.cwd ?? "",
    url: s.url ?? "",
    headers: keysOnly(s.headers),
  };
}

function pairs(text: string, what: string): Record<string, string> | string {
  const out: Record<string, string> = {};
  for (const line of text.split("\n").map((l) => l.trim()).filter(Boolean)) {
    const at = line.indexOf("=");
    if (at <= 0) return `${what}“${line}”要写成 名称=值`;
    out[line.slice(0, at).trim()] = line.slice(at + 1);
  }
  return out;
}

function toInput(d: Draft): McpInput | string {
  if (d.type !== "stdio") {
    const headers = pairs(d.headers, "请求头");
    if (typeof headers === "string") return headers;
    const input: McpInput = { id: d.id, name: d.name.trim(), type: d.type, url: d.url.trim() };
    if (Object.keys(headers).length > 0) input.headers = headers;
    return input;
  }
  const env = pairs(d.env, "环境变量");
  if (typeof env === "string") return env;
  const input: McpInput = {
    id: d.id,
    name: d.name.trim(),
    type: "stdio",
    command: d.command.trim(),
    args: d.args.split("\n").map((a) => a.trim()).filter(Boolean),
    env,
  };
  if (d.cwd.trim()) input.cwd = d.cwd.trim();
  return input;
}

function summary(s: McpServer): string {
  if (s.external) return "你自己添加的服务，这里只显示，不会改动";
  if (s.type === "sse") return `SSE · ${s.url ?? ""}`;
  if (s.type === "http") return s.url ?? "";
  return [s.command, ...(s.args ?? [])].join(" ");
}

const MCP_PRESETS: Array<{ label: string; desc: string; draft: Draft }> = [
  {
    label: "Fetch 网页抓取",
    desc: "读取网页与在线文档正文",
    draft: { id: "", name: "fetch", type: "stdio", command: "uvx", args: "mcp-server-fetch", env: "", cwd: "", url: "", headers: "" },
  },
  {
    label: "Playwright 浏览器",
    desc: "让助手操作浏览器与截图",
    draft: { id: "", name: "playwright", type: "stdio", command: "npx", args: "-y\n@playwright/mcp@latest", env: "", cwd: "", url: "", headers: "" },
  },
  {
    label: "Filesystem 文件读写",
    desc: "访问指定本地目录文件",
    draft: { id: "", name: "filesystem", type: "stdio", command: "npx", args: "-y\n@modelcontextprotocol/server-filesystem\n/path/to/dir", env: "", cwd: "", url: "", headers: "" },
  },
  {
    label: "Sequential Thinking",
    desc: "结构化分步推理复杂问题",
    draft: { id: "", name: "sequential-thinking", type: "stdio", command: "npx", args: "-y\n@modelcontextprotocol/server-sequential-thinking", env: "", cwd: "", url: "", headers: "" },
  },
];

function parseMcpJsonSnippet(raw: string): Draft | string {
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return "JSON 格式有误，请粘贴完整的 mcpServers 或单个服务配置。";
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    return "请粘贴 JSON 对象。";
  }
  const obj = parsed as Record<string, unknown>;
  let name = "";
  let spec: Record<string, unknown> = obj;
  if (obj.mcpServers && typeof obj.mcpServers === "object" && !Array.isArray(obj.mcpServers)) {
    const entries = Object.entries(obj.mcpServers as Record<string, unknown>);
    if (entries.length === 0) return "mcpServers 里没有找到服务配置。";
    const [firstName, firstVal] = entries[0];
    if (!firstVal || typeof firstVal !== "object" || Array.isArray(firstVal)) {
      return "mcpServers 里的服务项必须是对象。";
    }
    name = firstName;
    spec = firstVal as Record<string, unknown>;
  } else if (!("command" in obj) && !("url" in obj)) {
    const entries = Object.entries(obj);
    if (entries.length === 1 && entries[0][1] && typeof entries[0][1] === "object" && !Array.isArray(entries[0][1])) {
      name = entries[0][0];
      spec = entries[0][1] as Record<string, unknown>;
    }
  }
  const toPairs = (val: unknown) =>
    val && typeof val === "object" && !Array.isArray(val)
      ? Object.entries(val as Record<string, unknown>)
          .map(([k, v]) => `${k}=${String(v ?? "")}`)
          .join("\n")
      : "";
  if (typeof spec.url === "string" && spec.url.trim()) {
    const rawType = String(spec.type ?? spec.transport ?? "").toLowerCase();
    const type: Transport = rawType === "sse" ? "sse" : "http";
    return {
      id: "",
      name: name || String(spec.name ?? "custom-mcp"),
      type,
      command: "",
      args: "",
      env: "",
      cwd: "",
      url: spec.url.trim(),
      headers: toPairs(spec.headers),
    };
  }
  if (typeof spec.command === "string" && spec.command.trim()) {
    const args = Array.isArray(spec.args) ? spec.args.map((a) => String(a)).join("\n") : "";
    return {
      id: "",
      name: name || String(spec.name ?? "custom-mcp"),
      type: "stdio",
      command: spec.command.trim(),
      args,
      env: toPairs(spec.env),
      cwd: typeof spec.cwd === "string" ? spec.cwd : "",
      url: "",
      headers: "",
    };
  }
  return "未识别到 command 或 url 字段，请检查粘贴的 MCP JSON。";
}

// MCP servers are stored locally and written into ~/.claude.json or
// ~/.codex/config.toml by the engine only while enabled.
export function McpPanel({
  agent,
  servers,
  busy,
  claudeRunning = false,
  run,
}: {
  agent: Agent;
  servers: McpServer[];
  busy: boolean;
  claudeRunning?: boolean;
  run: Run;
}) {
  const [draft, setDraft] = useState<Draft | null>(null);
  const [jsonImportOpen, setJsonImportOpen] = useState(false);
  const [jsonInput, setJsonInput] = useState("");
  const [formError, setFormError] = useState("");
  const [confirmDeleteId, setConfirmDeleteId] = useState("");
  const transportRef = useRef<HTMLDivElement>(null);
  const transportHover = useFluidHover(transportRef, { axis: "x" });
  const shape = useShape();

  const target = agent === "claude" ? "~/.claude.json" : "~/.codex/config.toml";
  const edit = (patch: Partial<Draft>) => setDraft((d) => (d ? { ...d, ...patch } : d));
  const save = async () => {
    if (!draft) return;
    const input = toInput(draft);
    if (typeof input === "string") {
      setFormError(input);
      return;
    }
    setFormError("");
    if (await run("mcp-save", { mcp: input })) setDraft(null);
  };
  const ready =
    !!draft?.name.trim() && (draft.type === "stdio" ? !!draft.command.trim() : !!draft.url.trim());

  return (
    <section aria-label="MCP 服务" className="flex flex-col gap-4">
      <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>
        启用后写入 {target}；第一次改动前会自动备份原文件。你自己加的服务不会被覆盖。
      </p>

      {claudeRunning && (
        <Banner status="warning" contrast="low" size="compact" icon={AlertTriangle}>
          <BannerTitle>检测到 Claude Code 正在运行</BannerTitle>
          <BannerDescription>
            修改 MCP 配置前请先关闭 Claude Code，否则正在运行的进程可能会覆盖刚写入的配置。
          </BannerDescription>
        </Banner>
      )}

      {servers.length === 0 && draft === null && (
        <Elevated offset={2} shadowLevel={1} className="rounded-xl">
          <Card className="flex flex-col items-center gap-1 rounded-xl px-6 py-10 text-center">
            <p className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
              还没有 MCP 服务
            </p>
            <small className={cn(typeClass("caption"), "text-muted-foreground")}>
              MCP 让助手连接文件、数据库、浏览器等外部工具。
            </small>
          </Card>
        </Elevated>
      )}

      {servers.length > 0 && (
        <Elevated offset={2} shadowLevel={2} className="rounded-xl">
          <Card className="rounded-xl px-4 py-1">
            <ul className="m-0 flex flex-col divide-y divide-border/70 p-0 list-none">
              {servers.map((s) => (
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
                  {!s.external && (
                    <div className="flex items-center gap-1">
                      <Button
                        variant="ghost"
                        size="compact"
                        disabled={busy}
                        onClick={() => {
                          setFormError("");
                          setDraft(toDraft(s));
                        }}
                      >
                        编辑<span className="sr-only"> · {s.name}</span>
                      </Button>
                      <Button
                        variant="tertiary"
                        size="compact"
                        disabled={busy || s.conflict}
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
                            disabled={busy}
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
                          disabled={busy}
                          onClick={() => setConfirmDeleteId(s.id)}
                        >
                          删除<span className="sr-only"> · {s.name}</span>
                        </Button>
                      )}
                    </div>
                  )}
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
              disabled={busy}
              onClick={() => {
                setFormError("");
                setJsonImportOpen(false);
                setDraft(blank);
              }}
            >
              添加 MCP 服务
            </Button>
            <Button
              variant="ghost"
              leadingIcon={Code2}
              disabled={busy}
              onClick={() => {
                setFormError("");
                setJsonImportOpen((v) => !v);
              }}
            >
              从 JSON 导入
            </Button>
          </div>

          {jsonImportOpen && (
            <Elevated offset={2} shadowLevel={1} className="rounded-xl">
              <Card className="flex flex-col gap-2.5 rounded-xl p-4">
                <Field>
                  <FieldLabel htmlFor="mcp-json-import">粘贴标准 MCP JSON（支持 mcpServers 结构）</FieldLabel>
                  <Textarea
                    id="mcp-json-import"
                    rows={5}
                    value={jsonInput}
                    placeholder={'{\n  "mcpServers": {\n    "fetch": { "command": "uvx", "args": ["mcp-server-fetch"] }\n  }\n}'}
                    onChange={(e) => setJsonInput(e.target.value)}
                  />
                </Field>
                {formError && <FieldError>{formError}</FieldError>}
                <div className="flex items-center justify-end gap-2">
                  <Button type="button" variant="ghost" size="compact" onClick={() => setJsonImportOpen(false)}>
                    取消
                  </Button>
                  <Button
                    type="button"
                    variant="primary"
                    size="compact"
                    disabled={!jsonInput.trim()}
                    onClick={() => {
                      const res = parseMcpJsonSnippet(jsonInput);
                      if (typeof res === "string") {
                        setFormError(res);
                        return;
                      }
                      setFormError("");
                      setJsonImportOpen(false);
                      setJsonInput("");
                      setDraft(res);
                    }}
                  >
                    解析并填充表单
                  </Button>
                </div>
              </Card>
            </Elevated>
          )}

          <div className="flex flex-col gap-2 pt-1">
            <span className={cn(typeClass("caption"), "inline-flex items-center gap-1.5 text-muted-foreground")}>
              <Sparkles size={13} aria-hidden="true" />
              常用精选模板（点击一键填好参数）
            </span>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {MCP_PRESETS.map((preset) => (
                <button
                  key={preset.draft.name}
                  type="button"
                  disabled={busy}
                  onClick={() => {
                    setFormError("");
                    setJsonImportOpen(false);
                    setDraft({ ...preset.draft });
                  }}
                  className="flex flex-col items-start gap-0.5 rounded-lg border border-border bg-surface-1 px-3 py-2 text-left transition-colors hover:bg-hover disabled:opacity-50"
                >
                  <span className={cn(typeClass("caption"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                    {preset.label}
                  </span>
                  <span className={cn(typeClass("micro"), "text-muted-foreground")}>{preset.desc}</span>
                </button>
              ))}
            </div>
          </div>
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
                  value={draft.name}
                  maxLength={40}
                  placeholder="例如 filesystem"
                  onChange={(e) => edit({ name: e.target.value })}
                />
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
                        active ? "bg-active text-foreground" : "text-muted-foreground hover:text-foreground",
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
                    <FieldLabel htmlFor="mcp-args">参数（每行一个）</FieldLabel>
                    <Textarea
                      id="mcp-args"
                      rows={3}
                      value={draft.args}
                      placeholder={"-y\n@modelcontextprotocol/server-filesystem"}
                      onChange={(e) => edit({ args: e.target.value })}
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="mcp-env">环境变量（每行一个 名称=值）</FieldLabel>
                    <Textarea
                      id="mcp-env"
                      rows={2}
                      value={draft.env}
                      placeholder="API_KEY=…"
                      onChange={(e) => edit({ env: e.target.value })}
                    />
                    {draft.id && <FieldDescription>已保存的值不会显示；“名称=”留空表示保留原值。</FieldDescription>}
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
                    {draft.id && <FieldDescription>已保存的值不会显示；“名称=”留空表示保留原值。</FieldDescription>}
                  </Field>
                </>
              )}

              {formError && <FieldError>{formError}</FieldError>}

              <div className="flex items-center justify-end gap-2 pt-1">
                <Button type="button" variant="ghost" onClick={() => setDraft(null)}>
                  取消
                </Button>
                <Button type="submit" variant="primary" disabled={busy || !ready}>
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
