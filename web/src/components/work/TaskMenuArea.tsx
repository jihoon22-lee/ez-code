import { useState, type ReactNode, type SyntheticEvent } from "react";
import { STATUS_LABEL, statusChoices } from "../../lib/work";
import { buildTaskMenu } from "../../lib/menus/task-menus";
import type { ListedTask } from "../../store/work";
import { setTaskStatus } from "../../store/work-actions";
import { ContextMenuArea, type MenuNode } from "../../ui/action-menu";
import { StatusMark } from "./parts";
import { taskActions } from "./task-actions";
import { taskName } from "./task-controls";

const TASK = "[data-task-row], [data-board-card], [data-calendar-task]";

const statusMenu = (task: ListedTask): MenuNode[] =>
  statusChoices(task.status).map((status) => ({
    id: `status-${status}`,
    label: STATUS_LABEL[status],
    icon: <StatusMark status={status} />,
    onSelect: () => void setTaskStatus(task, status),
  }));

/**
 * The menus of all tasks in a view, on right-click, a long press and their
 * buttons (openTaskMenu). It is one for the whole view and learns which task
 * it is about when it opens: with menus of their own, several hundred rows
 * would take three times as long to draw.
 */
export function TaskMenuArea({ find, className, children }: { find: (id: string) => ListedTask | undefined; className?: string; children: ReactNode }) {
  const [asked, setAsked] = useState<{ task: ListedTask; status: boolean }>();

  /** Before the menu opens, or a long press that may open it begins. */
  const aim = (e: SyntheticEvent<HTMLElement>) => {
    const target = e.target instanceof Element && e.currentTarget.contains(e.target) ? e.target : null;
    const row = target?.closest<HTMLElement>(TASK);
    const task = row && find(row.dataset.taskRow ?? row.dataset.boardCard ?? row.dataset.calendarTask ?? "");
    if (!row || !task) {
      // Beside the tasks the browser's own menu opens.
      if (e.type === "contextmenu") e.stopPropagation();
      return;
    }
    e.currentTarget.querySelector("[data-asked]")?.removeAttribute("data-asked");
    row.setAttribute("data-asked", "");
    // The state's button asks for its menu itself; a right-click on it means the task.
    setAsked({ task, status: !e.isTrusted && Boolean(target?.closest("[data-asks=status]")) });
  };

  return (
    <ContextMenuArea
      items={() => (asked ? (asked.status ? statusMenu(asked.task) : buildTaskMenu(asked.task, taskActions(asked.task))) : [])}
      header={asked && (asked.status ? "상태 바꾸기" : taskName(asked.task))}
    >
      <div className={`group/menus ${className ?? ""}`} onContextMenuCapture={aim} onPointerDownCapture={aim}>
        {children}
      </div>
    </ContextMenuArea>
  );
}
