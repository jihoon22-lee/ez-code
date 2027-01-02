import { forwardRef, type MouseEvent, type ReactNode } from "react";
import { Check, ClipboardCopy, FileDown, ListChecks, Type } from "lucide-react";
import { cn } from "../lib/utils";
import { LINK } from "../ui/link";
import { Button } from "../ui/primitives";

/**
 * A transcript row. It is always rendered so entering or leaving selection
 * mode keeps the turn mounted (open tool cards, highlighted code and focus
 * survive). While selecting, a checkbox sits in the gutter and a click
 * anywhere on the turn that is not a control or a text selection toggles it.
 */
export function SelectableTurn({
  turnKey,
  selecting,
  selected,
  selectable,
  label,
  onToggle,
  children,
}: {
  turnKey: string;
  selecting: boolean;
  selected: boolean;
  selectable: boolean;
  /** Distinct accessible name of the checkbox ("내 메시지 선택: …"). */
  label: string;
  onToggle: (key: string, range: boolean) => void;
  children: ReactNode;
}) {
  function onClick(e: MouseEvent<HTMLDivElement>) {
    if (!selecting || !selectable || e.defaultPrevented) return;
    const target = e.target as HTMLElement;
    if (target.closest("button, a, input, textarea, select, [role='menuitem'], [data-selection-checkbox]")) return;
    if (!window.getSelection()?.isCollapsed) return;
    onToggle(turnKey, e.shiftKey);
  }
  return (
    <div
      data-selectable-turn={selecting ? turnKey : undefined}
      data-selected={(selecting && selected) || undefined}
      onClick={selecting ? onClick : undefined}
      className={cn(
        "flex items-start rounded-lg",
        selecting && "gap-2.5 -mx-2 px-2 my-px transition-colors",
        selecting && selectable && "cursor-pointer",
        selecting && (selected ? "bg-accent/8" : selectable && "hover:bg-panel2/40"),
      )}
    >
      {selecting && (
        // Keyboard activation (Space, Enter, with Shift for a range) arrives
        // as a click that carries shiftKey, so no key handler is needed.
        <button
          type="button"
          role="checkbox"
          data-selection-checkbox
          aria-checked={selected}
          aria-label={selectable ? label : "보내지 않은 메시지는 선택할 수 없습니다"}
          disabled={!selectable}
          onClick={(e) => onToggle(turnKey, e.shiftKey)}
          className={cn(
            "group/check mt-[28px] shrink-0 inline-flex items-center justify-center rounded-md select-none",
            "touch:mt-0 touch:-mx-[14px] touch:p-[14px]",
            "focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-accent",
            selectable ? "cursor-pointer" : "opacity-35 cursor-not-allowed",
          )}
        >
          <span
            className={cn(
              "h-4.5 w-4.5 inline-flex items-center justify-center rounded-[5px] border transition-colors",
              selected ? "bg-accent border-accent text-accent-fg" : "bg-bg border-border2 group-hover/check:border-accent",
            )}
          >
            {selected && <Check size={12} strokeWidth={3} />}
          </span>
        </button>
      )}
      <div className="flex-1 min-w-0">{children}</div>
    </div>
  );
}

/**
 * Bar of selection mode ("메시지 선택"): the count, what to do with the
 * selected messages, and a visible way out. Two rows on narrow panes.
 */
export const SelectionBar = forwardRef<HTMLDivElement, {
  count: number;
  total: number;
  /** Older history pages exist that are not loaded, so "all" means loaded only. */
  partial: boolean;
  /** Copies the whole conversation instead (absent when the Daemon cannot). */
  onCopyWhole?: () => void;
  onCopy: () => void;
  onCopyText: () => void;
  onExport: () => void;
  onSelectAll: () => void;
  onDone: () => void;
}>(function SelectionBar({ count, total, partial, onCopyWhole, onCopy, onCopyText, onExport, onSelectAll, onDone }, ref) {
  const none = count === 0;
  const all = count > 0 && count === total;
  return (
    <div className="max-w-3xl w-full mx-auto px-3 pt-1.5">
      <div
        ref={ref}
        role="group"
        aria-label="메시지 선택"
        data-selection-bar
        tabIndex={-1}
        className="flex flex-col gap-1 touch:gap-[12px] px-1.5 py-1 touch:pt-1.5 touch:pb-[8px] rounded-xl bg-panel border border-border2 shadow-lg select-none outline-none"
      >
        <div className="flex flex-wrap items-center gap-1 touch:gap-y-[12px]">
          <div className="flex items-center gap-1 min-w-0 mr-auto">
            <span className="pl-1.5 text-12 text-text tabular-nums whitespace-nowrap min-w-[6.5em]" data-selection-count>
              {none ? "메시지를 선택하세요" : <><span className="font-semibold">{count}</span>개 선택</>}
            </span>
            <Button size="24" variant="ghost" onClick={onSelectAll} disabled={all || total === 0} aria-label="불러온 메시지 모두 선택">
              <ListChecks size={14} />
              <span className="@md/pane:hidden">모두 선택</span>
              <span className="hidden @md/pane:inline">불러온 메시지 모두 선택</span>
            </Button>
          </div>
          <div className="flex items-center gap-1 w-full @lg/pane:w-auto">
            <Button size="24" variant="primary" onClick={onCopy} disabled={none} title="Markdown으로 복사" className="flex-1 @lg/pane:flex-none">
              <ClipboardCopy size={13} />
              복사
            </Button>
            <Button size="24" variant="ghost" onClick={onCopyText} disabled={none} title="서식 없이 텍스트로 복사" className="flex-1 @lg/pane:flex-none">
              <Type size={13} />
              텍스트로 복사
            </Button>
            <Button size="24" variant="ghost" onClick={onExport} disabled={none} title="Markdown 파일로 저장" className="flex-1 @lg/pane:flex-none">
              <FileDown size={13} />
              파일로 저장
            </Button>
            <span className="w-px h-4 bg-border mx-0.5" aria-hidden />
            <Button size="24" variant="ghost" onClick={onDone} title="메시지 선택 끝내기 (Esc)" data-selection-done>
              완료
            </Button>
          </div>
        </div>
        {partial && (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 px-1.5 pb-0.5 text-12 text-dim" data-selection-partial>
            <span>이전 메시지는 불러온 만큼만 포함됩니다.</span>
            {onCopyWhole && (
              <button type="button" onClick={onCopyWhole} className={LINK}>
                대화 전체 복사
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  );
});
