import { useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { CopyPlus, Download, FileText, Plus, Search, Sparkles, Upload } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import type { Agent, Prompt, PromptArgs } from "@/lib/desktop";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import { PROMPT_TEMPLATES } from "@/lib/prompt-templates";

// Everyday writing first; the developer templates follow.
const EVERYDAY = ["直白中文高效沟通", "学术论文润色", "数据分析洞察", "技术文档撰写"];
const ORDERED_TEMPLATES = [
  ...EVERYDAY.flatMap((name) => PROMPT_TEMPLATES.filter((template) => template.name === name)),
  ...PROMPT_TEMPLATES.filter((template) => !EVERYDAY.includes(template.name)),
];
import {
  PROMPT_MAX_BYTES, PROMPT_MAX_NAME_LENGTH, diffPromptLines, exportPromptLibrary,
  measurePrompt, parsePromptLibrary, splitPromptLibrary, validatePromptName, type PromptDiffLine, type PromptImportEntry,
} from "@/lib/prompt-transfer";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";

type Run = (
  action: "prompt-save" | "prompt-enable" | "prompt-delete",
  args: PromptArgs,
) => Promise<boolean>;

type DraftEntry = Extract<PromptImportEntry, { draft: unknown }>;
type ImportOutcome =
  | { status: "invalid"; row: number; name: string; error: string }
  | { status: "saved" | "failed"; row: number; entry: DraftEntry };

const statuses = [
  { value: "all", label: "全部" },
  { value: "enabled", label: "使用中", text: "仅使用中" },
  { value: "disabled", label: "未启用" },
] as const;
const editorViews = [
  { value: "edit", label: "编辑内容" },
  { value: "preview", label: "安全预览" },
  { value: "compare", label: "对比当前生效" },
] as const;

const headingTags = ["h1", "h2", "h3", "h4", "h5", "h6"] as const;
const comparisonMaxBytes = 64 * 1024;
const comparisonMaxLines = 1000;
const encoder = new TextEncoder();

function exceedsComparisonLimit(content: string): boolean {
  if (content.length > comparisonMaxBytes || encoder.encode(content).length > comparisonMaxBytes) return true;
  let lines = 1;
  for (let newline = content.indexOf("\n"); newline !== -1 && newline < content.length - 1; newline = content.indexOf("\n", newline + 1)) {
    if (++lines > comparisonMaxLines) return true;
  }
  return false;
}

function PromptPreview({ content }: { content: string }) {
  const blocks: ReactNode[] = [];
  const lines = content.split(/\r?\n/);
  for (let index = 0; index < lines.length;) {
    const start = index;
    const line = lines[index++];
    const fence = line.match(/^ {0,3}(`{3,}|~{3,})/);
    const heading = line.match(/^ {0,3}(#{1,6})\s+(.+)$/);
    const ordered = /^\s*\d+[.)]\s+/;
    const unordered = /^\s*[-*+]\s+/;
    const listMarker = ordered.test(line) ? ordered : unordered.test(line) ? unordered : null;
    if (fence) {
      const endFence = new RegExp(`^ {0,3}${fence[1][0]}{${fence[1].length},}\\s*$`);
      while (index < lines.length && !endFence.test(lines[index])) index += 1;
      blocks.push(<pre key={start} className="m-0 overflow-x-auto rounded-md bg-surface-3 p-3"><code>{lines.slice(start + 1, index).join("\n")}</code></pre>);
      if (index < lines.length) index += 1;
    } else if (heading) {
      const Heading = headingTags[heading[1].length - 1];
      blocks.push(<Heading key={start} className="m-0 font-semibold">{heading[2]}</Heading>);
    } else if (listMarker) {
      while (index < lines.length && listMarker.test(lines[index])) index += 1;
      const items = lines.slice(start, index).map((item, itemIndex) => <li key={itemIndex}>{item.replace(listMarker, "")}</li>);
      blocks.push(listMarker === ordered
        ? <ol key={start} start={Number.parseInt(line, 10)} className="m-0 list-decimal pl-6">{items}</ol>
        : <ul key={start} className="m-0 list-disc pl-6">{items}</ul>);
    } else if (line.trim()) {
      blocks.push(<p key={start} className="m-0 whitespace-pre-wrap">{line}</p>);
    }
  }
  return (
    <div role="region" aria-label="安全预览" className="flex max-h-80 min-w-0 flex-col gap-2 overflow-auto rounded-lg border border-border bg-surface-2 p-3 text-sm break-words">
      {blocks.length ? blocks : <p className="m-0 text-muted-foreground">还没有可预览的内容</p>}
    </div>
  );
}

function PromptComparison({ active, content }: { active?: Prompt; content: string }) {
  const current = active?.content;
  const groups = useMemo(() => {
    if (current === undefined) return [];
    if (exceedsComparisonLimit(current) || exceedsComparisonLimit(content)) return null;
    if (current === content) return [];
    const groups: { type: PromptDiffLine["type"]; lines: string[] }[] = [];
    for (const line of diffPromptLines(current, content)) {
      const marker = line.type === "added" ? "+" : line.type === "removed" ? "−" : " ";
      const group = groups.at(-1);
      const text = line.text.replace(/\r\n$/, "␍\n").replace(/\n$/, "");
      const display = `${marker} ${text}${!line.text.endsWith("\n") && line.type !== "same" ? " 〔行末无换行〕" : ""}`;
      if (group?.type === line.type) group.lines.push(display);
      else groups.push({ type: line.type, lines: [display] });
    }
    return groups;
  }, [current, content]);
  return (
    <section aria-label="提示词逐行差异" className="min-w-0 rounded-lg border border-border bg-surface-2">
      <p className={cn(typeClass("caption"), "m-0 px-3 py-2 text-muted-foreground")}>
        {active ? `当前生效「${active.name}」 · − 删除 · + 新增` : "当前没有生效的提示词可供对比。"}
      </p>
      {active && (groups === null ? (
        <p className="m-0 px-3 pb-2 text-sm">内容超出实时对比上限（64 KiB / 1000 行），精简后可查看逐行差异</p>
      ) : groups.length > 0 ? (
        <div className="max-h-80 overflow-auto border-t border-border font-mono text-xs leading-6">
          {groups.map(({ type, lines }, index) => (
            <pre key={index} className={cn(
              "m-0 min-w-max px-3 whitespace-pre",
              type === "added" && "bg-emerald-500/15",
              type === "removed" && "bg-red-500/15",
            )}>{lines.join("\n")}</pre>
          ))}
        </div>
      ) : <p className="m-0 px-3 pb-2 text-sm">内容相同</p>)}
    </section>
  );
}

// The owning window keeps unfinished drafts in memory across panel changes.
export type PromptDrafts = Partial<Record<Agent, { editing: string; name: string; content: string }>>;

// Prompts are local files projected into CLAUDE.md / AGENTS.md by the engine.
export function PromptsPanel({
  agent,
  drafts,
  prompts,
  busy,
  run,
}: {
  agent: Agent;
  drafts?: PromptDrafts;
  prompts: Prompt[];
  busy: boolean;
  run: Run;
}) {
  const [editing, setEditing] = useState<string | null>(() => drafts?.[agent]?.editing ?? null);
  const [name, setName] = useState(() => drafts?.[agent]?.name ?? "");
  const [content, setContent] = useState(() => drafts?.[agent]?.content ?? "");
  useLayoutEffect(() => {
    if (!drafts) return;
    if (editing === null) delete drafts[agent];
    else drafts[agent] = { editing, name, content };
  }, [drafts, agent, editing, name, content]);
  const [editorView, setEditorView] = useState<(typeof editorViews)[number]["value"]>("edit");
  const [comparisonId, setComparisonId] = useState("");
  const [confirmDeleteId, setConfirmDeleteId] = useState("");
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState<(typeof statuses)[number]["value"]>("all");
  const [exportMessage, setExportMessage] = useState("");
  const [importOpen, setImportOpen] = useState(false);
  const [importJson, setImportJson] = useState("");
  const [importError, setImportError] = useState("");
  const [importOutcomes, setImportOutcomes] = useState<ImportOutcome[] | null>(null);
  const [importing, setImporting] = useState(false);
  const mountedRef = useRef(false);
  const agentRef = useRef(agent);
  const importRun = useRef<symbol | null>(null);
  const nameInput = useRef<HTMLInputElement>(null);
  const nameErrorId = useId();
  const counterId = useId();

  useLayoutEffect(() => {
    mountedRef.current = true;
    if (agentRef.current !== agent) {
      agentRef.current = agent;
      setImporting(false);
      setImportError("");
      setImportOutcomes(null);
    }
    return () => {
      mountedRef.current = false;
      importRun.current = null;
    };
  }, [agent]);

  const target = agent === "claude" ? "CLAUDE.md" : "AGENTS.md";
  const active = prompts.find((prompt) => prompt.enabled);
  const query = search.trim().toLowerCase();
  const visiblePrompts = prompts.filter((prompt) =>
    (status === "all" || prompt.enabled === (status === "enabled"))
    && (!query || prompt.name.toLowerCase().includes(query) || prompt.content.toLowerCase().includes(query)),
  );
  const locked = busy || importing;
  const oversized = useMemo(() => {
    const encoder = new TextEncoder();
    return new Set(prompts.filter((p) => encoder.encode(p.content).length > PROMPT_MAX_BYTES).map((p) => p.id));
  }, [prompts]);
  const metrics = useMemo(() => measurePrompt(content), [content]);
  const overLimit = metrics.bytes > PROMPT_MAX_BYTES;
  const nameError = validatePromptName(name);
  const imported = importOutcomes?.filter((outcome) => outcome.status === "saved").length ?? 0;
  const invalid = importOutcomes?.filter((outcome) => outcome.status === "invalid").length ?? 0;
  const retryEntries = importOutcomes?.flatMap((outcome) => outcome.status === "failed" ? [outcome.entry] : []) ?? [];

  function begin(draft?: Pick<Prompt, "name" | "content">, id = "") {
    setConfirmDeleteId("");
    setEditing(id);
    setEditorView("edit");
    setName(draft?.name ?? "");
    setContent(draft?.content ?? "");
    nameInput.current?.focus();
  }

  function duplicate(prompt: Prompt) {
    const suffix = "（副本）";
    const base = Array.from(prompt.name).slice(0, PROMPT_MAX_NAME_LENGTH - suffix.length).join("");
    begin({ name: base + suffix, content: prompt.content });
  }

  async function save() {
    if (locked || nameError || overLimit) return;
    const saving = drafts?.[agent];
    if (await run("prompt-save", { promptId: editing || undefined, name, content })) {
      if (drafts && drafts[agent] === saving) delete drafts[agent];
      if (mountedRef.current) setEditing(null);
    }
  }

  async function exportLibrary(split = false) {
    try {
      const destination = await exportPromptLibrary(agent, split ? splitPromptLibrary(prompts) : prompts);
      setExportMessage(destination === "clipboard" ? "提示词库 JSON 已复制到剪贴板" : "已开始下载提示词库 JSON");
    } catch {
      setExportMessage("无法复制或下载提示词库，请重试。");
    }
  }

  async function saveImportEntries(entries: PromptImportEntry[]) {
    if (locked || importRun.current || !mountedRef.current || agentRef.current !== agent) return;
    const token = Symbol();
    importRun.current = token;
    const isCurrent = () => mountedRef.current && agentRef.current === agent && importRun.current === token;
    setConfirmDeleteId("");
    setImporting(true);
    setImportError("");
    try {
      const outcomes: ImportOutcome[] = [];
      for (const entry of entries) {
        if (!isCurrent()) return;
        if ("error" in entry) {
          outcomes.push({ ...entry, status: "invalid" });
        } else {
          let saved = false;
          try {
            saved = await run("prompt-save", entry.draft);
          } catch {
            // Keep this entry available for retry and continue with the next row.
          }
          outcomes.push({ status: saved ? "saved" : "failed", row: entry.row, entry });
        }
      }
      if (isCurrent()) {
        const updated = new Map(outcomes.map((outcome) => [outcome.row, outcome]));
        setImportOutcomes((previous) => previous?.map((outcome) => updated.get(outcome.row) ?? outcome) ?? outcomes);
      }
    } finally {
      if (isCurrent()) {
        importRun.current = null;
        setImporting(false);
      }
    }
  }

  function importLibrary() {
    try {
      void saveImportEntries(parsePromptLibrary(importJson));
    } catch (error) {
      setImportError(error instanceof Error ? error.message : "无法读取提示词库 JSON");
    }
  }

  return (
    <section aria-label="提示词" className="flex flex-col gap-4">
      <div className={cn(typeClass("caption"), "m-0 text-muted-foreground")} title={`写入 ${target}`}>
        给 {agent === "claude" ? "Claude" : "Codex"} 设置常用的回答规则，新对话生效，每次只能启用一条。原来手写的规则会先自动备份。
        <details className="ml-1 inline-block align-top">
          <summary className="cursor-pointer text-muted-foreground hover:text-foreground">保存在哪里？</summary>
          <code className="mt-1 block break-all">{target}</code>
        </details>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <Button variant="primary" leadingIcon={Plus} disabled={locked || editing !== null} onClick={() => begin()}>
          新建提示词
        </Button>
        <Button variant="tertiary" leadingIcon={Upload} disabled={locked} aria-expanded={importOpen} onClick={() => setImportOpen(!importOpen)}>
          导入 JSON
        </Button>
        <Button variant="tertiary" leadingIcon={Download} disabled={locked || !prompts.length} onClick={() => void exportLibrary()}>
          导出提示词库 (JSON)
        </Button>
      </div>
      {oversized.size > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span>有 {oversized.size} 条提示词超过 32 KiB。原始 JSON 保留全文，无法整条导入。分段导入后会保存为多条草稿，每次只能启用一条。</span>
          <Button variant="tertiary" size="compact" disabled={locked} onClick={() => void exportLibrary(true)}>分段导出 JSON</Button>
        </div>
      )}
      {exportMessage && <p role="status" className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>{exportMessage}</p>}

      {importOpen && (
        <Elevated offset={2} shadowLevel={1} className="rounded-xl">
          <Card className="flex flex-col gap-3 rounded-xl p-4">
            <Field>
              <FieldLabel htmlFor="prompt-import-json">提示词库 JSON</FieldLabel>
              <Textarea
                id="prompt-import-json"
                value={importJson}
                rows={5}
                placeholder="粘贴导出的提示词库 JSON"
                disabled={locked}
                onChange={(event) => {
                  setImportJson(event.target.value);
                  setImportError("");
                  setImportOutcomes(null);
                }}
              />
            </Field>
            <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>导入的提示词将保存到当前助手，初始状态为未启用。</p>
            {importError && <p role="alert" className="m-0 text-sm text-destructive">{importError}</p>}
            {importing && <p role="status" className="m-0 text-sm">正在逐条保存…</p>}
            {importOutcomes && (
              <div className="rounded-md bg-surface-2 p-3 text-sm">
                <p role="status" className="m-0">已导入 {imported} 条 · 无效 {invalid} 条 · 保存失败 {retryEntries.length} 条</p>
                {(invalid > 0 || retryEntries.length > 0) && (
                  <ul className="mb-0 mt-2 max-h-36 list-disc overflow-auto pl-5 text-muted-foreground">
                    {importOutcomes.map((outcome) => {
                      if (outcome.status === "saved") return null;
                      const label = outcome.status === "invalid" ? outcome.name : outcome.entry.draft.name;
                      return <li key={outcome.row}>第 {outcome.row} 条 {label.slice(0, 80)} · {outcome.status === "invalid" ? outcome.error : "保存失败"}</li>;
                    })}
                  </ul>
                )}
              </div>
            )}
            <div className="flex flex-wrap justify-end gap-2">
              <Button variant="ghost" disabled={locked} onClick={() => setImportOpen(false)}>关闭</Button>
              {retryEntries.length > 0 && (
                <Button variant="tertiary" disabled={locked} onClick={() => void saveImportEntries(retryEntries)}>重试失败条目</Button>
              )}
              <Button variant="primary" disabled={locked || !importJson.trim() || importOutcomes !== null} onClick={importLibrary}>
                开始导入
              </Button>
            </div>
          </Card>
        </Elevated>
      )}

      {editing !== null && (
        <Elevated offset={2} shadowLevel={2} className="rounded-xl">
          <Card className="flex flex-col gap-3 rounded-xl p-5">
            <Field>
              <FieldLabel htmlFor="prompt-name">名称</FieldLabel>
              <Input
                ref={nameInput}
                id="prompt-name"
                aria-label="提示词名称"
                value={name}
                autoFocus
                aria-invalid={!!name && !!nameError}
                aria-describedby={name && nameError ? nameErrorId : undefined}
                disabled={locked}
                onChange={(event) => setName(event.target.value)}
              />
              {name && nameError && <p id={nameErrorId} className="m-0 text-sm text-destructive">{nameError}</p>}
            </Field>
            <div className="flex flex-wrap gap-1" role="group" aria-label="提示词编辑视图">
              {editorViews.map((view) => (
                <Button key={view.value} variant={editorView === view.value ? "primary" : "tertiary"} size="compact"
                  aria-pressed={editorView === view.value} disabled={locked} onClick={() => setEditorView(view.value)}>
                  {view.label}
                </Button>
              ))}
            </div>
            <Field>
              <div className="flex flex-wrap items-center justify-between gap-2">
                {editorView === "edit" && <FieldLabel htmlFor="prompt-content">内容</FieldLabel>}
                <span id={counterId} className={cn(typeClass("caption"), "tabular-nums", overLimit ? "text-destructive" : "text-muted-foreground")}>
                  {metrics.characters} 字符 · {metrics.bytes} B（上限 32 KiB）· ~{metrics.tokens} tokens（估算）
                  {overLimit && " · 已超出上限"}
                </span>
              </div>
              {editorView === "edit" && (
                <Textarea id="prompt-content" aria-label="提示词内容" aria-describedby={counterId} aria-invalid={overLimit}
                  value={content} rows={9} disabled={locked} onChange={(event) => setContent(event.target.value)} />
              )}
              {editorView === "preview" && <PromptPreview content={content} />}
              {editorView === "compare" && <PromptComparison active={active} content={content} />}
            </Field>
            <div className="flex items-center justify-end gap-2 pt-1">
              <Button variant="ghost" disabled={locked} onClick={() => setEditing(null)}>取消</Button>
              <Button variant="primary" disabled={locked || !!nameError || overLimit} onClick={() => void save()}>保存</Button>
            </div>
          </Card>
        </Elevated>
      )}

      {prompts.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-40 flex-1">
            <Search size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
            <Input type="search" aria-label="搜索提示词" placeholder="搜索名称或内容" className="pl-9"
              value={search} onChange={(event) => setSearch(event.target.value)} />
          </div>
          <div className="flex flex-wrap gap-1" role="group" aria-label="提示词状态筛选">
            {statuses.map((option) => (
              <Button key={option.value} variant={status === option.value ? "primary" : "tertiary"} size="compact"
                aria-pressed={status === option.value} aria-label={option.label} disabled={locked}
                onClick={() => { setStatus(option.value); setConfirmDeleteId(""); }}>
                {"text" in option ? option.text : option.label}
              </Button>
            ))}
          </div>
        </div>
      )}

      {visiblePrompts.length > 0 ? (
        <Elevated offset={2} shadowLevel={2} className="rounded-xl">
          <Card className="rounded-xl px-4 py-1">
            <ul className="m-0 flex list-none flex-col divide-y divide-border/70 p-0">
              {visiblePrompts.map((prompt) => (
                <li key={prompt.id} className="flex flex-col gap-2 py-3">
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex min-w-36 flex-1 items-center gap-3">
                      <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted-foreground ring-1 ring-border">
                        <FileText size={15} aria-hidden="true" />
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className={cn(typeClass("body"), "break-all text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                            {prompt.name}
                          </span>
                          {prompt.enabled && <Badge variant="dot" color="green" size="compact">使用中</Badge>}
                          {oversized.has(prompt.id) && <span className="text-xs text-muted-foreground">完整备份 · 超过 32 KiB</span>}
                        </div>
                        <span className={cn(typeClass("caption"), "block truncate text-muted-foreground")}>
                          {prompt.content.split("\n", 1)[0] || "（空）"}
                        </span>
                      </div>
                    </div>
                    <div className="flex flex-wrap items-center gap-1">
                      <Button variant="ghost" size="compact" disabled={locked || editing !== null} onClick={() => begin(prompt, prompt.id)}>编辑</Button>
                      <Button variant="ghost" size="compact" leadingIcon={CopyPlus} disabled={locked || editing !== null} onClick={() => duplicate(prompt)}>复制一份</Button>
                      {!prompt.enabled && (
                        <Button variant="ghost" size="compact" disabled={locked} aria-expanded={comparisonId === prompt.id}
                          onClick={() => setComparisonId(comparisonId === prompt.id ? "" : prompt.id)}>
                          对比当前生效
                        </Button>
                      )}
                      <Button variant="tertiary" size="compact" disabled={locked}
                        onClick={() => { setConfirmDeleteId(""); void run("prompt-enable", { promptId: prompt.enabled ? "" : prompt.id }); }}>
                        {prompt.enabled ? "停用" : "启用"}
                      </Button>
                      {!prompt.enabled && (confirmDeleteId === prompt.id ? (
                        <>
                          <Button variant="destructive" size="compact" disabled={locked}
                            onClick={() => { setConfirmDeleteId(""); void run("prompt-delete", { promptId: prompt.id }); }}>
                            确认删除
                          </Button>
                          <Button variant="ghost" size="compact" disabled={locked} onClick={() => setConfirmDeleteId("")}>取消</Button>
                        </>
                      ) : (
                        <Button variant="ghost" size="compact" disabled={locked || editing === prompt.id} onClick={() => setConfirmDeleteId(prompt.id)}>删除</Button>
                      ))}
                    </div>
                  </div>
                  {comparisonId === prompt.id && !prompt.enabled && <PromptComparison active={active} content={prompt.content} />}
                </li>
              ))}
            </ul>
          </Card>
        </Elevated>
      ) : (prompts.length > 0 || editing === null) && (
        <Elevated offset={2} shadowLevel={1} className="rounded-xl">
          <Card className="flex flex-col items-center gap-1 rounded-xl px-6 py-7 text-center">
            <p className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
              {prompts.length ? "没有匹配的提示词" : "还没有提示词"}
            </p>
            {!prompts.length && (
              <small className={cn(typeClass("caption"), "text-muted-foreground")}>例如“用学术语气回答，引用要给出处”。</small>
            )}
          </Card>
        </Elevated>
      )}

      {editing === null && (
        <section aria-label="提示词模板" className="flex flex-col gap-2">
          <h2 className={cn(typeClass("subtitle"), "m-0 inline-flex items-center gap-2 text-foreground")}>
            <Sparkles size={15} className="text-primary" aria-hidden="true" />
            提示词模板
          </h2>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 xl:grid-cols-3">
            {ORDERED_TEMPLATES.map((template) => (
              <button key={template.name} type="button" disabled={locked} onClick={() => begin(template)}
                className="flex flex-col items-start gap-1 rounded-lg border border-border bg-surface-1 px-3 py-2.5 text-left transition-colors hover:border-foreground/40 hover:bg-hover focus-visible:outline-2 focus-visible:outline-primary disabled:opacity-50">
                <Badge variant="solid" color="gray" size="compact">{template.category}</Badge>
                <span className={cn(typeClass("body"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                  {template.name}
                </span>
                <span className={cn(typeClass("caption"), "text-muted-foreground")}>{template.description}</span>
              </button>
            ))}
          </div>
        </section>
      )}
    </section>
  );
}
