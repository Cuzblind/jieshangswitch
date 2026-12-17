import type { ReactNode } from "react";
import { CheckCircle2, Circle, Loader2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";

const steps = [
  { phase: "prepare", label: "准备" },
  { phase: "download", label: "下载" },
  { phase: "verify", label: "校验" },
  { phase: "install", label: "安装" },
] as const;

const sources: Record<string, string> = {
  msstore: "微软商店",
  official: "官方安装包",
  offline: "离线包",
  mirror: "官方加速镜像",
  "rg-adguard": "微软官方 CDN",
  npmmirror: "国内镜像",
};

// Phase and source come from the engine's component status; this only renders them.
export function InstallSteps({
  phase,
  source,
  notice,
  line,
  action,
  busy,
}: {
  phase?: string;
  source?: string;
  notice?: string;
  line?: string;
  action?: ReactNode;
  busy: boolean;
}) {
  const normalizedPhase = phase === "permission" ? "install" : phase;
  const active = steps.findIndex((s) => s.phase === normalizedPhase);
  const current = active < 0 ? 0 : active;
  const showNotice = !!notice && (!line || !line.includes(notice));
  return (
    <div
      role="status"
      aria-live="polite"
      className="flex flex-col gap-2 rounded-lg bg-surface-2 px-3 py-2.5 ring-1 ring-border/70"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <ol aria-label="安装步骤" className="m-0 flex flex-wrap items-center gap-3 p-0 list-none">
          {steps.map((step, index) => {
            const done = !busy ? false : index < current;
            const running = busy && index === current;
            const stepLabel = step.phase === "install" && phase === "permission" ? "授权安装" : step.label;
            return (
              <li
                key={step.phase}
                className={cn(
                  "inline-flex items-center gap-1.5",
                  typeClass("caption"),
                  done ? "done text-foreground" : running ? "running text-foreground" : "text-muted-foreground",
                )}
              >
                {done ? (
                  <CheckCircle2 size={13} className="text-success-ink shrink-0" aria-hidden="true" />
                ) : running ? (
                  <Loader2 size={13} className="animate-spin text-fluid-accent shrink-0" aria-hidden="true" />
                ) : (
                  <Circle size={13} className="text-muted-foreground/60 shrink-0" aria-hidden="true" />
                )}
                <span>{stepLabel}</span>
              </li>
            );
          })}
        </ol>
        {source && sources[source] && (
          <Badge variant="solid" color="gray" size="compact">
            来源：{sources[source]}
          </Badge>
        )}
      </div>
      {showNotice && (
        <p className={cn(typeClass("caption"), "m-0 text-foreground")}>{notice}</p>
      )}
      {(line || action) && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2">
          {line && <p className={cn(typeClass("caption"), "m-0 min-w-0 flex-1 tabular-nums text-muted-foreground")}>{line}</p>}
          {action && <div className="flex shrink-0 items-center gap-1">{action}</div>}
        </div>
      )}
    </div>
  );
}
