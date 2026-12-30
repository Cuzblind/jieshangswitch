import { useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { BookOpen, Check, Copy, Download, FileArchive, Flame, Lock, RefreshCw, Search, Sparkles, Terminal } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import type { Agent, RemoteSkillItem, RemoteSkillsCatalog, Skill } from "@/lib/desktop";

type Run = (
  action: "skill-import" | "skill-import-zip" | "skill-install-remote" | "skill-enable" | "skill-disable" | "skill-delete",
  dir: string,
) => Promise<boolean>;

type CatalogSort = "recommended" | "popular" | "latest";
type BatchAction = "skill-enable" | "skill-disable";
type BatchResult = { dir: string; name: string; status: "success" | "failed" | "skipped"; error?: string };
type SkillBatch = {
  action: BatchAction;
  phase: "running" | "stopping" | "stopped" | "complete";
  total: number;
  current?: string;
  results: BatchResult[];
};

const localStatuses = [
  { value: "all", label: "全部" },
  { value: "enabled", label: "已启用" },
  { value: "disabled", label: "未启用" },
  { value: "conflict", label: "冲突" },
  { value: "external", label: "未由接上AI 管理" },
] as const;
const batchLabels = { "skill-enable": "启用", "skill-disable": "停用" };
const batchResultLabels = { success: "成功", failed: "失败", skipped: "未执行" };

const other = (agent: Agent) => (agent === "claude" ? "Codex" : "Claude");

function getLocalStatus(skill: Skill) {
  if (!skill.managed) return "external";
  if (skill.conflict) return "conflict";
  return skill.enabled ? "enabled" : "disabled";
}

function getSkillProvenance(skill: Skill) {
  if (!skill.managed) return "你自己放进来的，未由接上AI 管理";
  const source = "source" in skill ? skill.source : undefined;
  if (source === "remote") return "官方广场 · 由接上AI 管理";
  if (source === "zip") return "ZIP 导入 · 由接上AI 管理";
  if (skill.origin) return `从 ${formatSupportedAgents([skill.origin])} 导入 · 由接上AI 管理`;
  return "由接上AI 管理（来源未记录）";
}

function SkillDetails({ skill, target }: { skill: Skill; target: string }) {
  const livePath = `${target}/${skill.dir}`;
  return (
    <div role="region" aria-label={`${skill.name} 详情`} className="basis-full space-y-2 rounded-lg border border-border bg-surface-2 p-3 text-sm">
      <dl className="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
        <dt className="text-muted-foreground">来源</dt>
        <dd className="m-0">{getSkillProvenance(skill)}</dd>
        <dt className="text-muted-foreground">存放位置</dt>
        <dd className="m-0 break-all"><code>{livePath}</code></dd>
        {skill.managed && (
          <>
            <dt className="text-muted-foreground">备份位置</dt>
            <dd className="m-0 break-all"><code>~/.jieshangai/skills/files/{skill.dir}</code></dd>
          </>
        )}
        <dt className="text-muted-foreground">描述</dt>
        <dd className="m-0 whitespace-pre-wrap break-words">{skill.description || "暂无描述"}</dd>
      </dl>
      {skill.conflict && (
        <div className="rounded-md bg-amber-500/10 p-2">
          <p className="m-0 font-medium">同名路径已被占用</p>
          <p className="mb-0 mt-1 break-words">
            接上AI 无法写入 <code className="break-all">{livePath}</code>。先将现有文件或文件夹移到助手的 Skills 目录之外并保留备份，再重新打开 Skills 页面，找到这项并点击「启用」。
          </p>
        </div>
      )}
    </div>
  );
}

function formatSupportedAgents(agents: string[]): string {
  if (!agents || agents.length === 0) return "Claude Code / Codex";
  return agents
    .map((a) => (a === "claude" ? "Claude Code" : a === "codex" ? "Codex" : a))
    .join(" · ");
}

function supportsAgent(item: RemoteSkillItem, agent: Agent) {
  return !item.supported_agents?.length || item.supported_agents.some(a => a.trim().toLowerCase() === agent);
}

function formatUsageCount(count?: number): string {
  const n = count ?? 0;
  if (n >= 10000) return `${(n / 10000).toFixed(1)}w`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

// Skills are folders with a SKILL.md. The engine only removes folders it
// marked itself, so a skill the user added by hand is listed but left alone.
export function SkillsPanel({
  agent,
  skills,
  busy,
  run,
  catalog,
  catalogLoading = false,
  catalogError = "",
  connected,
  onRefreshCatalog,
  onRecharge,
  onGoHome,
}: {
  agent: Agent;
  skills: Skill[];
  busy: boolean;
  run: Run;
  catalog?: RemoteSkillsCatalog;
  catalogLoading?: boolean;
  catalogError?: string;
  connected?: boolean;
  onRefreshCatalog?: () => void;
  onRecharge?: () => void;
  onGoHome?: () => void;
}) {
  const target = agent === "claude" ? "~/.claude/skills" : "~/.codex/skills";
  const [sectionTab, setSectionTab] = useState<"all" | "installed" | "store">("all");
  const [selectedCategory, setSelectedCategory] = useState("all");
  const [sortBy, setSortBy] = useState<CatalogSort>("recommended");
  const [searchQuery, setSearchQuery] = useState("");
  const [installingSlug, setInstallingSlug] = useState("");
  const [copiedSlug, setCopiedSlug] = useState("");
  const [copyHint, setCopyHint] = useState("");
  const [confirmDeleteDir, setConfirmDeleteDir] = useState("");
  const [localStatus, setLocalStatus] = useState<(typeof localStatuses)[number]["value"]>("all");
  const [detailDir, setDetailDir] = useState("");
  const [detailSlug, setDetailSlug] = useState("");
  const [selectedDirs, setSelectedDirs] = useState(() => new Set<string>());
  const [batch, setBatch] = useState<SkillBatch | null>(null);
  const mountedRef = useRef(false);
  const agentRef = useRef(agent);
  const batchController = useRef<AbortController | null>(null);
  const statusName = useId();

  useLayoutEffect(() => {
    mountedRef.current = true;
    if (agentRef.current !== agent) {
      agentRef.current = agent;
      setSelectedDirs(new Set());
      setBatch(null);
    }
    return () => {
      mountedRef.current = false;
      batchController.current?.abort();
      batchController.current = null;
    };
  }, [agent]);

  const installedDirs = useMemo(() => new Set(skills.map((s) => s.dir)), [skills]);
  const query = searchQuery.trim().toLowerCase();
  const visibleSkills = skills.filter((skill) =>
    (localStatus === "all" || localStatus === getLocalStatus(skill))
    && [skill.name, skill.dir, skill.description].some((value) => value?.toLowerCase().includes(query)),
  );
  const selectedSkills = skills.filter((skill) => selectedDirs.has(skill.dir) && skill.managed && !skill.conflict);
  const canEnable = selectedSkills.some((skill) => !skill.enabled);
  const canDisable = selectedSkills.some((skill) => skill.enabled);
  const batchRunning = batch?.phase === "running" || batch?.phase === "stopping";
  const locked = busy || batchRunning;
  const batchSuccesses = batch?.results.filter(({ status }) => status === "success").length ?? 0;
  const batchFailures = batch?.results.filter(({ status }) => status === "failed").length ?? 0;

  // Nothing installed and nothing in the store: one card says so, not two.
  const storeEmpty = !!catalog && catalog.items.length === 0 && !searchQuery.trim();
  const showCatalogSection =
    catalog !== undefined ||
    catalogLoading ||
    !!catalogError ||
    onRefreshCatalog !== undefined ||
    connected === false;

  const filteredItems = useMemo(() => {
    const labels = new Map(catalog?.categories.map(({ id, label }) => [id, label]));
    const matched = (catalog?.items ?? []).filter((item) => {
      if (selectedCategory !== "all" && item.category !== selectedCategory) return false;
      return [item.title, item.summary, item.slug, item.category, labels.get(item.category)]
        .some((value) => value?.toLowerCase().includes(query));
    });
    const sorted = [...matched];
    if (sortBy === "popular") {
      sorted.sort((a, b) => (b.install_count ?? 0) - (a.install_count ?? 0) || a.sort_order - b.sort_order || a.id - b.id);
    } else if (sortBy === "latest") {
      sorted.sort((a, b) => (b.created_at || b.updated_at || 0) - (a.created_at || a.updated_at || 0) || b.id - a.id);
    } else {
      sorted.sort((a, b) => a.sort_order - b.sort_order || a.id - b.id);
    }
    return sorted;
  }, [catalog?.items, catalog?.categories, selectedCategory, query, sortBy]);

  function toggleSelected(dir: string) {
    setSelectedDirs((previous) => {
      const next = new Set(previous);
      if (next.has(dir)) next.delete(dir);
      else next.add(dir);
      return next;
    });
  }

  async function runBatch(action: BatchAction) {
    if (locked || batchController.current || !mountedRef.current || agentRef.current !== agent) return;
    const queued = selectedSkills.filter((skill) => skill.enabled === (action === "skill-disable"));
    if (queued.length === 0) return;
    const controller = new AbortController();
    batchController.current = controller;
    const isCurrent = () => mountedRef.current && agentRef.current === agent && batchController.current === controller;
    setConfirmDeleteDir("");
    const total = queued.length;
    const results: BatchResult[] = [];
    try {
      for (const { dir, name } of queued) {
        if (!isCurrent()) return;
        if (controller.signal.aborted) break;
        setBatch({ action, phase: "running", total, current: name, results: [...results] });
        let succeeded = false;
        let error: string | undefined;
        try {
          succeeded = await run(action, dir);
        } catch (reason) {
          if (reason instanceof Error) error = reason.message;
        }
        if (!isCurrent()) return;
        results.push({ dir, name, status: succeeded ? "success" : "failed", error });
        if (succeeded) {
          setSelectedDirs((previous) => {
            const next = new Set(previous);
            next.delete(dir);
            return next;
          });
        }
        setBatch((previous) => previous && { ...previous, current: undefined, results: [...results] });
        // Give the Stop button an event turn even when a callback resolves immediately.
        if (results.length < total && !controller.signal.aborted) {
          await new Promise<void>((resolve) => window.setTimeout(resolve, 0));
        }
      }
      if (!isCurrent()) return;
      const skipped = queued.slice(results.length).map(({ dir, name }): BatchResult => ({ dir, name, status: "skipped" }));
      setBatch({ action, phase: skipped.length ? "stopped" : "complete", total, results: [...results, ...skipped] });
    } finally {
      if (isCurrent()) batchController.current = null;
    }
  }

  function stopBatch() {
    batchController.current?.abort();
    setBatch((previous) => previous?.phase === "running" ? { ...previous, phase: "stopping" } : previous);
  }

  async function handleRemoteInstall(item: RemoteSkillItem) {
    if (!supportsAgent(item,agent)) return;
    setInstallingSlug(item.slug);
    try {
      await run("skill-install-remote", item.slug);
    } finally {
      setInstallingSlug("");
    }
  }

  async function handleCopyCommand(item: RemoteSkillItem) {
    const cmd = (item.install_command || "").trim();
    if (!cmd) return;
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(cmd);
        setCopiedSlug(item.slug);
        setCopyHint("");
        window.setTimeout(() => setCopiedSlug((cur) => (cur === item.slug ? "" : cur)), 2500);
        return;
      }
    } catch {
      /* Fallback message below when clipboard API is unavailable */
    }
    setCopyHint(`请手动复制：${cmd}`);
  }

  const showLocal = sectionTab !== "store";
  const showStore = showCatalogSection && sectionTab !== "installed";
  const entitlement = catalog?.entitlement;
  const showUnlockProgress =
    !!entitlement &&
    !entitlement.premium_unlocked &&
    entitlement.threshold_fen > 0;
  const paidYuan = entitlement ? Math.round((entitlement.paid_fen / 100) * 100) / 100 : 0;
  const thresholdYuan = entitlement ? Math.round((entitlement.threshold_fen / 100) * 100) / 100 : 0;
  const remainingYuan = Math.max(0, Math.round(((entitlement?.threshold_fen ?? 0) - (entitlement?.paid_fen ?? 0)) / 100 * 100) / 100);
  const unlockPct =
    entitlement && entitlement.threshold_fen > 0
      ? Math.min(100, Math.max(0, Math.round((entitlement.paid_fen / entitlement.threshold_fen) * 100)))
      : 0;

  return (
    <section aria-label="Skills" className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        {showCatalogSection && (
          <div className="inline-flex items-center gap-0.5 rounded-lg bg-surface-2 p-0.5 ring-1 ring-border" role="group" aria-label="Skills 视图切换">
            {(
              [
                { id: "all", label: "总览" },
                { id: "installed", label: `已安装 (${skills.length})` },
                { id: "store", label: `官方广场${catalog ? ` (${catalog.items.length})` : ""}` },
              ] as const
            ).map((tab) => (
              <button
                key={tab.id}
                type="button"
                aria-pressed={sectionTab === tab.id}
                onClick={() => setSectionTab(tab.id)}
                className={cn(
                  "rounded-md px-2.5 py-1 text-xs font-medium transition-none",
                  sectionTab === tab.id ? "choice-active" : "choice-idle",
                )}
              >
                {tab.label}
              </button>
            ))}
          </div>
        )}
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <details className={cn(typeClass("caption"), "rounded-lg border border-border bg-surface-1")}>
            <summary className="cursor-pointer rounded-lg px-2.5 py-1.5 font-medium text-foreground focus-visible:outline-2 focus-visible:outline-primary">
              导入要求
            </summary>
            <ul className="mb-2 mt-1 max-w-sm list-disc space-y-1 pl-7 pr-3 text-muted-foreground">
              <li>ZIP 里要有 <code>SKILL.md</code>，放在最外层，或放在唯一的那个文件夹里。</li>
              <li>一个 ZIP 只放一个 Skill，它用到的脚本和资料放在同一个文件夹里。</li>
              <li>如果已经装过同名 Skill，先停用或删除旧的再导入。</li>
            </ul>
          </details>
          <Button
            variant="tertiary"
            size="compact"
            leadingIcon={FileArchive}
            disabled={locked}
            onClick={() => void run("skill-import-zip", "")}
          >
            从 ZIP 导入
          </Button>
        </div>
      </div>

      <div className="relative">
        <Search size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
        <Input type="search" value={searchQuery} onChange={(event) => setSearchQuery(event.target.value)}
          aria-label="搜索 Skills" placeholder="搜索本地与官方 Skill" className="pl-9" />
      </div>

      {batch && (
        <section aria-label="Skill 批量操作结果" className="space-y-2 rounded-lg border border-border bg-surface-2 p-3 text-sm">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="m-0" role="status">
              批量{batchLabels[batch.action]}
              {batch.phase === "stopping" && ` · 正在停止${batch.current ? `，等待「${batch.current}」完成` : ""}`}
              {batch.phase === "running" && ` · 已处理 ${batch.results.length}/${batch.total}${batch.current ? ` · 正在处理「${batch.current}」` : ""}`}
              {batch.phase === "complete" && `完成 · 成功 ${batchSuccesses} 项 · 失败 ${batchFailures} 项`}
              {batch.phase === "stopped" && `已停止 · 成功 ${batchSuccesses} 项 · 失败 ${batchFailures} 项 · 未执行 ${batch.total - batchSuccesses - batchFailures} 项`}
            </p>
            {batchRunning && <Button variant="tertiary" size="compact" disabled={batch.phase === "stopping"} onClick={stopBatch}>停止</Button>}
          </div>
          {batchRunning && <progress aria-label="批量操作进度" max={batch.total} value={batch.results.length} className="block h-1.5 w-full accent-primary" />}
          {batch.results.length > 0 && (
            <ul className="m-0 max-h-36 list-disc space-y-0.5 overflow-auto pl-5 text-muted-foreground">
              {batch.results.map((result) => (
                <li key={result.dir}>{result.name} · {batchResultLabels[result.status]}{result.error && ` · ${result.error}`}</li>
              ))}
            </ul>
          )}
        </section>
      )}

      {showLocal && (
      <div className="flex flex-col gap-3">
        <div className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>
          给助手装上专门的本领，比如写论文、做表格。启用后新对话自动用上；交给接上AI 管理后，{other(agent)} 也能一键启用。
          <details className="ml-1 inline-block align-top">
            <summary className="cursor-pointer text-muted-foreground hover:text-foreground">保存在哪里？</summary>
            <code className="mt-1 block break-all">{target}</code>
          </details>
        </div>
        {skills.length > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1" role="radiogroup" aria-label="本地 Skill 状态筛选">
              {localStatuses.map(({ value, label }) => (
                <label key={value} className={cn("relative cursor-pointer rounded-md border px-2.5 py-1 text-xs font-medium focus-within:outline-2 focus-within:outline-primary",
                  localStatus === value ? "choice-active border-transparent" : "choice-idle border-border")}>
                  <input type="radio" name={statusName} checked={localStatus === value} className="sr-only"
                    onChange={() => { setLocalStatus(value); setConfirmDeleteDir(""); }} />
                  {label}
                </label>
              ))}
            </div>
            {skills.some((skill) => skill.managed && !skill.conflict) && (
              <div className="flex flex-wrap items-center gap-1" role="group" aria-label="批量管理 Skills">
                <span className={cn(typeClass("caption"), "mr-1 text-muted-foreground")}>已选 {selectedSkills.length} 项</span>
                {selectedSkills.length > 0 && (
                  <Button variant="ghost" size="compact" disabled={locked} onClick={() => setSelectedDirs(new Set())}>取消选择</Button>
                )}
                <Button variant="tertiary" size="compact" disabled={locked || !canEnable} onClick={() => void runBatch("skill-enable")}>批量启用</Button>
                <Button variant="tertiary" size="compact" disabled={locked || !canDisable} onClick={() => void runBatch("skill-disable")}>批量停用</Button>
              </div>
            )}
          </div>
        )}

        {skills.length === 0 && (
          <Elevated offset={2} shadowLevel={1} className="rounded-xl">
            <Card className="flex flex-col items-center gap-1 rounded-xl px-6 py-7 text-center">
              <p className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                {storeEmpty ? "还没有可用的 Skill" : "还没有装 Skill"}
              </p>
              <small className={cn(typeClass("caption"), "text-muted-foreground")}>
                {storeEmpty
                  ? "官方广场暂时没有内容。如果你有 Skill 压缩包，可以直接导入。"
                  : "可以在下方官方广场一键安装，也可以从 ZIP 文件导入。"}
              </small>
              {storeEmpty && (
                <div className="mt-2 flex flex-wrap justify-center gap-2">
                  <Button variant="tertiary" size="compact" leadingIcon={FileArchive} disabled={locked} onClick={() => void run("skill-import-zip", "")}>从 ZIP 导入</Button>
                  {onRefreshCatalog && <Button variant="ghost" size="compact" disabled={catalogLoading} onClick={onRefreshCatalog}>刷新广场</Button>}
                </div>
              )}
            </Card>
          </Elevated>
        )}

        {skills.length > 0 && visibleSkills.length === 0 && (
          <p className={cn(typeClass("caption"), "m-0 rounded-lg border border-border px-4 py-5 text-center text-muted-foreground")}>
            没有匹配的本地 Skill
          </p>
        )}
        {visibleSkills.length > 0 && (
          <Elevated offset={2} shadowLevel={2} className="rounded-xl">
            <Card className="rounded-xl px-4 py-1">
              <ul className="m-0 flex flex-col divide-y divide-border/70 p-0 list-none">
                {visibleSkills.map((s) => (
                  <li key={s.dir} className="flex flex-wrap items-center justify-between gap-3 py-2.5">
                    <div className="flex min-w-0 flex-1 items-center gap-3">
                      {s.managed && !s.conflict && (
                        <input type="checkbox" aria-label={`选择 ${s.name}`} checked={selectedDirs.has(s.dir)}
                          disabled={locked} onChange={() => toggleSelected(s.dir)} className="size-4 shrink-0 accent-primary" />
                      )}
                      <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-muted-foreground ring-1 ring-border">
                        <BookOpen size={15} aria-hidden="true" />
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className={cn(typeClass("body"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                            {s.name}
                          </span>
                          {s.managed && s.enabled && (
                            <Badge variant="dot" color="green" size="compact">
                              使用中
                            </Badge>
                          )}
                          {!s.managed && (
                            <Badge variant="solid" color="gray" size="compact">
                              未管理
                            </Badge>
                          )}
                          {s.conflict && (
                            <Badge variant="solid" color="amber" size="compact">
                              同名文件夹
                            </Badge>
                          )}
                        </div>
                        {detailDir !== s.dir && (
                          <span className={cn(typeClass("caption"), "block truncate text-muted-foreground")}>{s.description || s.dir}</span>
                        )}
                      </div>
                    </div>
                    <div className="flex flex-wrap items-center gap-1">
                      <Button variant="ghost" size="compact" aria-expanded={detailDir === s.dir}
                        onClick={() => setDetailDir(detailDir === s.dir ? "" : s.dir)}>
                        详情<span className="sr-only"> · {s.name}</span>
                      </Button>
                      {s.managed ? (
                        <>
                          <Button
                            variant="tertiary"
                            size="compact"
                            disabled={locked || s.conflict}
                            onClick={() => {
                              setConfirmDeleteDir("");
                              void run(s.enabled ? "skill-disable" : "skill-enable", s.dir);
                            }}
                          >
                            {s.enabled ? "停用" : "启用"}
                            <span className="sr-only"> · {s.name}</span>
                          </Button>
                          {!s.enabled && (
                            confirmDeleteDir === s.dir ? (
                              <div className="flex items-center gap-1">
                                <Button
                                  variant="destructive"
                                  size="compact"
                                    disabled={locked}
                                  onClick={() => {
                                    setConfirmDeleteDir("");
                                    void run("skill-delete", s.dir);
                                  }}
                                >
                                  确认删除
                                </Button>
                                <Button variant="ghost" size="compact" disabled={locked} onClick={() => setConfirmDeleteDir("")}>
                                  取消
                                </Button>
                              </div>
                            ) : (
                              <Button
                                variant="ghost"
                                size="compact"
                                disabled={locked}
                                onClick={() => setConfirmDeleteDir(s.dir)}
                              >
                                删除<span className="sr-only"> · {s.name}</span>
                              </Button>
                            )
                          )}
                        </>
                      ) : s.unsupported ? (
                        <span className={cn(typeClass("caption"), "text-muted-foreground")}>{s.unsupported}</span>
                      ) : (
                        <Button
                          variant="tertiary"
                          size="compact"
                          disabled={locked}
                          onClick={() => void run("skill-import", s.dir)}
                        >
                          纳入管理<span className="sr-only"> · {s.name}</span>
                        </Button>
                      )}
                    </div>
                    {detailDir === s.dir && <SkillDetails skill={s} target={target} />}
                  </li>
                ))}
              </ul>
            </Card>
          </Elevated>
        )}
      </div>
      )}

      {showStore && (
        <section aria-label="官方 Skill 广场" className="flex flex-col gap-3 pt-1">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Sparkles size={15} className="text-primary" aria-hidden="true" />
              <h2 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                官方 Skill 广场
              </h2>
              {catalog?.accountAgent && catalog.accountAgent !== agent && (
                <span className={cn(typeClass("caption"), "text-muted-foreground")}>
                  使用 {formatSupportedAgents([catalog.accountAgent])} 的账户权益
                </span>
              )}
              {catalog && (
                <Badge variant="solid" color="gray" size="compact">
                  {catalog.items.length} 个
                </Badge>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              {connected !== false && catalog && (
                  <div className="inline-flex items-center gap-0.5 rounded-lg bg-surface-2 p-0.5 ring-1 ring-border" role="group" aria-label="排序方式">
                    {(
                      [
                        { id: "recommended", label: "推荐" },
                        { id: "popular", label: "热门" },
                        { id: "latest", label: "最新" },
                      ] as const
                    ).map((opt) => (
                      <button
                        key={opt.id}
                        type="button"
                        aria-pressed={sortBy === opt.id}
                        onClick={() => setSortBy(opt.id)}
                        className={cn(
                          "rounded-md px-2 py-0.5 text-[11px] font-medium transition-colors",
                          sortBy === opt.id ? "choice-active" : "choice-idle",
                        )}
                      >
                        {opt.label}
                      </button>
                    ))}
                  </div>
              )}
              {onRefreshCatalog && connected !== false && (
                <Button
                  variant="ghost"
                  size="compact"
                  leadingIcon={RefreshCw}
                  loading={catalogLoading}
                  disabled={locked || catalogLoading}
                  onClick={onRefreshCatalog}
                >
                  刷新广场
                </Button>
              )}
            </div>
          </div>

          {connected === false ? (
            <Elevated offset={2} shadowLevel={1} className="rounded-xl">
              <Card className="flex flex-wrap items-center justify-between gap-3 rounded-xl px-4 py-4">
                <div className="min-w-0">
                  <p className={cn(typeClass("body"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                    接上助手后即可从官方广场一键安装 Skill
                  </p>
                  <p className={cn(typeClass("caption"), "mt-0.5 mb-0 text-muted-foreground")}>
                    支持自动校验压缩包并一键启用到 {target}，无需手动下载或命令行配置。
                  </p>
                </div>
                {onGoHome && (
                  <Button variant="primary" size="compact" disabled={locked} onClick={onGoHome}>
                    前往首页接上
                  </Button>
                )}
              </Card>
            </Elevated>
          ) : catalogError ? (
            <Elevated offset={2} shadowLevel={1} className="rounded-xl">
              <Card className="flex flex-wrap items-center justify-between gap-3 rounded-xl px-4 py-3.5">
                <span className={cn(typeClass("caption"), "text-muted-foreground")}>{catalogError}</span>
                {onRefreshCatalog && (
                  <Button variant="tertiary" size="compact" disabled={locked || catalogLoading} onClick={onRefreshCatalog}>
                    重试
                  </Button>
                )}
              </Card>
            </Elevated>
          ) : catalogLoading && !catalog ? (
            <Elevated offset={2} shadowLevel={1} className="rounded-xl">
              <Card className="rounded-xl px-4 py-6 text-center">
                <span className={cn(typeClass("caption"), "text-muted-foreground")}>正在同步官方 Skill 广场……</span>
              </Card>
            </Elevated>
          ) : (
            <>
              {showUnlockProgress && (
                <Elevated offset={2} shadowLevel={1} className="rounded-xl">
                  <Card className="flex flex-row flex-wrap items-center justify-between gap-3 rounded-xl px-4 py-3" aria-label="精品 Skill 解锁进度" role="region">
                    <div className="min-w-0 flex-1 space-y-1.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className={cn(typeClass("caption"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
                          累计充值满 ¥{thresholdYuan} 解锁全部精品 Skill
                        </span>
                        <span className={cn(typeClass("micro"), "tabular-nums text-muted-foreground")}>
                          已累计 ¥{paidYuan} · 还差 ¥{remainingYuan}
                        </span>
                      </div>
                      <div className="h-1.5 w-full max-w-md overflow-hidden rounded-full bg-surface-3">
                        <div className="h-full rounded-full bg-fluid-accent" style={{ width: `${unlockPct}%` }} />
                      </div>
                    </div>
                    {onRecharge && (
                      <Button variant="tertiary" size="compact" leadingIcon={Lock} disabled={locked} onClick={onRecharge}>
                        去网页充值解锁
                      </Button>
                    )}
                  </Card>
                </Elevated>
              )}

              {catalog && catalog.categories.length > 0 && (
                <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Skill 分类筛选">
                  <Button
                    variant={selectedCategory === "all" ? "primary" : "ghost"}
                    size="compact"
                    onClick={() => setSelectedCategory("all")}
                  >
                    全部
                  </Button>
                  {catalog.categories.map((cat) => (
                    <Button
                      key={cat.id}
                      variant={selectedCategory === cat.id ? "primary" : "ghost"}
                      size="compact"
                      onClick={() => setSelectedCategory(cat.id)}
                    >
                      {cat.label}
                    </Button>
                  ))}
                </div>
              )}

              {copyHint && (
                <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")} role="status">
                  {copyHint}
                </p>
              )}

              {filteredItems.length === 0 && storeEmpty && skills.length === 0 ? null : filteredItems.length === 0 ? (
                <Elevated offset={2} shadowLevel={1} className="rounded-xl">
                  <Card className="rounded-xl px-5 py-6 text-center">
                    <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>
                      {searchQuery.trim()
                        ? "没有匹配的官方 Skill，试试换个关键词。"
                        : "官方广场暂时还没有 Skill，过段时间点「刷新广场」再看看。"}
                    </p>
                  </Card>
                </Elevated>
              ) : (
                <Elevated offset={2} shadowLevel={1} className="rounded-xl">
                  <Card className="rounded-xl px-4 py-1">
                    <ul className="m-0 flex flex-col divide-y divide-border/70 p-0 list-none">
                      {filteredItems.map((item, idx) => {
                        const supported = supportsAgent(item,agent);
                        const installed = installedDirs.has(item.slug);
                        const isInstalling = installingSlug === item.slug;
                        const isCopied = copiedSlug === item.slug;
                        const count = item.install_count ?? 0;
                        const showRank = sortBy === "popular" && idx < 3 && count > 0;
                        return (
                          <li key={item.slug} className="flex flex-wrap items-center justify-between gap-3 py-2.5">
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-1.5">
                                {showRank && (
                                  <Badge variant="solid" color={idx === 0 ? "amber" : "gray"} size="compact">
                                    #{idx + 1}
                                  </Badge>
                                )}
                                <span
                                  className={cn(typeClass("body"), "text-foreground")}
                                  style={{ fontVariationSettings: fontWeights.semibold }}
                                >
                                  {item.title}
                                </span>
                                {item.tier === "premium" ? (
                                  <Badge variant="solid" color={item.unlocked ? "green" : "amber"} size="compact">
                                    {item.unlocked ? "精品 · 已解锁" : "精品"}
                                  </Badge>
                                ) : (
                                  <Badge variant="solid" color="gray" size="compact">
                                    免费
                                  </Badge>
                                )}
                                {installed && (
                                  <Badge variant="dot" color="green" size="compact">
                                    已安装
                                  </Badge>
                                )}
                                <span className={cn(typeClass("micro"), "text-muted-foreground")}>
                                  {formatSupportedAgents(item.supported_agents)}
                                </span>
                                {count > 0 && (
                                  <span className={cn(typeClass("micro"), "inline-flex items-center gap-0.5 text-muted-foreground")}>
                                    <Flame size={11} className="text-amber-500" aria-hidden="true" />
                                    {formatUsageCount(count)} 次
                                  </span>
                                )}
                              </div>
                              {item.summary && detailSlug !== item.slug && (
                                <p className={cn(typeClass("caption"), "mt-0.5 mb-0 line-clamp-2 text-muted-foreground")}>
                                  {item.summary}
                                </p>
                              )}
                              {supported && item.unlocked && item.install_command && (
                                <div className="mt-1 inline-flex max-w-full items-center gap-1 rounded bg-surface-2 px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
                                  <Terminal size={11} className="shrink-0" aria-hidden="true" />
                                  <span className="truncate">{item.install_command}</span>
                                </div>
                              )}
                            </div>

                            <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                              <Button variant="ghost" size="compact" aria-expanded={detailSlug === item.slug}
                                onClick={() => setDetailSlug(detailSlug === item.slug ? "" : item.slug)}>
                                详情<span className="sr-only"> · {item.title}</span>
                              </Button>
                              {!supported ? (
                                <span className={cn(typeClass("caption"), "text-muted-foreground")}>
                                  不支持 {agent === "codex" ? "Codex" : "Claude Code"}
                                </span>
                              ) : !item.unlocked ? (
                                <Button
                                  variant="tertiary"
                                  size="compact"
                                  leadingIcon={Lock}
                                  disabled={locked || !onRecharge}
                                  onClick={() => onRecharge?.()}
                                >
                                  去充值解锁
                                  <span className="sr-only"> · {item.title}</span>
                                </Button>
                              ) : (
                                <>
                                  {item.has_zip && !installed && (
                                    <Button
                                      variant="primary"
                                      size="compact"
                                      leadingIcon={Download}
                                      loading={isInstalling}
                                      disabled={locked || isInstalling}
                                      onClick={() => void handleRemoteInstall(item)}
                                    >
                                      一键安装
                                      <span className="sr-only"> · {item.title}</span>
                                    </Button>
                                  )}
                                  {item.install_command && (
                                    <Button
                                      variant="tertiary"
                                      size="compact"
                                      leadingIcon={isCopied ? Check : Copy}
                                      disabled={locked}
                                      onClick={() => void handleCopyCommand(item)}
                                    >
                                      {isCopied ? "已复制" : "复制命令"}
                                      <span className="sr-only"> · {item.title}</span>
                                    </Button>
                                  )}
                                </>
                              )}
                            </div>
                            {detailSlug === item.slug && (
                              <div role="region" aria-label={`${item.title} 详情`} className="basis-full rounded-lg border border-border bg-surface-2 p-3 text-sm">
                                <dl className="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
                                  <dt className="text-muted-foreground">来源</dt>
                                  <dd className="m-0">官方广场</dd>
                                  <dt className="text-muted-foreground">目录</dt>
                                  <dd className="m-0 break-all"><code>{item.has_zip ? `${target}/${item.slug}` : item.slug}</code></dd>
                                  <dt className="text-muted-foreground">分类</dt>
                                  <dd className="m-0">{catalog?.categories.find(({ id }) => id === item.category)?.label ?? item.category}</dd>
                                  <dt className="text-muted-foreground">描述</dt>
                                  <dd className="m-0 whitespace-pre-wrap break-words">{item.summary || "暂无描述"}</dd>
                                </dl>
                              </div>
                            )}
                          </li>
                        );
                      })}
                    </ul>
                  </Card>
                </Elevated>
              )}
            </>
          )}
        </section>
      )}
    </section>
  );
}
