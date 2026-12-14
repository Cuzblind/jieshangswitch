import { useRef, useState } from "react";
import { Check, Copy, Download, Monitor, Moon, RotateCcw, Sun } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { FluidHoverHighlight } from "@/components/fluid-hover-highlight";
import { useFluidHover } from "@/hooks/use-fluid-hover";
import { Elevated } from "@/lib/elevated";
import { fontWeights } from "@/lib/font-weight";
import { useShape } from "@/lib/shape-context";
import { typeClass } from "@/lib/size-context";
import { buildDiagnosticJsonBundle } from "@/lib/diagnostics";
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
  state, disabled, reportCopied, onCopyReport,
}: {
  state?: DesktopState;
  disabled: boolean;
  reportCopied: boolean;
  onCopyReport?: () => void;
}) {
  const [exportMessage, setExportMessage] = useState("");
  const diagnostic = buildDiagnosticJsonBundle(state);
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

  return (
    <Elevated offset={2} shadowLevel={2} className="rounded-xl">
      <Card className="rounded-xl px-5 py-4">
        <h2 className={cn(typeClass("subtitle"), "mb-1 mt-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
          诊断与排障
        </h2>
        <section aria-labelledby="system-health-heading" className="mt-3">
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
                ["桌面版", toolVersion(assistant.gui)],
                ["配置", assistant.configured === undefined ? "待检测" : assistant.configured ? "已配置" : "未配置"],
                ["连接", connectionLabels[assistant.connection]],
              ];
              if (assistant.workspace) rows.push(["桌面工作区", workspaceLabels[assistant.workspace]]);
              return <HealthTile key={assistant.agent} title={assistant.agent === "claude" ? "Claude Code" : "Codex"} rows={rows} />;
            })}
          </div>
        </section>
        <div className="mt-4 flex flex-wrap items-center gap-2">
          {onCopyReport && (
            <Button variant="tertiary" size="compact" leadingIcon={reportCopied ? Check : Copy} disabled={disabled} onClick={onCopyReport}>
              {reportCopied ? "已复制诊断信息" : "复制诊断信息"}
            </Button>
          )}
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
      </Card>
    </Elevated>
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
}: {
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
      : "每天自动检查一次";

  return (
    <section aria-label="设置" className="flex flex-col gap-5">
      <Elevated offset={2} shadowLevel={2} className="rounded-xl">
        <Card className="rounded-xl px-5 py-4">
          <h2 className={cn(typeClass("subtitle"), "mb-1 mt-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
            外观
          </h2>
          <SettingRow title="主题" note="跟随系统或手动切换浅色 / 深色界面">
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
        </Card>
      </Elevated>

      <Elevated offset={2} shadowLevel={2} className="rounded-xl">
        <Card className="rounded-xl px-5 py-4">
          <div className="mb-1 flex items-center gap-2">
            <h2 className={cn(typeClass("subtitle"), "m-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
              更新
            </h2>
            {availableVersion && (
              <Badge variant="solid" color="accent" size="compact">
                新版本 {availableVersion}
              </Badge>
            )}
          </div>
          <SettingRow
            title="接上AI"
            note={`当前版本 ${state?.version ?? "—"}${availableVersion ? `，可更新到 ${availableVersion}` : ""}`}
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
          <SettingRow
            title="Claude Code 和 Codex"
            note={toolUpdateNote}
          >
            <Button
              variant="tertiary"
              size="compact"
              loading={toolChecking}
              disabled={disabled || toolChecking}
              onClick={onToolUpdates}
            >
              {toolChecking ? "正在检查更新…" : "检查助手更新"}
            </Button>
          </SettingRow>
        </Card>
      </Elevated>

      <DiagnosticsInspector state={state} disabled={disabled} reportCopied={reportCopied} onCopyReport={onCopyReport} />

      <Elevated offset={2} shadowLevel={2} className="rounded-xl">
        <Card className="rounded-xl px-5 py-4">
          <h2 className={cn(typeClass("subtitle"), "mb-2 mt-0 text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>
            快捷键一览
          </h2>
          <dl className={cn(typeClass("caption"), "m-0 grid gap-x-6 gap-y-2 sm:grid-cols-2")}>
            {shortcuts.map(({ keys, label }) => (
              <div key={keys} className="flex items-center justify-between gap-3">
                <dt className="text-muted-foreground">{label}</dt>
                <dd className="m-0">
                  <kbd className="whitespace-nowrap rounded border border-border bg-surface-2 px-1.5 py-0.5 font-sans text-foreground">{keys}</kbd>
                </dd>
              </div>
            ))}
          </dl>
        </Card>
      </Elevated>

      <Elevated offset={2} shadowLevel={2} className="rounded-xl">
        <Card className="rounded-xl px-5 py-4">
          <h2 className={cn(typeClass("subtitle"), "mb-1 mt-0 text-destructive")} style={{ fontVariationSettings: fontWeights.semibold }}>
            恢复
          </h2>
          {state?.statuses.filter(s => s.configured).map(s => (
            <SettingRow key={s.agent} title={s.name} note="只解除这个助手的接入，保留另一个助手和本机登录。">
              <Button variant="tertiary" size="compact" disabled={disabled || installing} onClick={() => onRestore(s.agent)}>
                仅还原 {s.name}
              </Button>
            </SettingRow>
          ))}
          <SettingRow
            title="全部恢复设置"
            note="把两个助手恢复到接上之前的设置，停用这里加的 MCP 服务和 Skills，并移除命令行路径。保留本机登录。"
          >
            <Button
              variant="destructive"
              size="compact"
              leadingIcon={RotateCcw}
              disabled={disabled || installing}
              onClick={() => onRestore()}
            >
              全部恢复设置
            </Button>
          </SettingRow>
          <SettingRow title="退出本机" note="还原两个助手并清除本机登录授权和余额缓存。其他设备不受影响。">
            <Button variant="destructive" size="compact" disabled={disabled || installing} onClick={onSignOut}>
              退出本机并还原
            </Button>
          </SettingRow>
        </Card>
      </Elevated>
    </section>
  );
}
