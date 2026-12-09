import type { KeyboardEvent, MouseEvent, ReactNode } from "react";
import { Check, ClipboardCopy, FileCode2, FileDown, ListChecks, X } from "lucide-react";
import { cn } from "../lib/utils";

/**
 * A transcript row in selection mode: a checkbox in the gutter, and a click
 * anywhere on the turn that is not a control or a text selection toggles it.
 */
export function SelectableTurn({
  turnKey,
  selected,
  selectable,
  onToggle,
  children,
}: {
  turnKey: string;
  selected: boolean;
  selectable: boolean;
  onToggle: (key: string, range: boolean) => void;
  children: ReactNode;
}) {
  function onClick(e: MouseEvent<HTMLDivElement>) {
    if (!selectable || e.defaultPrevented) return;
    const target = e.target as HTMLElement;
    if (target.closest("button, a, input, textarea, select, [role='menuitem'], [data-selection-checkbox]")) return;
    if (!window.getSelection()?.isCollapsed) return;
    onToggle(turnKey, e.shiftKey);
  }
  function onKeyDown(e: KeyboardEvent<HTMLButtonElement>) {
    if (e.key === " " || e.key === "Enter") {
      e.preventDefault();
      onToggle(turnKey, e.shiftKey);
    }
  }
  return (
    <div
      data-selectable-turn={turnKey}
      data-selected={selected || undefined}
      onClick={onClick}
      className={cn(
        "flex items-start gap-2.5 rounded-lg -mx-2 px-2 transition-colors",
        selectable && "cursor-pointer",
        selected ? "bg-accent/8" : selectable && "hover:bg-panel2/40",
      )}
    >
      <button
        type="button"
        role="checkbox"
        data-selection-checkbox
        aria-checked={selected}
        aria-label={selectable ? "이 메시지 선택" : "보내지 않은 메시지는 선택할 수 없습니다"}
        disabled={!selectable}
        onClick={(e) => onToggle(turnKey, e.shiftKey)}
        onKeyDown={onKeyDown}
        className={cn(
          "mt-4 h-4.5 w-4.5 shrink-0 inline-flex items-center justify-center rounded-[5px] border select-none cursor-pointer transition-colors",
          "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
          selected ? "bg-accent border-accent text-accent-fg" : "bg-bg border-border2 hover:border-accent",
          !selectable && "opacity-35 cursor-not-allowed",
        )}
      >
        {selected && <Check size={12} strokeWidth={3} />}
      </button>
      <div className="flex-1 min-w-0">{children}</div>
    </div>
  );
}

const barButton =
  "inline-flex items-center gap-1.5 h-7 px-2.5 rounded-md text-[12px] font-medium whitespace-nowrap cursor-pointer transition-colors disabled:opacity-40 disabled:cursor-not-allowed";

/** Floating bar of selection mode: count and what to do with the selected turns. */
export function SelectionBar({
  count,
  total,
  onCopy,
  onCopyMarkdown,
  onExport,
  onSelectAll,
  onCancel,
}: {
  count: number;
  total: number;
  onCopy: () => void;
  onCopyMarkdown: () => void;
  onExport: () => void;
  onSelectAll: () => void;
  onCancel: () => void;
}) {
  const none = count === 0;
  const all = count > 0 && count === total;
  return (
    <div className="max-w-3xl w-full mx-auto px-3 pt-1.5">
      <div
        role="toolbar"
        aria-label="선택한 메시지"
        data-selection-bar
        className="flex items-center gap-1 pl-3 pr-1 py-1 rounded-xl bg-panel border border-border2 shadow-lg select-none"
      >
        <span className="text-[12px] text-text tabular-nums whitespace-nowrap mr-auto" aria-live="polite">
          {none ? "메시지를 선택하세요" : <><span className="font-semibold">{count}</span>개 선택</>}
        </span>
        <button
          type="button"
          onClick={onSelectAll}
          disabled={all || total === 0}
          title="모두 선택"
          aria-label="모두 선택"
          className={cn(barButton, "px-2 text-dim hover:text-text hover:bg-panel2")}
        >
          <ListChecks size={14} />
          <span className="hidden @lg/pane:inline">모두</span>
        </button>
        <span className="w-px h-4 bg-border mx-0.5" aria-hidden />
        <button type="button" onClick={onCopy} disabled={none} className={cn(barButton, "text-text hover:bg-panel2")}>
          <ClipboardCopy size={13} />
          복사
        </button>
        <button type="button" onClick={onCopyMarkdown} disabled={none} aria-label="Markdown으로 복사" title="Markdown으로 복사" className={cn(barButton, "text-text hover:bg-panel2")}>
          <FileCode2 size={13} />
          <span className="hidden @md/pane:inline">Markdown</span>
          <span className="@md/pane:hidden">MD</span>
        </button>
        <button type="button" onClick={onExport} disabled={none} aria-label="Markdown 파일로 내보내기" title="Markdown 파일로 내보내기" className={cn(barButton, "text-text hover:bg-panel2")}>
          <FileDown size={13} />
          <span className="hidden @md/pane:inline">내보내기</span>
        </button>
        <button
          type="button"
          onClick={onCancel}
          title="선택 끝내기 (Esc)"
          aria-label="선택 취소"
          className={cn(barButton, "px-1.5 text-dim hover:text-text hover:bg-panel2")}
        >
          <X size={15} />
        </button>
      </div>
    </div>
  );
}
