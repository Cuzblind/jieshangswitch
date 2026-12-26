import { useState } from "react";
import { ArrowUpRight, Check, Download, Loader2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { BrandIcon } from "@/components/BrandIcon";
import { agentsInfo } from "@/lib/agents";
import { fontWeights } from "@/lib/font-weight";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";
import type { Agent, DesktopState } from "@/lib/desktop";
import { needsSetupRecheck } from "@/lib/install-feedback";

const steps = ["选择助手", "登录并确认付费账户", "完成接入"];

function Steps({ current }: { current: number }) {
  return (
    <ol aria-label="接入步骤" className="m-0 flex list-none flex-wrap items-center justify-center gap-2 p-0">
      {steps.map((label, index) => {
        const done = index < current;
        const active = index === current;
        return (
          <li key={label} aria-current={active ? "step" : undefined} className="flex items-center gap-2">
            {index > 0 && <span className="h-px w-8 bg-border" aria-hidden="true" />}
            <span
              className={cn(
                "flex size-5 items-center justify-center rounded-full text-[11px] ring-1",
                done ? "bg-success/12 text-success-ink ring-success/30" : active ? "bg-[var(--cta)] text-[var(--cta-foreground)] ring-[var(--cta)]" : "text-muted-foreground ring-border",
              )}
              aria-hidden="true"
            >
              {done ? <Check size={12} /> : index + 1}
            </span>
            <span className={cn(typeClass("caption"), active ? "text-foreground" : "text-muted-foreground")} style={{ fontVariationSettings: active ? fontWeights.semibold : fontWeights.normal }}>
              {label}
            </span>
          </li>
        );
      })}
    </ol>
  );
}

/**
 * First run: pick assistants, sign in once in the browser, then the engine
 * installs what is missing. Progress and failures continue on the home rows.
 */
export function SetupWizard({
  state,
  busy,
  awaitingLogin,
  onStart,
  onInstallOnly,
  onRecheck,
  onBack,
  onReopenLogin,
  payer,
  onSwitchPayer,
}: {
  /** The account that will pay, when already signed in. */
  payer?: string;
  onSwitchPayer?: (picked: Agent[]) => void;
  state?: DesktopState;
  busy: boolean;
  awaitingLogin: boolean;
  onStart: (picked: Agent[]) => void;
  onInstallOnly: (picked: Agent[]) => void;
  onRecheck: () => void;
  onBack: () => void;
  onReopenLogin: () => void;
}) {
  const [picked, setPicked] = useState<Agent[]>(["claude"]);
  const toggle = (agent: Agent) =>
    setPicked(prev => (prev.includes(agent) ? prev.filter(a => a !== agent) : [...prev, agent].sort((a, b) => (a === "claude" ? -1 : b === "claude" ? 1 : 0))));

  if (awaitingLogin) {
    return (
      <section aria-label="首次使用" className="flex flex-col items-center gap-5 py-6 text-center">
        <Steps current={1} />
        <Loader2 size={32} className="animate-spin text-[var(--cta)]" aria-hidden="true" />
        <div>
          <h1 className={cn(typeClass("title"), "m-0 text-[21px] leading-[30px]")} style={{ fontVariationSettings: fontWeights.semibold }}>
            请在浏览器里完成登录
          </h1>
          <p className={cn(typeClass("body"), "mt-1 mb-0 text-muted-foreground")}>
            登录后在网页上选择由谁付费（个人或团队），确认后会自动回到这里。
          </p>
        </div>
        <div className="flex flex-wrap justify-center gap-2">
          <Button variant="secondary" leadingIcon={ArrowUpRight} disabled={busy} onClick={onReopenLogin}>重新打开浏览器</Button>
          <Button variant="ghost" onClick={onBack}>返回上一步</Button>
        </div>
        <p className={cn(typeClass("caption"), "m-0 max-w-md text-muted-foreground")}>
          两个助手只需登录一次。如果想让它们由不同账户付费，接好后可以在账户菜单里单独切换。
        </p>
      </section>
    );
  }

  const authorized = !!state?.authorized;
  const toolFor = (agent: Agent) => state?.tools?.find(t => t.agent === agent);
  const waiting = picked.filter(agent => needsSetupRecheck(toolFor(agent)));
  const ready = picked.filter(agent => !waiting.includes(agent));
  const order = [...ready, ...waiting];
  const checkFirst = waiting.length > 0 && !ready.length;
  const installed = ready.length > 0 && ready.every(agent => {
    const tool = toolFor(agent);
    return tool?.guiInstalled || tool?.cliInstalled;
  });
  const missing = ready.filter(agent => {
    const tool = toolFor(agent);
    return tool && ((!tool.cliInstalled && !tool.cliProbeFailed && tool.inspected !== false) ||
      (tool.guiAvailable && !tool.guiInstalled && !tool.guiProbeFailed && tool.guiInspected !== false));
  });
  return (
    <section aria-label="首次使用" className="flex flex-col gap-5 py-2">
      <Steps current={0} />
      <div className="text-center">
        <h1 className={cn(typeClass("title"), "m-0 text-[21px] leading-[30px]")} style={{ fontVariationSettings: fontWeights.semibold }}>
          你想用哪个 AI 助手？
        </h1>
        <p className={cn(typeClass("body"), "mt-1 mb-0 text-muted-foreground")}>可以都选，以后也能再加。</p>
      </div>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2" role="group" aria-label="选择助手">
        {agentsInfo.map(item => {
          const on = picked.includes(item.agent);
          const tool = toolFor(item.agent);
          const have = tool?.guiInstalled && tool.cliInstalled ? "本机已有桌面版和命令行，不会重装"
            : tool?.guiInstalled ? "本机已有桌面版，不会重装" : tool?.cliInstalled ? "本机已有命令行，不会重装" : "";
          return (
            <button
              key={item.agent}
              type="button"
              role="checkbox"
              aria-checked={on}
              onClick={() => toggle(item.agent)}
              className={cn(
                "relative flex flex-col items-start gap-1.5 rounded-xl border bg-surface-2 p-4 text-left transition-shadow",
                on ? "border-[var(--cta)] ring-3 ring-[color-mix(in_oklab,var(--cta)_18%,transparent)]" : "border-border hover:border-foreground/30",
              )}
            >
              <span className="flex w-full items-center gap-2.5">
                <span className={cn("flex size-[18px] items-center justify-center rounded-[5px] border", on ? "border-[var(--cta)] bg-[var(--cta)] text-[var(--cta-foreground)]" : "border-border")} aria-hidden="true">
                  {on && <Check size={12} />}
                </span>
                <BrandIcon agent={item.agent} size={18} />
                <span className={cn(typeClass("title"), "text-foreground")} style={{ fontVariationSettings: fontWeights.semibold }}>{item.short}</span>
                {item.agent === "claude" && <Badge variant="solid" color="accent" size="compact" className="ml-auto">推荐</Badge>}
              </span>
              <span className={cn(typeClass("body"), "text-muted-foreground")}>{item.description}</span>
              {have && <span className={cn(typeClass("caption"), "text-success-ink")}>✓ {have}</span>}
              {needsSetupRecheck(tool) && <span className={cn(typeClass("caption"), "text-muted-foreground")}>安装状态待确认，请重新检查</span>}
            </button>
          );
        })}
      </div>
      {authorized && payer && (
        <p className={cn(typeClass("body"), "m-0 flex flex-wrap items-center justify-center gap-2 text-muted-foreground")}>
          将由 <strong className="text-foreground">{payer}</strong> 付费
          {onSwitchPayer && (
            <Button variant="ghost" size="compact" disabled={busy || !picked.length} onClick={() => onSwitchPayer(order)}>换一个账户</Button>
          )}
        </p>
      )}
      <div className="flex flex-col items-center gap-2">
        {waiting.length > 0 && ready.length > 0 && (
          <p className={cn(typeClass("caption"), "m-0 text-muted-foreground")}>先接上已确认的助手，另一项稍后再检查。</p>
        )}
        {checkFirst ? (
          <Button className="primary min-w-56" variant="primary" disabled={busy || state?.toolUpdates?.checking} onClick={onRecheck}>
            {state?.toolUpdates?.checking ? "正在检查…" : "重新检查"}
          </Button>
        ) : (
          <Button className="primary min-w-56" variant="primary" leadingIcon={authorized && !installed ? Download : ArrowUpRight} disabled={busy || !picked.length} onClick={() => onStart(order)}>
            {authorized ? installed ? "直接接上" : "安装并接上" : "下一步：登录账号"}
          </Button>
        )}
        {!!missing.length && (
          <Button variant="ghost" leadingIcon={Download} disabled={busy} onClick={() => onInstallOnly(missing)}>
            只安装应用，稍后再接
          </Button>
        )}
      </div>
      <p className={cn(typeClass("caption"), "m-0 flex flex-wrap justify-center gap-x-4 gap-y-1 text-muted-foreground")}>
        <span>✓ 原来的设置会自动备份</span>
        <span>✓ 已装的应用不会重装</span>
        <span>✓ 按实际用量付费</span>
      </p>
    </section>
  );
}
