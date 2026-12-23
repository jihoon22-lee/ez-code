import { memo } from "react";
import { assignedSession, isOpen } from "../../lib/work";
import { cn } from "../../lib/utils";
import type { ListedTask } from "../../store/work";
import { ContextMenuArea } from "../../ui/action-menu";
import { CriteriaCount, DueLabel, PriorityMark, SessionLine } from "./parts";
import { openTask, ProposalAnswer, StatusButton, taskMenu, TaskMenuButton, taskName, useIsOpen } from "./task-controls";
import { sameTask } from "./task-order";

/** A task in the list. `place` is the name of its Project where several are shown. */
export const TaskListRow = memo(
  function TaskListRow({ task, place }: { task: ListedTask; place: string }) {
    const shown = useIsOpen(task.id);
    const session = isOpen(task) ? assignedSession(task)?.target : undefined;
    return (
      <ContextMenuArea items={() => taskMenu(task)} header={taskName(task)}>
        <li
          data-task-row={task.id}
          className={cn(
            // The input above stays in view and must not cover a row the keyboard goes to.
            "group/task relative flex flex-wrap items-start pl-1.5 pr-1 scroll-mt-20 transition-colors",
            shown ? "bg-accent/10" : "hover:bg-panel2/60 data-[state=open]:bg-panel2 has-[[data-state=open]]:bg-panel2",
          )}
        >
          <span className="pt-[5px]">
            <StatusButton task={task} />
          </span>
          <button
            type="button"
            data-list-stop
            aria-current={shown || undefined}
            onClick={() => openTask(task)}
            className="flex-1 min-w-0 px-1.5 py-2 flex flex-col gap-1 text-left text-[12.5px] leading-5 cursor-pointer -outline-offset-2"
          >
            <span className="flex flex-col gap-1 @3xl/list:flex-row @3xl/list:gap-3">
              <span className="flex-1 min-w-0 line-clamp-2 break-words" title={task.title}>
                <span className="mr-1.5 text-faint tabular-nums">#{task.number}</span>
                <span className={cn("text-[13.5px]", isOpen(task) ? "text-text font-medium" : "text-dim")}>{task.title}</span>
              </span>
              {/* In a row they stand below those of the other tasks; under the title only what there is takes room. */}
              <span className="flex flex-wrap items-center gap-x-3 empty:hidden @3xl/list:h-5 @3xl/list:flex-nowrap [&>*:empty]:hidden @3xl/list:[&>*:empty]:block">
                <span className="@3xl/list:w-11">
                  <PriorityMark priority={task.priority} />
                </span>
                <span className="@3xl/list:w-10">
                  <CriteriaCount task={task} />
                </span>
                <span className="@3xl/list:w-[122px] @3xl/list:text-right">
                  <DueLabel task={task} />
                </span>
                {place && (
                  <span className="truncate text-dim @3xl/list:w-24" title={place}>
                    {place}
                  </span>
                )}
              </span>
            </span>
            {session && <SessionLine sessionKey={session} />}
          </button>
          {task.status === "proposed" && (
            <span className="order-last basis-full flex items-center gap-1 pl-[34px] pb-2 @3xl/list:order-none @3xl/list:basis-auto @3xl/list:pl-1 @3xl/list:pt-[7px] @3xl/list:pb-0">
              <ProposalAnswer task={task} />
            </span>
          )}
          <span className="pt-[5px]">
            <TaskMenuButton task={task} />
          </span>
        </li>
      </ContextMenuArea>
    );
  },
  (a, b) => a.place === b.place && sameTask(a.task, b.task),
);
