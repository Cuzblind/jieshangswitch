import { useEffect, useId, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { Command as CommandIcon, Search } from "lucide-react";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { searchCommands, type Command, type CommandIntent } from "@/lib/command-palette";
import { typeClass } from "@/lib/size-context";
import { cn } from "@/lib/utils";

function composing(event: KeyboardEvent) {
  // WebKit can report the final IME keystroke as keyCode 229.
  return event.isComposing || event.keyCode === 229;
}

function isEditable(target: EventTarget | null) {
  if (!(target instanceof Element)) return false;
  if (target.matches("input, textarea")) return true;
  const editor = target.closest('[contenteditable=""], [contenteditable="true" i], [contenteditable="plaintext-only" i], [contenteditable="false" i]');
  return editor !== null && editor.getAttribute("contenteditable")?.toLowerCase() !== "false";
}

export function CommandPalette({
  commands,
  blocked,
  os,
  onExecute,
  compact = false,
}: {
  commands: Command[];
  blocked: boolean;
  os?: string;
  /** A small top-bar trigger: icon and shortcut only, the name stays for screen readers. */
  compact?: boolean;
  onExecute: (intent: CommandIntent) => void;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [highlighted, setHighlighted] = useState<string>();
  const baseId = useId();
  const triggerRef = useRef<HTMLButtonElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const previousFocus = useRef<HTMLElement | null>(null);
  const composingRef = useRef(false);
  const blockedRef = useRef(blocked);
  blockedRef.current = blocked;
  const openRef = useRef(false);
  const matches = searchCommands(commands, query);
  const activeIndex = Math.max(0, matches.findIndex((command) => command.id === highlighted));
  const active = matches[activeIndex];
  const optionId = (command: Command) => `${baseId}-${command.id}`;
  const activeId = active && optionId(active);
  const groups = new Map<Command["group"], Command[]>();
  for (const command of matches) {
    const group = groups.get(command.group);
    if (group) group.push(command);
    else groups.set(command.group, [command]);
  }
  const isMac = os ? /mac/i.test(os) : /mac/i.test(navigator.platform) || /Macintosh|Mac OS X/i.test(navigator.userAgent);
  const shortcut = isMac ? "⌘K" : "Ctrl+K";

  function changeOpen(next: boolean) {
    if (next && blockedRef.current) return;
    if (next) {
      const focused = document.activeElement;
      previousFocus.current = focused instanceof HTMLElement && focused !== document.body ? focused : triggerRef.current;
      setQuery("");
      setHighlighted(undefined);
    }
    composingRef.current = false;
    openRef.current = next;
    setOpen(next);
  }

  useEffect(() => {
    function onShortcut(event: KeyboardEvent) {
      if (event.defaultPrevented || !(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey ||
          event.key.toLowerCase() !== "k" || composingRef.current || composing(event) || blockedRef.current) return;
      if (isMac && isEditable(event.composedPath()[0] ?? event.target) && !(event.metaKey && !event.ctrlKey)) return;
      event.preventDefault();
      if (!event.repeat) changeOpen(!openRef.current);
    }
    window.addEventListener("keydown", onShortcut);
    return () => window.removeEventListener("keydown", onShortcut);
  }, [isMac]);

  useEffect(() => {
    if (blocked && openRef.current) changeOpen(false);
  }, [blocked]);

  useEffect(() => {
    if (open && activeId) document.getElementById(activeId)?.scrollIntoView?.({ block: "nearest" });
  }, [open, activeId]);

  function execute(command: Command) {
    if (!openRef.current || blockedRef.current) return;
    changeOpen(false);
    onExecute(command.intent);
  }

  function onKeyDown(event: ReactKeyboardEvent<HTMLInputElement>) {
    if (composingRef.current || composing(event.nativeEvent) || !active) return;
    const { key } = event;
    if (!["ArrowDown", "ArrowUp", "Home", "End", "Enter"].includes(key)) return;
    event.preventDefault();
    if (event.repeat) return;
    if (key === "Enter") {
      execute(active);
      return;
    }
    const last = matches.length - 1;
    const index = key === "Home" ? 0 : key === "End" ? last
      : key === "ArrowDown" ? Math.min(last, activeIndex + 1) : Math.max(0, activeIndex - 1);
    setHighlighted(matches[index].id);
  }

  return (
    <Dialog open={open && !blocked} onOpenChange={changeOpen}>
      <button
        ref={triggerRef}
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open && !blocked}
        aria-keyshortcuts="Meta+K Control+K"
        disabled={blocked}
        onClick={() => changeOpen(true)}
        title={compact ? `快捷命令（${shortcut}）` : undefined}
        className={cn(typeClass("caption"), compact
          ? "flex h-8 items-center gap-1.5 rounded-lg px-2 text-muted-foreground transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
          : "flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-muted-foreground transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50")}
      >
        <CommandIcon size={14} aria-hidden="true" />
        <span className={compact ? "sr-only" : undefined}>快捷命令</span>
        <kbd aria-hidden="true" className="ml-auto rounded border border-border px-1.5 py-0.5 font-sans text-[11px] leading-none">{shortcut}</kbd>
      </button>
      {open && !blocked && (
        <DialogContent
          position="top"
          size="lg"
          showCloseButton={false}
          className="flex max-h-[76dvh] flex-col overflow-hidden p-0"
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            inputRef.current?.focus();
          }}
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            if (blockedRef.current || openRef.current) return;
            const target = previousFocus.current;
            previousFocus.current = null;
            if (target?.isConnected && !target.matches(":disabled")) target.focus();
            else triggerRef.current?.focus();
          }}
          onEscapeKeyDown={(event) => {
            if (event.repeat || composingRef.current || composing(event)) event.preventDefault();
          }}
        >
          <DialogTitle className="sr-only">命令面板</DialogTitle>
          <DialogDescription className="sr-only">搜索页面和操作，使用方向键选择并按 Enter 执行。</DialogDescription>
          <div className="flex shrink-0 items-center gap-3 border-b border-border px-4">
            <Search size={18} aria-hidden="true" className="shrink-0 text-muted-foreground" />
            <input
              ref={inputRef}
              role="combobox"
              aria-label="搜索命令"
              aria-expanded="true"
              aria-controls={baseId}
              aria-autocomplete="list"
              aria-activedescendant={activeId}
              placeholder="搜索页面或操作…"
              className={cn(typeClass("body"), "h-12 min-w-0 flex-1 bg-transparent text-foreground outline-none placeholder:text-muted-foreground")}
              value={query}
              onChange={(event) => { setQuery(event.target.value); setHighlighted(undefined); }}
              onCompositionStart={() => { composingRef.current = true; }}
              onCompositionEnd={() => { composingRef.current = false; }}
              onKeyDown={onKeyDown}
            />
            <kbd aria-hidden="true" className="rounded border border-border px-1.5 py-0.5 font-sans text-[11px] text-muted-foreground">Esc</kbd>
          </div>
          {matches.length === 0 && (
            <p role="status" className={cn(typeClass("body"), "m-0 px-4 py-8 text-center text-muted-foreground")}>没有匹配的命令</p>
          )}
          <div id={baseId} role="listbox" aria-label="命令" className="min-h-0 overflow-y-auto overscroll-contain p-2 empty:p-0">
            {[...groups].map(([group, items]) => (
              <div key={group} role="group" aria-label={group} className="pb-2 last:pb-0">
                <p aria-hidden="true" className={cn(typeClass("micro"), "m-0 px-2.5 pb-1 pt-2 text-muted-foreground")}>{group}</p>
                {items.map((command) => (
                  <div
                    key={command.id}
                    id={optionId(command)}
                    role="option"
                    aria-label={command.label}
                    aria-description={command.detail}
                    aria-selected={command === active}
                    onPointerMove={() => setHighlighted(command.id)}
                    onMouseDown={(event) => event.preventDefault()}
                    onClick={() => execute(command)}
                    className={cn(typeClass("body"), "cursor-pointer rounded-md px-2.5 py-2 text-foreground", command === active && "bg-hover")}
                  >
                    {command.label}
                    {command.detail && (
                      <span className={cn(typeClass("micro"), "block truncate text-muted-foreground")} title={command.detail}>{command.detail}</span>
                    )}
                  </div>
                ))}
              </div>
            ))}
          </div>
        </DialogContent>
      )}
    </Dialog>
  );
}
