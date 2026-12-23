import { memo } from "react";
import { assignedSession, isOpen } from "../../lib/work";
import { cn } from "../../lib/utils";
import type { ListedTask } from "../../store/work";
import { ContextMenuArea } from "../../ui/action-menu";
import { CriteriaCount, DueLabel, PriorityMark, SessionLine } from "./parts";
import { openTask, ProposalAnswer, taskMenu, TaskMenuButton, taskName, useIsOpen } from "./task-controls";
import { sameTask } from "./task-order";

const FRAME = "group/task relative rounded-lg border";

/** What a card says. */
function Face({ task, place }: { task: ListedTask; place: string }) {
  const session = isOpen(task) ? assignedSession(task)?.target : undefined;
  return (
    <>
      <span className="flex items-center gap-2 pr-6 h-5 text-[12px]">
        <span className="text-faint tabular-nums">#{task.number}</span>
        <PriorityMark priority={task.priority} />
        <DueLabel task={task} className="ml-auto" />
      </span>
      <span title={task.title} className={cn("text-[13px] leading-[1.45] line-clamp-3 break-words", isOpen(task) ? "text-text font-medium" : "text-dim")}>
        {task.title}
      </span>
      <span className="flex items-center gap-2.5 min-w-0 text-[12px] text-dim empty:hidden">
        <CriteriaCount task={task} />
        {place && <span className="truncate">{place}</span>}
      </span>
      {session && <SessionLine sessionKey={session} className="text-[12px]" />}
    </>
  );
}

/** A task on the board. `carried` while it is being moved: it stays where it stands until it is let go. */
export const BoardCard = memo(
  function BoardCard({ task, place, carried }: { task: ListedTask; place: string; carried: boolean }) {
    const shown = useIsOpen(task.id);
    return (
      <ContextMenuArea items={() => taskMenu(task)} header={taskName(task)}>
        <div
          data-board-card={task.id}
          className={cn(
            FRAME,
            "select-none transition-colors",
            shown ? "border-accent/60 bg-accent/10" : "border-border bg-panel hover:border-border2 data-[state=open]:border-border2 has-[[data-state=open]]:border-border2",
            carried && "opacity-45",
          )}
        >
          <button
            type="button"
            data-board-open
            aria-current={shown || undefined}
            aria-describedby="board-help"
            onClick={() => openTask(task)}
            className="w-full px-2.5 py-2 flex flex-col gap-1 text-left rounded-lg cursor-pointer -outline-offset-2"
          >
            <Face task={task} place={place} />
          </button>
          <span className="absolute top-1 right-1">
            <TaskMenuButton task={task} />
          </span>
          {task.status === "proposed" && (
            <div className="flex gap-1 px-2 pb-2">
              <ProposalAnswer task={task} />
            </div>
          )}
        </div>
      </ContextMenuArea>
    );
  },
  (a, b) => a.place === b.place && a.carried === b.carried && sameTask(a.task, b.task),
);

/** The card under the pointer. */
export function CarriedCard({ task, place }: { task: ListedTask; place: string }) {
  return (
    <div className={cn(FRAME, "border-accent bg-panel px-2.5 py-2 flex flex-col gap-1 shadow-lg")}>
      <Face task={task} place={place} />
    </div>
  );
}
