import { useEffect, useRef, type ReactNode } from "react";
import { ChevronDown, X } from "lucide-react";
import type { Tool, ToolId } from "../lib/tools";
import { rovingKey, useScrollEdges } from "../lib/use-scroll-edges";
import { cn } from "../lib/utils";
import { useUI } from "../store/ui-store";
import { ActionMenu } from "../ui/action-menu";
import { ToolIcon } from "./ToolIcon";

// Each is as wide as what a finger needs, so that the area of one does not reach into the next.
const BUTTON =
  "touch-hit h-24px max-md:h-32px pointer-coarse:h-32px max-md:min-w-[44px] pointer-coarse:min-w-[44px] px-2 inline-flex items-center justify-center gap-1 rounded-md text-12 max-md:text-13 pointer-coarse:text-13 font-medium whitespace-nowrap cursor-pointer shrink-0 -outline-offset-2";

/** What a tool's name says besides the name: drawn after it, and told as its description. */
export interface ToolMark {
  mark: ReactNode;
  says: string;
  title?: string;
}

/**
 * The names of the tools. 더보기 holds the ones of fewer days: opened, one has
 * its name here until it is closed.
 */
export function ToolTabs({ named, more, shown, marks, onClose }: {
  named: Tool[];
  /** Those that 더보기 can open. */
  more: Tool[];
  shown: ToolId;
  marks: Partial<Record<ToolId, ToolMark>>;
  /** Closes the sheet the tools are in on a phone. */
  onClose?: () => void;
}) {
  const open = useUI((s) => s.setRightTab);
  const close = useUI((s) => s.closeTool);
  const scroller = useRef<HTMLDivElement>(null);
  const edges = useScrollEdges(scroller, named.length);

  // The name of the tool shown stays in view, with its ×, also while the panel is made narrower.
  useEffect(() => {
    const row = scroller.current;
    if (!row) return;
    const resize = new ResizeObserver(() => selectedTab(row)?.parentElement?.scrollIntoView({ block: "nearest", inline: "nearest" }));
    resize.observe(row);
    return () => resize.disconnect();
  }, [shown, named.length]);

  return (
    <div className="h-[38px] max-md:h-[44px] pointer-coarse:h-[44px] px-2 flex items-center gap-1 border-b border-border shrink-0">
      <div
        ref={scroller}
        data-fade-start={edges.start ? "true" : undefined}
        data-fade-end={edges.end ? "true" : undefined}
        className="ez-tab-scroller h-full flex-1 min-w-0 flex items-center overflow-x-auto overflow-y-hidden"
      >
        <div role="tablist" aria-label="도구" className="flex items-center gap-1 max-md:gap-0 pointer-coarse:gap-0 shrink-0">
          {named.map((tool) => {
            const selected = tool.id === shown;
            const mark = marks[tool.id];
            return (
              <span
                key={tool.id}
                role="presentation"
                className={cn("flex items-center rounded-md shrink-0 transition-colors", selected ? "bg-panel2 text-text" : "text-dim hover:text-text hover:bg-panel2")}
              >
                <button
                  type="button"
                  role="tab"
                  aria-label={tool.label}
                  aria-describedby={mark ? `tool-mark-${tool.id}` : undefined}
                  aria-selected={selected}
                  tabIndex={selected ? 0 : -1}
                  title={mark?.title ?? mark?.says}
                  onClick={() => open(tool.id)}
                  onKeyDown={(e) => {
                    if (rovingKey(e, false) || !tool.more || (e.key !== "Delete" && e.key !== "Backspace")) return;
                    e.preventDefault();
                    close(tool.id);
                    // The name took the focus with it: the tool shown now has it.
                    requestAnimationFrame(() => selectedTab(scroller.current)?.focus());
                  }}
                  className={cn(BUTTON, tool.more && "pr-1")}
                >
                  {tool.label}
                  {mark && (
                    <>
                      <span aria-hidden className="inline-flex items-center tabular-nums">{mark.mark}</span>
                      <span id={`tool-mark-${tool.id}`} className="sr-only">{mark.says}</span>
                    </>
                  )}
                </button>
                {/* For a pointer. The menu and the Delete key close it too. */}
                {tool.more && (
                  <button
                    type="button"
                    tabIndex={-1}
                    aria-hidden
                    title={`${tool.label} 닫기`}
                    // The focus stays where it is, rather than go with the name.
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => close(tool.id)}
                    className="h-24px w-20px max-md:h-36px max-md:w-32px pointer-coarse:h-36px pointer-coarse:w-32px inline-flex items-center justify-center rounded-md text-faint hover:text-text cursor-pointer shrink-0"
                  >
                    <X size={12} />
                  </button>
                )}
              </span>
            );
          })}
        </div>
      </div>
      <ActionMenu
        items={() => [
          ...more.map((tool) => ({
            label: tool.label,
            detail: tool.about,
            icon: <ToolIcon tool={tool.id} size={13} />,
            onSelect: () => open(tool.id),
          })),
          "separator",
          ...named.filter((tool) => tool.more).map((tool) => ({
            label: `${tool.label} 닫기`,
            icon: <X size={13} />,
            onSelect: () => close(tool.id),
          })),
        ]}
        trigger={
          <button type="button" aria-label="도구 더보기" className={cn(BUTTON, "text-dim hover:text-text hover:bg-panel2 data-[state=open]:text-text data-[state=open]:bg-panel2")}>
            더보기
            <ChevronDown size={12} />
          </button>
        }
      />
      {onClose && (
        <button
          type="button"
          aria-label="우측 도구 닫기"
          onClick={onClose}
          className="touch-hit h-32px w-32px ml-2 inline-flex items-center justify-center rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer shrink-0"
        >
          <X size={16} />
        </button>
      )}
    </div>
  );
}

function selectedTab(row: HTMLElement | null) {
  return row?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]');
}
