// What a task offers where it is listed, in a row and on a card alike.
import { MoreHorizontal } from "lucide-react";
import { STATUS_LABEL, statusChoices } from "../../lib/work";
import { buildTaskMenu } from "../../lib/menus/task-menus";
import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { setTaskStatus } from "../../store/work-actions";
import { ActionMenu, type MenuNode } from "../../ui/action-menu";
import { Button } from "../../ui/primitives";
import { StatusMark } from "./parts";
import { taskActions } from "./task-actions";

export const taskName = (task: Pick<ListedTask, "number" | "title">) => `#${task.number} ${task.title}`;

export const taskMenu = (task: ListedTask): MenuNode[] => buildTaskMenu(task, taskActions(task));

export function openTask(task: ListedTask) {
  useUI.getState().showWorkItem({ kind: "task", project: task.project, id: task.id });
}

/** Whether a task is the one shown beside the lists. */
export const useIsOpen = (id: string) => useUI((s) => s.workItem?.kind === "task" && s.workItem.id === id);

/** The state of a task, which opens the choice of another. */
export function StatusButton({ task }: { task: ListedTask }) {
  return (
    <ActionMenu
      align="start"
      header="상태 바꾸기"
      items={() =>
        statusChoices(task.status).map((status) => ({
          id: `status-${status}`,
          label: STATUS_LABEL[status],
          icon: <StatusMark status={status} />,
          onSelect: () => void setTaskStatus(task, status),
        }))
      }
      trigger={
        <button
          type="button"
          aria-label={`#${task.number} 상태 바꾸기, 지금 ${STATUS_LABEL[task.status]}`}
          className="touch-hit h-7 w-7 inline-flex items-center justify-center rounded-md hover:bg-panel3 data-[state=open]:bg-panel3 cursor-pointer shrink-0"
        >
          <StatusMark status={task.status} size={15} />
        </button>
      }
    />
  );
}

/** The menu button of a task. With a mouse it shows on the row or card under the pointer (`group/task`). */
export function TaskMenuButton({ task }: { task: ListedTask }) {
  return (
    <ActionMenu
      items={() => taskMenu(task)}
      header={taskName(task)}
      trigger={
        <button
          type="button"
          aria-label={`#${task.number} 메뉴`}
          className="touch-hit h-7 w-7 inline-flex items-center justify-center rounded-md text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0 pointer-fine:opacity-0 pointer-fine:group-hover/task:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
        >
          <MoreHorizontal size={14} />
        </button>
      }
    />
  );
}

/** What the user answers to a task an agent proposes. */
export function ProposalAnswer({ task }: { task: ListedTask }) {
  return (
    <>
      <Button size="xs" className="touch-hit" aria-label={`#${task.number} 받아들이기`} onClick={() => void setTaskStatus(task, "todo")}>
        받아들이기
      </Button>
      <Button size="xs" variant="ghost" className="touch-hit" aria-label={`#${task.number} 거절`} onClick={() => useUI.getState().setWorkDialog({ kind: "remove", task })}>
        거절
      </Button>
    </>
  );
}
