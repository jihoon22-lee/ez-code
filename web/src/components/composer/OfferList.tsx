import { useLayoutEffect, useRef, type FocusEvent, type Ref } from "react";
import { cn } from "../../lib/utils";

export type Offer = { value: string; label: string; desc: string } & (
  | { kind: "snippet"; body: string }
  | { kind: "command" }
  | { kind: "skill" }
  | { kind: "context" }
  | { kind: "agent" }
  | { kind: "file" }
);

/** The name of a row, by which the text field says which one is chosen. */
export const offerRow = (list: string, index: number) => `${list}-${index}`;

/**
 * What a "/" or an "@" in the message offers, above the text field. The field
 * keeps the focus and the keys: a row is no stop of its own.
 */
export function OfferList({ id, ref, label, items, chosen, onPick, onManage, onBlur, onEscape }: {
  id: string;
  ref: Ref<HTMLDivElement>;
  label: string;
  items: Offer[];
  chosen: number;
  onPick: (item: Offer) => void;
  /** Opens the user's snippets, which a "/" offers too. */
  onManage?: () => void;
  onBlur: (e: FocusEvent) => void;
  onEscape: () => void;
}) {
  const list = useRef<HTMLDivElement>(null);
  // The arrow keys also choose rows that are out of sight. Only the list may
  // move: scrollIntoView() would push the whole page in a low window.
  useLayoutEffect(() => {
    const box = list.current;
    const row = box?.children[chosen] as HTMLElement | undefined;
    if (!box || !row) return;
    const below = row.offsetTop + row.offsetHeight - box.clientHeight;
    if (row.offsetTop < box.scrollTop) box.scrollTop = row.offsetTop;
    else if (below > box.scrollTop) box.scrollTop = below;
  }, [chosen, items]);
  return (
    <div
      ref={ref}
      onBlur={onBlur}
      onKeyDown={(e) => {
        if (e.key !== "Escape") return;
        e.preventDefault();
        onEscape();
      }}
      className="absolute left-2 right-2 bottom-full mb-1.5 z-30 flex max-h-56 flex-col rounded-lg bg-panel border border-border2 shadow-2xl"
    >
      {items.length > 0 && (
        <div ref={list} id={id} role="listbox" aria-label={label} className="relative min-h-0 flex-1 overflow-y-auto p-1">
          {items.map((item, i) => (
            <div
              key={`${item.kind}:${item.value}`}
              id={offerRow(id, i)}
              role="option"
              aria-selected={i === chosen}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => onPick(item)}
              className={cn(
                "flex items-center justify-between gap-2 px-2.5 py-1.5 touch:min-h-[44px] rounded-md text-13 cursor-pointer",
                i === chosen ? "bg-accent/18 text-text" : "text-dim hover:bg-panel2",
              )}
            >
              <span className="font-mono text-text truncate">
                {item.kind === "command" || item.kind === "snippet" ? `/${item.value}` : `@${item.value}`}
              </span>
              {/* Where not all of it fits, what will be written is what the user looks for. */}
              <span className={cn("min-w-[2em] shrink-9 truncate text-12", i === chosen ? "text-dim" : "text-faint")}>{item.desc}</span>
            </div>
          ))}
        </div>
      )}
      {onManage && (
        <button
          type="button"
          onClick={onManage}
          className={cn(
            "flex shrink-0 items-center justify-between gap-2 px-3.5 py-1.5 touch:min-h-[44px] text-13 text-text hover:bg-panel2 text-left cursor-pointer",
            items.length > 0 ? "rounded-b-lg border-t border-border/70" : "rounded-lg",
          )}
        >
          <span>프롬프트 스니펫 관리…</span>
          <span className="text-12 text-faint">추가·편집</span>
        </button>
      )}
    </div>
  );
}
