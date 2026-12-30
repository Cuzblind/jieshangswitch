import { useCallback, useEffect, useRef, useState } from "react";
import { checkAppUpdate, type AppUpdate } from "@/lib/desktop";

const success = "jieshangai:client-update-check";
const failed = "jieshangai:client-update-failure";
const daily = 24 * 60 * 60_000;
const retry = 30 * 60_000;

function nextDelay() {
  try {
    const now = Date.now();
    const timestamp = (key: string) => {
      const last = Number(localStorage.getItem(key));
      return last > 0 && last <= now ? last : 0;
    };
    const ok = timestamp(success);
    const failure = timestamp(failed);
    if (failure && failure >= ok) return Math.max(0, failure + retry - now);
    return ok ? Math.max(0, ok + daily - now) : 0;
  } catch {
    return 0;
  }
}

// Manual and scheduled checks can overlap. Share the request, but only a
// manual check can open a dialog. A failed check is never a daily success.
export function useClientUpdateCheck() {
  const [available, setAvailable] = useState<AppUpdate>();
  const pending = useRef<Promise<AppUpdate> | undefined>(undefined);
  const schedule = useRef<((delay: number) => void) | undefined>(undefined);
  const check = useCallback(() => {
    if (!pending.current) {
      pending.current = checkAppUpdate().then(update => {
        try {
          localStorage.setItem(success, String(Date.now()));
          localStorage.removeItem(failed);
        } catch { /* The timer still works without storage. */ }
        schedule.current?.(daily);
        setAvailable(update.available ? update : undefined);
        return update;
      }, error => {
        try { localStorage.setItem(failed, String(Date.now())); } catch { /* timer only */ }
        schedule.current?.(retry);
        throw error;
      }).finally(() => { pending.current = undefined; });
    }
    return pending.current;
  }, []);

  useEffect(() => {
    let timer: number;
    const run = () => {
      const delay = nextDelay();
      if (delay) schedule.current?.(delay);
      else void check().catch(() => { /* check schedules the next attempt */ });
    };
    schedule.current = (delay) => {
      window.clearTimeout(timer);
      timer = window.setTimeout(run, delay);
    };
    schedule.current(5000);
    return () => {
      schedule.current = undefined;
      window.clearTimeout(timer);
    };
  }, [check]);
  return { check, available };
}
