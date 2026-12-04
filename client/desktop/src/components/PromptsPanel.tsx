import { useState } from "react";
import { FileText, Plus, Sparkles } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import type { Agent, Prompt, PromptArgs } from "@/lib/desktop";

const PROMPT_TEMPLATES: Array<{ name: string; desc: string; content: string }> = [
  {
    name: "学术论文与文献梳理",
    desc: "严谨中文学术表达、引用溯源、不杜撰参考文献",
    content:
      "请使用严谨、克制的学术风格回答。\n1. 所有结论需基于我提供的文献或数据，严禁编造论文标题、作者或实验数字。\n2. 梳理文献时按「研究问题 → 核心方法 → 关键结论 → 局限性」结构输出。\n3. 润色论文时保留原有专业术语，并简短说明每处修改理由。",
  },
  {
    name: "数据分析与科研绘图",
    desc: "先检查数据异常，给出可复现 Python/R 脚本",
    content:
      "处理表格与实验数据时：\n1. 先输出字段概览、缺失值与异常值检查结果，再做统计分析。\n2. 所有计算与绘图优先给出可直接复现的 Python（pandas/matplotlib）脚本。\n3. 图表字体清晰、配色克制，优先导出高分辨率 PNG 或矢量 SVG。",
  },
  {
    name: "严谨代码开发与审查",
    desc: "先读上下文再改最小范围，改动后必须验证",
    content:
      "修改代码前先阅读相关文件和已有测试：\n1. 保持改动范围最小化，不顺手重构无关代码。\n2. 给出明确的风险点与边界条件。\n3. 每次改动完成后运行对应类型检查与单元测试并汇报结果。",
  },
  {
    name: "直白中文高效沟通",
    desc: "结论先行、少废话、拒绝空洞套话",
    content:
      "全程使用自然、直白的中文沟通：\n1. 结论先行，再给依据和步骤。\n2. 用具体例子与数字代替空泛形容词。\n3. 遇到信息不足时直接指出缺少什么，不盲目猜测。",
  },
];

type Run = (
  action: "prompt-save" | "prompt-enable" | "prompt-delete",
  args: PromptArgs,
) => Promise<boolean>;

// Prompts are local files projected into CLAUDE.md / AGENTS.md by the engine.
export function PromptsPanel({
  agent,
  prompts,
  busy,
  run,
}: {
  agent: Agent;
  prompts: Prompt[];
  busy: boolean;
  run: Run;
}) {
  const [editing, setEditing] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [content, setContent] = useState("");
  const [confirmDeleteId, setConfirmDeleteId] = useState("");
  const target = agent === "claude" ? "CLAUDE.md" : "AGENTS.md";
  const begin = (p?: Prompt) => {
    setConfirmDeleteId("");
    setEditing(p?.id ?? "");
    setName(p?.name ?? "");
    setContent(p?.content ?? "");
  };
  const save = async () => {
    if (await run("prompt-save", { promptId: editing || undefined, name, content })) setEditing(null);
  };

  return (
    <section aria-label="提示词" className="flex flex-col gap-4">
      <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>
        启用后会写入 {target}；你原来手写的内容会先自动备份，不会丢。同一时间只启用一条。
      </p>

      {prompts.length === 0 && editing === null && (
        <Elevated offset={2} shadowLevel={1} className="rounded-xl">
          <Card className="flex flex-col items-center gap-1 rounded-xl px-6 py-10 text-center">
            <p className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
              还没有提示词
            </p>
            <small className={cn(typeClass("caption"), "text-muted-foreground")}>
              例如“用学术语气回答，引用要给出处”。
            </small>
          </Card>
        </Elevated>
      )}

      {prompts.length > 0 && (
        <Elevated offset={2} shadowLevel={2} className="rounded-xl">
          <Card className="rounded-xl px-4 py-1">
            <ul className="m-0 flex flex-col divide-y divide-border/70 p-0 list-none">
              {prompts.map((p) => (
                <li key={p.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted-foreground ring-1 ring-border">
                      <FileText size={15} aria-hidden="true" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className={cn(typeClass("body"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                          {p.name}
                        </span>
                        {p.enabled && (
                          <Badge variant="dot" color="green" size="compact">
                            使用中
                          </Badge>
                        )}
                      </div>
                      <span className={cn(typeClass("caption"), "block truncate text-muted-foreground")}>
                        {p.content.split("\n")[0] || "（空）"}
                      </span>
                    </div>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button variant="ghost" size="compact" disabled={busy} onClick={() => begin(p)}>
                      编辑
                    </Button>
                    <Button
                      variant="tertiary"
                      size="compact"
                      disabled={busy}
                      onClick={() => {
                        setConfirmDeleteId("");
                        void run("prompt-enable", { promptId: p.enabled ? "" : p.id });
                      }}
                    >
                      {p.enabled ? "停用" : "启用"}
                    </Button>
                    {!p.enabled && (
                      confirmDeleteId === p.id ? (
                        <div className="flex items-center gap-1">
                          <Button
                            variant="destructive"
                            size="compact"
                            disabled={busy}
                            onClick={() => {
                              setConfirmDeleteId("");
                              void run("prompt-delete", { promptId: p.id });
                            }}
                          >
                            确认删除
                          </Button>
                          <Button variant="ghost" size="compact" disabled={busy} onClick={() => setConfirmDeleteId("")}>
                            取消
                          </Button>
                        </div>
                      ) : (
                        <Button
                          variant="ghost"
                          size="compact"
                          disabled={busy}
                          onClick={() => setConfirmDeleteId(p.id)}
                        >
                          删除
                        </Button>
                      )
                    )}
                  </div>
                </li>
              ))}
            </ul>
          </Card>
        </Elevated>
      )}

      {editing === null ? (
        <div className="flex flex-col gap-3">
          <div>
            <Button variant="tertiary" leadingIcon={Plus} disabled={busy} onClick={() => begin()}>
              新建提示词
            </Button>
          </div>
          <div className="flex flex-col gap-2 pt-1">
            <span className={cn(typeClass("caption"), "inline-flex items-center gap-1.5 text-muted-foreground")}>
              <Sparkles size={13} aria-hidden="true" />
              常用角色模板（点一下即可编辑保存）
            </span>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {PROMPT_TEMPLATES.map((tpl) => (
                <button
                  key={tpl.name}
                  type="button"
                  disabled={busy}
                  onClick={() => {
                    setEditing("");
                    setName(tpl.name);
                    setContent(tpl.content);
                  }}
                  className="flex flex-col items-start gap-0.5 rounded-lg border border-border bg-surface-1 px-3 py-2 text-left transition-colors hover:bg-hover disabled:opacity-50"
                >
                  <span className={cn(typeClass("caption"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                    {tpl.name}
                  </span>
                  <span className={cn(typeClass("micro"), "text-muted-foreground")}>{tpl.desc}</span>
                </button>
              ))}
            </div>
          </div>
        </div>
      ) : (
        <Elevated offset={2} shadowLevel={2} className="rounded-xl">
          <Card className="flex flex-col gap-3 rounded-xl p-5">
            <Field>
              <FieldLabel htmlFor="prompt-name">名称</FieldLabel>
              <Input
                id="prompt-name"
                aria-label="提示词名称"
                value={name}
                maxLength={80}
                disabled={busy}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <Field>
              <div className="flex items-center justify-between gap-2">
                <FieldLabel htmlFor="prompt-content">内容</FieldLabel>
                <span className={cn(typeClass("micro"), "tabular-nums text-muted-foreground")}>
                  {content.length} 字 · 上限 32 KB
                </span>
              </div>
              <Textarea
                id="prompt-content"
                aria-label="提示词内容"
                value={content}
                rows={9}
                disabled={busy}
                onChange={(e) => setContent(e.target.value)}
              />
            </Field>
            <div className="flex items-center justify-end gap-2 pt-1">
              <Button variant="ghost" disabled={busy} onClick={() => setEditing(null)}>
                取消
              </Button>
              <Button variant="primary" disabled={busy || !name.trim()} onClick={() => void save()}>
                保存
              </Button>
            </div>
          </Card>
        </Elevated>
      )}
    </section>
  );
}
