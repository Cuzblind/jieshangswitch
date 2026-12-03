import { useRef, useState } from "react";
import { Check, Search } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import type { CatalogModel, CatalogSnapshot } from "@/lib/desktop";

export function DesktopModelPicker({ catalog, tierLabel, disabled, onSelect }: {
  catalog: CatalogSnapshot;
  tierLabel?: string;
  disabled: boolean;
  onSelect: (model: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const opener = useRef<HTMLButtonElement | null>(null);
  const search = useRef<HTMLInputElement>(null);
  const models = catalog.enabled ? catalog.models.filter(m => m.desktop_id !== undefined
    ? !!m.desktop_id
    : !m.is_cn_alternative && m.id.toLowerCase().startsWith("claude-")) : [];
  const selected = models.find(m => m.id === catalog.desktop_model);
  const term = query.trim().toLowerCase();
  const matches = models.filter(m => [m.id, m.display_name, m.vendor].some(text => text?.toLowerCase().includes(term)));
  function show(button: HTMLButtonElement) {
    opener.current = button;
    setQuery("");
    setOpen(true);
  }
  function price(model: CatalogModel) {
    if (model.price_label === "免费") return "免费";
    const rates = [];
    if (model.input_cny != null) rates.push(`输入 ¥${model.input_cny}`);
    if (model.output_cny != null) rates.push(`输出 ¥${model.output_cny}`);
    return rates.length ? rates.join(" · ") + " / 百万 token" : model.price_label;
  }
  return (
    <section aria-label="桌面默认模型" className="rounded-lg border border-border bg-surface-2 px-3 py-2.5">
      <div className="flex items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="text-xs text-muted-foreground">桌面默认模型</div>
          <div className="mt-1 break-words text-sm font-semibold text-foreground">
            {selected?.display_name || selected?.id || (models.length ? "请选择默认模型" : "本档暂无兼容模型")}
          </div>
        </div>
        {(models.length > 1 || (models.length === 1 && !selected)) && (
          <Button size="compact" variant="secondary" disabled={disabled} onClick={e => show(e.currentTarget)}>
            {selected ? "更换" : "选择模型"}
          </Button>
        )}
      </div>
      {models.length > 0 ? (
        <div className="mt-2 flex items-center justify-between gap-2 border-t border-border pt-2">
          <span role="status" className="text-xs text-muted-foreground">
            {catalog.gui_model_synced && !catalog.gui_model_pending ? `已同步 ${models.length} 款模型` : `本档可用 ${models.length} 款 · 待同步`}
          </span>
          <Button size="compact" variant="secondary" disabled={disabled} onClick={e => show(e.currentTarget)}>查看清单</Button>
        </div>
      ) : <p className="mt-1 text-xs text-muted-foreground">可使用命令行，或切换线路查看。</p>}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent size="lg" className="flex max-h-[85dvh] flex-col"
          onOpenAutoFocus={e => { e.preventDefault(); search.current?.focus(); }}
          onCloseAutoFocus={e => { e.preventDefault(); opener.current?.focus(); }}>
          <DialogHeader>
            <DialogTitle>{tierLabel ? tierLabel + "线路" : "当前线路"} · 桌面模型</DialogTitle>
            <DialogDescription>本档共 {models.length} 款。默认模型用于新对话，其他模型可在 Claude 桌面版中切换。</DialogDescription>
          </DialogHeader>
          <label className="flex shrink-0 items-center gap-2 rounded-md border border-[var(--control-border)] bg-background px-3 py-2 focus-within:ring-2 focus-within:ring-ring">
            <Search size={16} aria-hidden="true" />
            <input ref={search} aria-label="搜索桌面模型" placeholder="搜索模型名称或厂商" value={query}
              onChange={e => setQuery(e.target.value)} className="min-w-0 flex-1 bg-transparent text-sm outline-none" />
          </label>
          <ul className="mt-3 min-h-0 overflow-y-auto">
            {matches.map(m => {
              const current = m.id === selected?.id;
              const rate = price(m);
              return (
                <li key={m.id} className="flex items-center justify-between gap-3 border-b border-border py-2.5 last:border-0">
                  <div className="min-w-0">
                    <div className="break-words text-sm font-medium">{m.display_name || m.id}</div>
                    {rate && <div className="mt-0.5 text-xs text-muted-foreground">{rate}</div>}
                  </div>
                  {current ? <span className="flex shrink-0 items-center gap-1 text-xs font-semibold text-foreground"><Check size={14} />当前默认</span>
                    : <Button variant="secondary" size="compact" disabled={disabled}
                        aria-label={`将 ${m.display_name || m.id} 设为默认`}
                        onClick={() => { setOpen(false); onSelect(m.id); }}>设为默认</Button>}
                </li>
              );
            })}
          </ul>
          {!matches.length && <p role="status" className="py-4 text-center text-sm text-muted-foreground">没有找到匹配的模型</p>}
        </DialogContent>
      </Dialog>
    </section>
  );
}
