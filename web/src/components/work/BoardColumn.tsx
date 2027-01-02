import { useEffect, useRef, type ReactNode } from "react";
import { ChevronsLeft, ChevronsRight } from "lucide-react";
import { STATUS_LABEL, type TaskStatus } from "../../lib/work";
import { cn } from "../../lib/utils";
import type { ListedTask } from "../../store/work";
import { IconButton } from "../../ui/primitives";
import { BoardCard } from "./BoardCard";
import { StatusMark } from "./parts";
import { useGrowing } from "./use-growing";

/**
 * One state on the board. `line` is the card in front of which the carried one
 * will stand; with `follow` it is kept in view (a pointer scrolls by itself).
 */
export function BoardColumn({
  status,
  tasks,
  count,
  places,
  carried,
  line,
  follow = false,
  onFold,
  children,
}: {
  status: TaskStatus;
  tasks: readonly ListedTask[];
  /** How many there are in all. */
  count: number;
  places: ReadonlyMap<string, string>;
  carried?: string;
  line?: number;
  follow?: boolean;
  onFold?: () => void;
  /** Below the cards. */
  children?: ReactNode;
}) {
  // A card is taller than a list row and several columns fill at once.
  const shown = useGrowing(tasks.length, 8);
  return (
    <section
      data-board-column={status}
      aria-label={`${STATUS_LABEL[status]} ${count}`}
      className={cn(
        "flex flex-col min-h-0 w-[84%] @md/board:w-[272px] shrink-0 snap-start rounded-lg @3xl/board:w-auto @3xl/board:flex-1 @3xl/board:min-w-[200px]",
        line === undefined ? "bg-panel2/50" : "bg-panel2",
      )}
    >
      <header className="flex items-center gap-1.5 h-32px pl-3 pr-1 shrink-0 text-13 font-semibold text-text">
        <StatusMark status={status} label />
        <span className="font-normal text-dim tabular-nums">{count}</span>
        {onFold && (
          <IconButton aria-label={`${STATUS_LABEL[status]} 접기`} size="24" className="ml-auto" onClick={onFold}>
            <ChevronsRight size={14} />
          </IconButton>
        )}
      </header>
      <ul data-board-list className="relative flex-1 min-h-0 overflow-y-auto overscroll-y-contain px-2 pt-1 pb-3 space-y-2">
        {tasks.slice(0, shown).map((task, i) => (
          <li key={task.id} className="relative">
            {line === i && <LandingLine follow={follow} className="-top-[5px]" />}
            <BoardCard task={task} place={places.get(task.project) ?? ""} carried={carried === task.id} />
            {line === i + 1 && i === tasks.length - 1 && <LandingLine follow={follow} className="-bottom-[5px]" />}
          </li>
        ))}
        {tasks.length === 0 && (
          <li className="relative py-3 text-center text-12 text-faint">
            {line !== undefined && <LandingLine follow={follow} className="top-0" />}
            작업 없음
          </li>
        )}
        {children && <li>{children}</li>}
      </ul>
    </section>
  );
}

/** Where the carried card will stand. It takes no room, so nothing moves under the pointer. */
function LandingLine({ follow, className }: { follow: boolean; className: string }) {
  const ref = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    if (follow) ref.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [follow]);
  return <span ref={ref} data-board-line aria-hidden className={cn("absolute inset-x-0 h-0.5 rounded-full bg-accent pointer-events-none", className)} />;
}

/** A column that is put aside: its name and count, and still a place to drop on. */
export function FoldedColumn({ status, count, over, onOpen }: { status: TaskStatus; count: number; over: boolean; onOpen: () => void }) {
  return (
    <section data-board-column={status} className="shrink-0 snap-start">
      <button
        type="button"
        aria-expanded={false}
        aria-label={`${STATUS_LABEL[status]} ${count}, 펼치기`}
        onClick={onOpen}
        className={cn(
          "h-full w-10 touch:w-[44px] pt-2.5 flex flex-col items-center gap-2 rounded-lg text-13 font-semibold text-text cursor-pointer hover:bg-panel2 -outline-offset-2",
          over ? "bg-panel2 ring-2 ring-inset ring-accent" : "bg-panel2/50",
        )}
      >
        <ChevronsLeft size={14} className="text-faint" aria-hidden />
        <StatusMark status={status} />
        <span className="[writing-mode:vertical-rl] tracking-wide">{STATUS_LABEL[status]}</span>
        <span className="font-normal text-dim tabular-nums">{count}</span>
      </button>
    </section>
  );
}
