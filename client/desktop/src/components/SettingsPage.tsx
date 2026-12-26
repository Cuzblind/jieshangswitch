import { useRef, useState } from "react";
import { Check, ChevronsUpDown, Copy, Download, FolderOpen, LifeBuoy, LogOut, Monitor, Moon, RotateCcw, Sun } from "lucide-react";
import { DropdownContent, DropdownLabel, DropdownMenu, DropdownSeparator, DropdownTrigger } from "@/components/ui/dropdown";
import { MenuItem } from "@/components/ui/menu-item";
import { Switch } from "@/components/ui/switch";
import type { TrayPrefs } from "@/lib/tray";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { FluidHoverHighlight } from "@/components/fluid-hover-highlight";
import { useFluidHover } from "@/hooks/use-fluid-hover";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import { useShape } from "@/lib/shape-context";
import { typeClass } from "@/lib/size-context";
import { buildDiagnosticJsonBundle, gatewayFailureRows, workDirKind } from "@/lib/diagnostics";
import type { Agent, DesktopState } from "@/lib/desktop";
import type { ThemeMode } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { useTranslation } from "react-i18next";

const modes: { mode: ThemeMode; icon: typeof Sun; key: string }[] = [
  { mode: "system", icon: Monitor, key: "theme.system" },
  { mode: "light", icon: Sun, key: "theme.light" },
  { mode: "dark", icon: Moon, key: "theme.dark" },
];

const engineLabels = { ready: "已连接", starting: "正在启动", unavailable: "不可用", unknown: "等待读取" };
const toolLabels = { installed: "已安装", missing: "未安装", checking: "检测中", unsupported: "此平台不可用", unknown: "待检测" };
const connectionLabels = {
  ok: "可用", none: "未接入", nocli: "未安装命令行", broken: "需要修复",
  checking: "正在检查", withdrawn: "需要核对权限", offline: "连接待确认", expired: "连接已过期", conflict: "配置冲突", disabled: "账户停用", stopped: "已停用", unknown: "待检测",
};
const workspaceLabels = {
  ready: "基础组件已就绪", restart: "等待系统重启", disabled: "虚拟机平台未启用", policy: "受系统策略限制",
  services: "系统服务缺失", "system-repair": "需要修复系统组件", virtualization: "虚拟化未就绪", unknown: "待检测",
};
const directoryLabels = { default: "使用默认目录", custom: "使用自定义目录", unknown: "等待读取" };
const updateLabels = { checking: "检查中", failed: "检查失败", checked: "已检查", unknown: "尚无记录" };
const shortcuts = [
  { keys: "⌘K / Ctrl+K", label: "打开或关闭命令面板" },
  { keys: "↑ / ↓", label: "选择命令" },
  { keys: "Enter", label: "执行命令" },
  { keys: "Esc", label: "关闭弹窗" },
];

function recentLabel(dir: string, all: string[]) {
  const base = (path: string) => path.split(/[\\/]/).filter(Boolean).pop() || path;
  const parts = dir.split(/[\\/]/).filter(Boolean);
  const name = base(dir);
  return all.filter(d => d && base(d) === name).length > 1 && parts.length >= 2 ? `${parts[parts.length - 2]}/${name}` : name;
}

function SettingRow({
  title,
  note,
  children,
}: {
  title: string;
  note?: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-4 border-b border-border/70 py-3.5 last:border-b-0">
      <div className="min-w-0 flex-1">
        <p className={cn(typeClass("body"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
          {title}
        </p>
        {note && <p className={cn(typeClass("caption"), "mt-0.5 mb-0 text-muted-foreground")}>{note}</p>}
      </div>
      <div className="shrink-0">{children}</div>
    </div>
  );
}

function HealthTile({ title, rows }: { title: string; rows: [string, string][] }) {
  return (
    <div className="min-w-0 rounded-lg bg-surface-2 px-3 py-2.5 ring-1 ring-border/70">
      <h4 className={cn(typeClass("caption"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>{title}</h4>
      <dl className={cn(typeClass("micro"), "mb-0 mt-2 grid grid-cols-[auto_1fr] items-baseline gap-x-3 gap-y-1.5")}>
        {rows.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="m-0 break-words text-foreground">{value}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

function DiagnosticsInspector({
  state, initialOpen = false,
}: {
  state?: DesktopState;
  initialOpen?: boolean;
}) {
  const [exportMessage, setExportMessage] = useState("");
  const [open, setOpen] = useState(initialOpen);
  const diagnostic = buildDiagnosticJsonBundle(state);
  const previousFailures = gatewayFailureRows(diagnostic.gatewayChecks);
  const json = JSON.stringify(diagnostic, null, 2);
  const workspace = diagnostic.workspace === "team" ? "团队工作区" : diagnostic.workspace === "personal" ? "个人工作区" : "等待读取";
  const toolVersion = ({ state, version }: (typeof diagnostic.assistants)[number]["cli"]) =>
    version ? `${toolLabels[state]} · ${version}` : toolLabels[state];

  async function exportJson() {
    try {
      await navigator.clipboard.writeText(json);
      setExportMessage("已复制 JSON 诊断包");
      return;
    } catch {
      // Clipboard access may be restricted inside the desktop webview.
    }
    try {
      const urlApi = URL;
      const url = urlApi.createObjectURL(new Blob([json], { type: "application/json" }));
      const link = document.createElement("a");
      link.href = url;
      link.download = "jieshangai-diagnostics.json";
      document.body.append(link);
      try {
        link.click();
      } finally {
        link.remove();
        window.setTimeout(() => urlApi.revokeObjectURL(url), 1000);
      }
      setExportMessage("已开始下载 JSON 诊断包");
    } catch {
      setExportMessage("导出失败，可从诊断数据预览手动复制。");
    }
  }

  // A one-line verdict first; the tiles are for support conversations.
  const issues = diagnostic.advice.length;
  const pending = diagnostic.engine !== "ready" || diagnostic.toolUpdates.status === "checking" ||
    diagnostic.assistants.some(a => a.installing || a.connection === "checking" || a.connection === "unknown" ||
      a.cli.state === "checking" || a.gui.state === "checking");
  return (
    <div id="diagnostics" role="region" aria-label="诊断与排障" className="flex flex-col gap-2 border-t border-border/70 py-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <p className={cn(typeClass("body"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>详细诊断</p>
          <p className={cn(typeClass("caption"), "m-0 mt-0.5", issues ? "text-warning-ink" : "text-muted-foreground")}>
            {!state ? "等待读取" : issues ? `有 ${issues} 项需要处理` : pending ? "部分状态待确认" :
              previousFailures.length ? "有未成功的请求记录" : "本机检查未发现异常"}
          </p>
        </div>
        <Button variant="ghost" size="compact" aria-expanded={open} onClick={() => setOpen(v => !v)}>
          {open ? "收起详细诊断" : "查看详细诊断"}
        </Button>
      </div>
      {open && (<>
        {issues > 0 && (
          <ul aria-label="建议操作" className={cn(typeClass("caption"), "m-0 space-y-1 rounded-lg bg-surface-2 py-2 pl-6 pr-3 text-foreground")}>
            {diagnostic.advice.map(item => <li key={item}>{item}</li>)}
          </ul>
        )}
        {previousFailures.length > 0 && (
          <div className="mt-1">
            <h4 className={cn(typeClass("caption"), "m-0 text-foreground")}>上次请求未成功的项目</h4>
            <p className={cn(typeClass("caption"), "my-1 text-muted-foreground")}>只记录接上AI发出的请求。当前连接可能已经恢复，无需因此重装助手。</p>
            <ul aria-label="上次请求未成功的项目" className={cn(typeClass("caption"), "m-0 list-none space-y-1 p-0")}>
              {previousFailures.map(({ endpoint, at, text }) => (
                <li key={endpoint} className="break-words">
                  {text} · <time dateTime={at} className="text-muted-foreground">{new Date(at).toLocaleString()}</time>
                </li>
              ))}
            </ul>
          </div>
        )}
        <section aria-labelledby="system-health-heading" className="mt-1">
          <h3 id="system-health-heading" className={cn(typeClass("caption"), "mb-2 mt-0 text-muted-foreground")}>系统健康</h3>
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <HealthTile title="客户端" rows={[
              ["版本", diagnostic.client.version ?? "—"],
              ["操作系统", diagnostic.client.os ?? "—"],
              ["客户端引擎", engineLabels[diagnostic.engine]],
            ]} />
            <HealthTile title="工作环境" rows={[
              ["工作区", workspace],
              ["命令行工作目录", directoryLabels[diagnostic.workDir]],
              ["助手更新", updateLabels[diagnostic.toolUpdates.status]],
            ]} />
            {diagnostic.assistants.map((assistant) => {
              const rows: [string, string][] = [
                ["CLI", toolVersion(assistant.cli)],
                ["桌面版", toolVersion(assistant.gui) + (assistant.guiRegistrationIssue ? " · 注册异常" : "")],
                ["配置", assistant.configured === undefined ? "待检测" : assistant.configured ? "已配置" : "未配置"],
                ["连接", connectionLabels[assistant.connection]],
              ];
              if (assistant.runtimeVersion) rows.push([assistant.runtimeAt ? "近期桌面会话" : "桌面运行版本", assistant.runtimeVersion]);
              if (assistant.workspace) rows.push(["桌面工作区", workspaceLabels[assistant.workspace]]);
              return <HealthTile key={assistant.agent} title={assistant.agent === "claude" ? "Claude" : "Codex"} rows={rows} />;
            })}
          </div>
        </section>
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <Button variant="tertiary" size="compact" leadingIcon={Download} disabled={!state} onClick={() => void exportJson()}>
            导出 JSON 诊断包
          </Button>
          {exportMessage && <span role="status" className={cn(typeClass("caption"), "text-muted-foreground")}>{exportMessage}</span>}
        </div>
        <details className="mt-3 rounded-lg bg-surface-2 px-3 py-2 ring-1 ring-border/70">
          <summary className={cn(typeClass("caption"), "cursor-pointer text-muted-foreground hover:text-foreground")}>
            预览脱敏诊断数据
          </summary>
          <pre className={cn(typeClass("micro"), "mb-0 mt-2 max-h-48 overflow-auto whitespace-pre-wrap break-all font-mono text-muted-foreground")}>{json}</pre>
        </details>
      </>)}
    </div>
  );
}

export function SettingsPage({
  mode,
  setMode,
  state,
  availableVersion,
  clientChecking,
  clientUpdating,
  installing,
  disabled,
  reportCopied = false,
  onClientUpdate,
  onToolUpdates,
  onCopyReport,
  onRestore,
  onSignOut,
  availableNotes,
  onUpdateAll,
  updateAllLabel = "全部更新",
  onSupport,
  workDir,
  recentDirs = [],
  onPickWorkDir,
  onSelectWorkDir,
  trayPrefs,
  trayAvailable = false,
  onTrayPrefs,
  onCopyFirstPrompt,
  firstPromptCopied = false,
  diagnosticsOpen = false,
}: {
  onCopyFirstPrompt?: () => void;
  firstPromptCopied?: boolean;
  /** Arriving from 「查看详细诊断」 opens the diagnostics right away. */
  diagnosticsOpen?: boolean;
  availableNotes?: string;
  onUpdateAll?: () => void;
  updateAllLabel?: string;
  onSupport?: () => void;
  workDir?: string;
  recentDirs?: string[];
  onPickWorkDir?: () => void;
  onSelectWorkDir?: (dir: string) => void;
  trayPrefs?: TrayPrefs;
  trayAvailable?: boolean;
  onTrayPrefs?: (prefs: TrayPrefs) => void;
  mode: ThemeMode;
  setMode: (mode: ThemeMode) => void;
  state?: DesktopState;
  availableVersion: string;
  clientChecking: boolean;
  clientUpdating: boolean;
  installing: boolean;
  disabled: boolean;
  reportCopied?: boolean;
  onClientUpdate: () => void;
  onToolUpdates: () => void;
  onCopyReport?: () => void;
  onRestore: (agent?: Agent) => void;
  onSignOut: () => void;
}) {
  const { t } = useTranslation();
  const shape = useShape();
  const themeGroupRef = useRef<HTMLDivElement>(null);
  const themeHover = useFluidHover(themeGroupRef, { axis: "x" });
  const toolUpdates = state?.toolUpdates;
  const toolChecking = !!toolUpdates?.checking;
  const checked = toolUpdates?.checkedAt ? new Date(toolUpdates.checkedAt) : undefined;
  const toolUpdateNote = toolUpdates?.error
    ? "助手更新检查未完成，已保留上次结果。"
    : checked && !Number.isNaN(checked.getTime())
      ? `上次检查 ${checked.toLocaleString()}`
      : "每 6 小时自动检查一次";

  const card = (label: string, title: string, children: React.ReactNode, danger = false) => (
    <Elevated offset={2} shadowLevel={2} className="rounded-xl">
      <Card className="rounded-xl px-5 py-4" role="region" aria-label={label}>
        <h2 className={cn(typeClass("subtitle"), "mb-1 mt-0", danger ? "text-destructive" : "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
          {title}
        </h2>
        {children}
      </Card>
    </Elevated>
  );

  return (
    <section aria-label="设置" className="flex flex-col gap-5">
      {card("常用设置", "常用", <>
        <SettingRow title="主题" note="跟随系统，或固定用浅色、深色">
          <div
            ref={themeGroupRef}
            role="group"
            aria-label="主题"
            className="relative inline-flex items-center gap-0.5 rounded-lg bg-surface-2 p-0.5 ring-1 ring-border"
            {...themeHover.handlers}
          >
            <FluidHoverHighlight hover={themeHover} className={cn(shape.bg, "z-0")} />
            {modes.map(({ mode: value, icon: Icon, key }, index) => {
              const active = mode === value;
              return (
                <button
                  key={value}
                  ref={(el) => themeHover.registerItem(index, el)}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setMode(value)}
                  className={cn(
                    "relative z-10 inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 whitespace-nowrap transition-colors duration-80",
                    typeClass("caption"),
                    active ? "choice-active" : "choice-idle",
                  )}
                  style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}
                >
                  <Icon size={13} strokeWidth={1.75} aria-hidden="true" />
                  {t(key)}
                </button>
              );
            })}
          </div>
        </SettingRow>
        {trayAvailable && trayPrefs && onTrayPrefs && (
          <>
            <SettingRow
              title="关闭窗口后留在后台"
              note="关掉窗口时接上AI 留在菜单栏（Windows 在右下角托盘），可以从那里直接打开 Claude 或 Codex。完全退出后不再提醒。"
            >
              <Switch hideLabel label="关闭窗口后留在后台" checked={trayPrefs.closeToTray} onToggle={() => onTrayPrefs({ ...trayPrefs, closeToTray: !trayPrefs.closeToTray })} />
            </SettingRow>
            <SettingRow title="系统通知" note="余额偏低、助手需要更新或连接需要处理时，发一条系统通知，并写明下一步怎么做。">
              <Switch hideLabel label="系统通知" checked={trayPrefs.notify} onToggle={() => onTrayPrefs({ ...trayPrefs, notify: !trayPrefs.notify })} />
            </SettingRow>
          </>
        )}
      </>)}

      {card("更新", "更新", <>
        <SettingRow
          title="接上AI"
          note={`当前版本 ${state?.version ?? "—"}${availableVersion ? `，可更新到 ${availableVersion}。${availableNotes || "更新后会自动保留当前的连接配置。"}` : ""}`}
        >
          <Button
            variant="tertiary"
            size="compact"
            loading={clientChecking}
            disabled={clientChecking || clientUpdating || installing}
            onClick={onClientUpdate}
          >
            {clientChecking ? "正在检查…" : availableVersion ? `接上AI有更新 ${availableVersion}` : "检查客户端更新"}
          </Button>
        </SettingRow>
        <SettingRow title="Claude 和 Codex" note={toolUpdateNote}>
          <Button variant="tertiary" size="compact" loading={toolChecking} disabled={disabled || toolChecking} onClick={onToolUpdates}>
            {toolChecking ? "正在检查更新…" : "检查助手更新"}
          </Button>
          {onUpdateAll && (
            <Button className="ml-1.5" variant="secondary" size="compact" disabled={disabled || installing} onClick={onUpdateAll}>
              {updateAllLabel}
            </Button>
          )}
        </SettingRow>
      </>)}

      {card("帮助与诊断", "帮助与诊断", <>
        {onSupport && (
          <SettingRow title="联系客服" note="客服 QQ 和邮箱，点一下就能复制。">
            <Button variant="tertiary" size="compact" leadingIcon={LifeBuoy} disabled={disabled} onClick={onSupport}>联系客服</Button>
          </SettingRow>
        )}
        {onCopyReport && (
          <SettingRow title="复制问题报告" note="遇到问题时复制下来发给客服，已去掉账号和密钥等隐私信息。">
            <Button variant="tertiary" size="compact" leadingIcon={reportCopied ? Check : Copy} disabled={disabled} onClick={onCopyReport}>
              {reportCopied ? "已复制问题报告" : "复制问题报告"}
            </Button>
          </SettingRow>
        )}
        {onCopyFirstPrompt && (
          <SettingRow title="不知道怎么开始？" note="复制一句示例，打开 Claude 或 Codex 粘贴发送试试。发送后按用量计费。">
            <Button variant="tertiary" size="compact" leadingIcon={firstPromptCopied ? Check : Copy} onClick={onCopyFirstPrompt}>
              {firstPromptCopied ? "已复制" : "复制一个例子"}
            </Button>
          </SettingRow>
        )}
        <DiagnosticsInspector state={state} initialOpen={diagnosticsOpen} />
      </>)}

      {card("高级设置", "高级", <>
        {workDir !== undefined && (
          <SettingRow
            title="命令行默认文件夹"
            note={`${workDir || "默认文件夹"} · 只影响「在命令行中打开」，桌面版不受影响`}
          >
            <div className="flex flex-wrap items-center gap-1.5">
              {recentDirs.length > 0 && (
                <DropdownMenu size="compact" disabled={disabled}>
                  <DropdownTrigger
                    render={
                      <Button variant="ghost" size="compact" trailingIcon={ChevronsUpDown}>
                        最近目录
                      </Button>
                    }
                  />
                  <DropdownContent align="end" sideOffset={6} className="w-64">
                    <DropdownLabel>最近使用过的工作文件夹</DropdownLabel>
                    <DropdownSeparator />
                    {recentDirs.map((dir, index) => (
                      <MenuItem key={dir} index={index} icon={FolderOpen} label={recentLabel(dir, [workDir ?? "", ...recentDirs])} onSelect={() => onSelectWorkDir?.(dir)} />
                    ))}
                    <DropdownSeparator />
                    <MenuItem index={recentDirs.length} icon={RotateCcw} label="恢复默认工作区" onSelect={() => onSelectWorkDir?.("")} />
                  </DropdownContent>
                </DropdownMenu>
              )}
              {workDirKind(workDir) !== "default" && (
                <Button variant="ghost" size="compact" leadingIcon={RotateCcw} disabled={disabled} onClick={() => onSelectWorkDir?.("")}>
                  恢复默认
                </Button>
              )}
              <Button variant="tertiary" size="compact" leadingIcon={FolderOpen} disabled={disabled} onClick={onPickWorkDir}>
                选择文件夹
              </Button>
            </div>
          </SettingRow>
        )}
        <SettingRow title="快捷键" note="按 ⌘K / Ctrl+K 打开命令面板，可以搜索所有操作。">
          <details className={cn(typeClass("caption"), "text-muted-foreground")}>
            <summary className="cursor-pointer hover:text-foreground">快捷键一览</summary>
            <dl className="m-0 mt-2 grid gap-y-1.5">
              {shortcuts.map(({ keys, label }) => (
                <div key={keys} className="flex items-center justify-between gap-4">
                  <dt>{label}</dt>
                  <dd className="m-0">
                    <kbd className="whitespace-nowrap rounded border border-border bg-surface-2 px-1.5 py-0.5 font-sans text-foreground">{keys}</kbd>
                  </dd>
                </div>
              ))}
            </dl>
          </details>
        </SettingRow>
      </>)}

      {card("还原原设置", "还原原设置", <>
        {state?.statuses.filter(s => s.configured).map(s => {
          const short = s.agent === "claude" ? "Claude" : "Codex";
          return (
            <SettingRow key={s.agent} title={`仅还原 ${short}`} note="只解除这个助手的接入，保留另一个助手和本机登录。">
              <Button variant="tertiary" size="compact" disabled={disabled || installing} onClick={() => onRestore(s.agent)}>
                仅还原 {short}
              </Button>
            </SettingRow>
          );
        })}
        <SettingRow
          title="还原两个助手"
          note="把两个助手恢复到接上之前的设置，停用这里加的 MCP 服务和 Skills，并移除命令行路径。保留本机登录。"
        >
          <Button variant="destructive" size="compact" leadingIcon={RotateCcw} disabled={disabled || installing} onClick={() => onRestore()}>
            还原两个助手
          </Button>
        </SettingRow>
        <SettingRow title="退出登录并还原" note="还原两个助手，并清除本机登录和余额缓存。其他设备不受影响。">
          <Button variant="destructive" size="compact" leadingIcon={LogOut} disabled={disabled || installing} onClick={onSignOut}>
            退出登录并还原
          </Button>
        </SettingRow>
      </>, true)}
    </section>
  );
}
