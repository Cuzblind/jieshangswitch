import type { ReactNode } from "react";
import { Loader2 } from "lucide-react";
import type { SwitchFeedback } from "@/hooks/use-assistant-switches";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";

export function SwitchLabel({ spin, children }: { spin: boolean; children: ReactNode }) {
  return (
    <span className="relative inline-grid place-items-center">
      <span className={spin ? "opacity-0" : undefined}>{children}</span>
      {spin && <Loader2 size={13} className="absolute motion-safe:animate-spin" aria-hidden="true" />}
    </span>
  );
}

export function SwitchMessage({ feedback, onRetry, fallback, disabled }: {
  feedback?: SwitchFeedback;
  onRetry?: () => void;
  fallback?: ReactNode;
  disabled?: boolean;
}) {
  const retry = feedback?.phase === "error";
  return (
    <div className={cn(typeClass("micro"), "min-h-[1lh] text-muted-foreground")}>
      <span role="status" aria-live="polite" aria-atomic="true" className={retry ? "text-foreground" : undefined}>{feedback?.message}</span>
      {!feedback?.message && fallback}
      {retry && <button type="button" disabled={disabled} onClick={onRetry} className="ml-2 font-medium text-primary underline underline-offset-2">
        {feedback.operation === "check-tier" ? "重新检查" : feedback.operation === "sync-catalog" ? "重试同步" : "重试"}
      </button>}
    </div>
  );
}
