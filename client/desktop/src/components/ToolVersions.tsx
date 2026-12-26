import { useState } from "react";
import { AlertCircle } from "lucide-react";
import { Button } from "@/components/ui/button";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import { isNewerVersion, type CatalogSnapshot, type UpdateMode } from "@/lib/desktop";
import { versionWarnings, type Tool } from "@/lib/tool-versions";

type Props = {
  tool: Tool;
  catalog?: CatalogSnapshot;
  disabled: boolean;
  onUpdate: (kind: UpdateMode) => void;
  windows: boolean;
  details?: boolean;
};

export function ToolVersions({ tool, catalog, disabled, onUpdate, windows, details }: Props) {
  const [ignored, setIgnored] = useState("");
  const warnings = versionWarnings(tool, catalog);
  const key = [warnings.gui, warnings.cli, tool.guiVersion, tool.runtimeAt].join("|");
  const warning = !!(warnings.gui || warnings.cli);
  const claude = tool.agent === "claude";
  const historical = !claude && !!warnings.gui && !!tool.runtimeAt;
  const check = claude
    ? `在 Claude 的${windows ? "「帮助」" : "「Claude」"}菜单检查更新，重新打开并新建会话。输入 /status 查看会话版本。`
    : "请在桌面应用中检查更新，重新打开并新建会话。";
  const updateControl = (kind: "gui" | "cli", compact: boolean) => {
    const gui = kind === "gui";
    const installed = gui ? tool.guiInstalled : tool.cliInstalled;
    const external = gui ? tool.guiExternal : tool.cliExternal;
    const version = gui ? tool.guiVersion : tool.cliVersion;
    const latest = gui ? tool.latestGui : tool.latestCli;
    const label = gui ? "桌面版" : "命令行";
    if (!installed || (!gui && tool.cliProbeFailed) || (gui && (tool.guiProbeFailed || tool.guiRegistrationIssue || tool.guiInstall?.failure?.code === "probe"))) return null;
    if (version && latest && isNewerVersion(latest, version)) {
      if (gui && tool.guiInstall?.failure?.code === "channel") {
        return <Button key={kind} size="compact" variant="tertiary" disabled={disabled} onClick={() => onUpdate("guide-gui")}>从原渠道更新桌面版</Button>;
      }
      if (!external) return (
        <Button key={kind} size="compact" variant="tertiary" disabled={disabled} onClick={() => onUpdate(kind)}>
          更新{label}至 {latest}
        </Button>
      );
      return compact
        ? <Button key={kind} size="compact" variant="tertiary" disabled={disabled} onClick={() => onUpdate(gui ? "guide-gui" : "guide-cli")}>前往官方更新{label}</Button>
        : <span key={kind}>{label}可升级至 {latest}，请通过原安装渠道更新。</span>;
    }
    return null;
  };
  const controls = (["gui", "cli"] as const).map(kind => (details || warnings[kind] ? updateControl(kind, !details) : null));
  if (!details) {
    const short = claude ? "Claude" : "Codex";
    if (warning) {
      if (ignored === key) return null;
      const title = historical
        ? "Codex 上次会话使用的版本偏低"
        : warnings.gui
        ? `${short} 桌面版需要更新${warnings.cli ? "，命令行也需要" : ""}`
        : `${short} 命令行需要更新`;
      const plain = historical
        ? "请先打开 Codex 新建会话。如果仍提示版本过低，再更新桌面版。" + (warnings.cli ? "使用当前模型的命令行也需要更新。" : "")
        : warnings.gui
        ? `更新后，完全退出 ${short} 再打开，新建一个对话就好。`
        : tool.guiInstalled
          ? "这个提示只针对命令行，可以先打开桌面版。"
          : "请更新命令行，或先在「模型与价格」里换个模型。";
      return (
        <div role="status" className={cn(typeClass("body"), "flex flex-col gap-1.5 rounded-lg bg-warning/8 px-3.5 py-2.5 ring-1 ring-warning/40")}>
          <span className="inline-flex items-center gap-1.5 font-semibold"><AlertCircle size={15} className="text-warning-ink" />{title}</span>
          <p className="m-0 break-words">{plain}</p>
          <div className="flex flex-wrap items-center gap-1.5">
            {controls}
            <Button variant="ghost" size="compact" onClick={() => setIgnored(key)}>暂时忽略</Button>
          </div>
          <details className={cn(typeClass("caption"), "text-muted-foreground")}>
            <summary className="cursor-pointer hover:text-foreground">查看原因</summary>
            <p className="m-0 mt-1 break-words">
              {[warnings.gui, warnings.cli].filter(Boolean).join("；")}。{warnings.gui ? check : ""}
            </p>
          </details>
        </div>
      );
    }
    // Only another model is affected: the default keeps working. A quiet
    // heads-up, because a conversation can still switch to that model.
    if (warnings.guiOther) {
      const otherKey = `other|${warnings.guiOther}|${tool.guiVersion}|${tool.runtimeAt}`;
      if (ignored === otherKey) return null;
      return (
        <div role="note" className={cn(typeClass("caption"), "flex flex-wrap items-center gap-x-2 gap-y-1 text-warning-ink")}>
          <AlertCircle size={13} className="shrink-0" aria-hidden="true" />
          <span>使用 {warnings.otherModel} 前，请先更新 {short} 桌面版</span>
          {updateControl("gui", true)}
          <Button variant="ghost" size="compact" onClick={() => setIgnored(otherKey)}>暂时忽略</Button>
        </div>
      );
    }
    return null;
  }
  return (
    <div className={cn(typeClass("caption"), "mt-1.5 flex flex-col gap-1.5 text-muted-foreground")}>
      {tool.guiInstalled && (
        <span>
          {claude ? "桌面运行版本" : "近期桌面会话版本"} · {tool.runtimeVersion || "暂未确认"}
          {tool.runtimeAt && `（${new Date(tool.runtimeAt).toLocaleString()}，仅供参考）`}
          {!tool.runtimeVersion && (claude ? "。在本地会话输入 /status 查看。" : "。请在桌面版新建本地会话后再检查。")}
        </span>
      )}
      {(tool.guiExternal || tool.cliExternal) && (
        <div className="flex flex-wrap items-center gap-1">
          <span>{[tool.guiExternal && "桌面版", tool.cliExternal && "命令行"].filter(Boolean).join("和")}由外部安装，请使用原渠道更新。</span>
          {tool.guiExternal && <Button disabled={disabled} variant="ghost" size="compact" onClick={() => onUpdate("guide-gui")}>桌面版官网</Button>}
          {tool.cliExternal && <Button disabled={disabled} variant="ghost" size="compact" onClick={() => onUpdate("guide-cli")}>命令行官方指南</Button>}
        </div>
      )}
      {controls.some(Boolean) && <div className="flex flex-wrap gap-1.5">{controls}</div>}
    </div>
  );
}
