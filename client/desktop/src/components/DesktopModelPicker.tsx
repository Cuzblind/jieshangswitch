import { useEffect, useMemo, useRef, useState } from "react";
import { versionGap, type Tool } from "@/lib/tool-versions";
import { AlertCircle, Check, Search } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { SwitchMessage } from "@/components/SwitchFeedback";
import type { SwitchFeedback } from "@/hooks/use-assistant-switches";
import type { CatalogSnapshot } from "@/lib/desktop";
import { fontWeights } from "@/lib/font-weight";
import {
  formatContextWindow,
  formatModelPrice,
  getDesktopCompatibleModels,
  groupModelsByVendor,
} from "@/lib/model-catalog";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";

export function DesktopModelPicker({
  catalog,
  tool,
  tierLabel,
  disabled,
  open: controlledOpen,
  onOpenChange,
  pendingSyncAction,
  feedback,
  onRetry,
  recoveryDisabled,
  onSelect,
  bare = false,
}: {
  /** Inside a titled section: no own box or label. */
  bare?: boolean;
  catalog: CatalogSnapshot;
  tool?: Tool;
  tierLabel?: string;
  disabled: boolean;
  open?: boolean;
  onOpenChange?: (next: boolean) => void;
  pendingSyncAction?: { label: string; disabled: boolean; onClick: () => void; showButton?: boolean };
  feedback?: SwitchFeedback;
  onRetry?: () => void;
  recoveryDisabled?: boolean;
  onSelect: (model: string) => void;
}) {
  const [internalOpen, setInternalOpen] = useState(false);
  const [query, setQuery] = useState("");
  const opener = useRef<HTMLButtonElement | null>(null);
  const search = useRef<HTMLInputElement>(null);

  const open = controlledOpen ?? internalOpen;
  const wasOpen = useRef(false);
  useEffect(() => {
    if (open && !wasOpen.current) {
      setQuery("");
      if (!opener.current && document.activeElement instanceof HTMLButtonElement) {
        opener.current = document.activeElement;
      }
    }
    wasOpen.current = open;
  }, [open]);

  function setOpen(next: boolean) {
    if (next) setQuery("");
    if (controlledOpen === undefined) setInternalOpen(next);
    onOpenChange?.(next);
  }

  const models = useMemo(() => getDesktopCompatibleModels(catalog), [catalog]);
  const selected = models.find((m) => m.id === catalog.desktop_model);
  // Choose only from this tier's desktop-compatible, visible models. An existing
  // choice or pending write belongs to the user, even if the catalog has changed.
  const candidates = models.filter((model) => model.visibility !== "hide" && !versionGap(tool, model, "gui"));
  const recommended = !catalog.desktop_model && !catalog.gui_model_pending && !feedback
    ? candidates.find((model) => model.id === catalog.default_model)
      ?? candidates.find((model) => model.id === catalog.claude_slots?.sonnet)
      ?? candidates.find((model) => model.is_recommended)
    : undefined;
  const term = query.trim().toLowerCase();
  const matches = useMemo(
    () =>
      models.filter((m) =>
        [m.id, m.display_name, m.vendor, m.role_label].some((text) => text?.toLowerCase().includes(term)),
      ),
    [models, term],
  );
  const groups = useMemo(() => groupModelsByVendor(matches), [matches]);
  const showVendorHeaders = groups.length > 1;

  function show(button: HTMLButtonElement) {
    opener.current = button;
    setOpen(true);
  }

  const written = !!selected && catalog.gui_model_synced && !catalog.gui_model_pending;
  const actionLabel = !selected ? "选择模型" : models.length > 1 ? "更换模型" : "查看清单";

  return (
    <section
      aria-label="桌面默认模型"
      className={bare ? "flex flex-col gap-1.5" : "flex flex-col gap-1.5 rounded-lg bg-surface-2 px-3 py-2.5 ring-1 ring-border/70"}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          {!bare && <span className={cn(typeClass("caption"), "text-muted-foreground")}>桌面默认模型</span>}
          {bare && !recommended && (
            <span className={cn(typeClass("body"), selected ? "text-foreground" : "text-muted-foreground")}
              style={{ fontVariationSettings: selected ? fontWeights.semibold : fontWeights.normal }} title={selected?.id}>
              {selected?.display_name || selected?.id || (models.length ? "尚未选择默认模型" : "本档暂无兼容模型")}
            </span>
          )}
          {models.length > 0 && (
            <span
              role="status"
              title={written ? "清单已写入本机配置。实际加载的模型请在 Claude 桌面版中查看。" : undefined}
              className={cn(
                typeClass("micro"),
                "rounded bg-background px-1.5 py-0.5 tabular-nums ring-1 ring-border/70",
                written ? "text-muted-foreground" : "text-foreground",
              )}
            >
              {written
                ? bare ? `已同步 · 本档 ${models.length} 款可选` : `已写入 ${models.length} 款`
                : pendingSyncAction
                  ? `本档可用 ${models.length} 款`
                  : `本档可用 ${models.length} 款 · 待同步`}
            </span>
          )}
        </div>
        {models.length > 0 && (
          <Button size="compact" variant="tertiary" disabled={disabled} onClick={(e) => show(e.currentTarget)}>
            {actionLabel}
          </Button>
        )}
      </div>

      {recommended ? (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0">
            <p className={cn(typeClass("body"), "m-0 break-words")}>{recommended.display_name || recommended.id}</p>
            <p className={cn(typeClass("micro"), "m-0 text-muted-foreground")}>
              {formatModelPrice(recommended) || "发送消息后按实际用量计费"}
            </p>
          </div>
          <Button
            size="compact" variant="secondary" disabled={disabled}
            aria-label={`使用推荐模型 ${recommended.display_name || recommended.id}`}
            onClick={() => onSelect(recommended.id)}
          >
            使用推荐模型
          </Button>
        </div>
      ) : bare ? null : (
        <div className="flex min-w-0 items-baseline justify-between gap-2">
          <div
            className={cn(
              typeClass("body"),
              "min-w-0 break-words",
              selected ? "text-foreground" : "text-muted-foreground",
            )}
            style={{ fontVariationSettings: selected ? fontWeights.semibold : fontWeights.normal }}
          >
            {selected?.display_name || selected?.id || (models.length ? "尚未选择默认模型" : "本档暂无兼容模型")}
          </div>
          {!bare && selected?.display_name && selected.display_name !== selected.id && (
            <span className={cn(typeClass("micro"), "shrink-0 truncate font-mono text-muted-foreground")}>
              {selected.id}
            </span>
          )}
        </div>

      )}

      {models.length === 0 && (
        <p className={cn(typeClass("micro"), "m-0 text-muted-foreground")}>
          可使用命令行，或切换其他线路查看支持的桌面模型。
        </p>
      )}

      {pendingSyncAction && (
        <div
          role="status"
          className="mt-0.5 flex flex-wrap items-center justify-between gap-2 rounded-md bg-background/80 px-2.5 py-1.5 ring-1 ring-border/70"
        >
          <span className={cn(typeClass("micro"), "inline-flex items-center gap-1.5 text-foreground")}>
            <AlertCircle size={12} className="shrink-0 text-warning-ink" aria-hidden="true" />
            命令行已更新 · 桌面版待同步
          </span>
          {pendingSyncAction.showButton !== false && (
            <Button
              type="button"
              size="compact"
              variant="tertiary"
              disabled={pendingSyncAction.disabled}
              onClick={pendingSyncAction.onClick}
            >
              {pendingSyncAction.label}
            </Button>
          )}
        </div>
      )}

      {feedback && <SwitchMessage feedback={feedback} onRetry={onRetry} disabled={recoveryDisabled} />}

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent
          size="lg"
          className="flex max-h-[85dvh] flex-col"
          onOpenAutoFocus={(e) => {
            e.preventDefault();
            search.current?.focus();
          }}
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            const target = opener.current;
            opener.current = null;
            target?.focus();
          }}
        >
          <DialogHeader>
            <DialogTitle>{tierLabel ? `${tierLabel}线路` : "当前线路"} · 桌面模型</DialogTitle>
            <DialogDescription>
              本档可写入 {models.length} 款模型。Claude 桌面版加载清单后，新对话会使用所选的默认模型。
            </DialogDescription>
          </DialogHeader>
          <label className="flex shrink-0 items-center gap-2 rounded-md border border-[var(--control-border)] bg-background px-3 py-2 focus-within:ring-2 focus-within:ring-ring">
            <Search size={15} className="shrink-0 text-muted-foreground" aria-hidden="true" />
            <input
              ref={search}
              aria-label="搜索桌面模型"
              placeholder="搜索模型名称、厂商或定位"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              className={cn(typeClass("body"), "min-w-0 flex-1 bg-transparent text-foreground placeholder:text-muted-foreground outline-none")}
            />
          </label>
          <div className="mt-3 min-h-0 flex-1 overflow-y-auto pr-1">
            {groups.map((group) => (
              <div key={group.vendor} className="mb-3 last:mb-0">
                {showVendorHeaders && (
                  <div className="mb-1 flex items-center gap-1.5">
                    <span
                      className={cn(typeClass("caption"), "text-muted-foreground")}
                      style={{ fontVariationSettings: fontWeights.semibold }}
                    >
                      {group.label}
                    </span>
                    <Badge variant="solid" color="gray" size="compact">
                      {group.models.length}
                    </Badge>
                  </div>
                )}
                <ul className="m-0 list-none divide-y divide-border/70 p-0">
                  {group.models.map((m) => {
                    const current = m.id === selected?.id;
                    const warning = versionGap(tool, m, "gui");
                    const rate = formatModelPrice(m);
                    const ctx = formatContextWindow(m.context_window);
                    return (
                      <li key={m.id} className="flex items-center justify-between gap-3 py-2.5">
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span
                              className={cn(typeClass("body"), "break-words text-foreground")}
                              style={{ fontVariationSettings: fontWeights.semibold }}
                            >
                              {m.display_name || m.id}
                            </span>
                            {warning && <span className={typeClass("caption")}>{warning}</span>}
                            {m.is_latest && (
                              <Badge variant="solid" color="accent" size="compact">
                                最新
                              </Badge>
                            )}
                            {m.role_label && (
                              <Badge variant="ghost" color="gray" size="compact">
                                {m.role_label}
                              </Badge>
                            )}
                            {m.is_cn_alternative && !m.role_label && (
                              <Badge variant="ghost" color="gray" size="compact">
                                国产省钱
                              </Badge>
                            )}
                          </div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-muted-foreground">
                            {m.display_name && m.display_name !== m.id && (
                              <code className={cn(typeClass("micro"), "font-mono text-muted-foreground")}>{m.id}</code>
                            )}
                            {rate && <span className={cn(typeClass("micro"), "tabular-nums")}>{rate}</span>}
                            {ctx && <span className={cn(typeClass("micro"), "tabular-nums")}>{ctx}</span>}
                          </div>
                        </div>
                        {current ? (
                          <Badge variant="solid" color="green" size="compact">
                            <Check size={12} className="mr-1 inline" aria-hidden="true" />
                            当前默认
                          </Badge>
                        ) : (
                          <Button
                            variant="tertiary"
                            size="compact"
                            disabled={disabled}
                            aria-label={`将 ${m.display_name || m.id} 设为默认`}
                            onClick={() => {
                              setOpen(false);
                              onSelect(m.id);
                            }}
                          >
                            设为默认
                          </Button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              </div>
            ))}
            {!matches.length && (
              <p role="status" className={cn(typeClass("body"), "py-6 text-center text-muted-foreground")}>
                没有找到匹配的模型
              </p>
            )}
          </div>
        </DialogContent>
      </Dialog>
    </section>
  );
}
