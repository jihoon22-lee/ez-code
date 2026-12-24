// What a task offers where it is listed, in a row and on a card alike.
import { MoreHorizontal } from "lucide-react";
import type { MouseEvent } from "react";
import { STATUS_LABEL } from "../../lib/work";
import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { setTaskStatus } from "../../store/work-actions";
import { Button } from "../../ui/primitives";
import { StatusMark } from "./parts";

export const taskName = (task: Pick<ListedTask, "number" | "title">) => `#${task.number} ${task.title}`;

/** Shows a task beside the lists; from elsewhere it opens them. */
export function openTask(task: ListedTask) {
  const { mainView, showWorkItem, openWork } = useUI.getState();
  const item = { kind: "task", project: task.project, id: task.id } as const;
  if (mainView === "work") showWorkItem(item);
  else openWork(undefined, item);
}

/** Whether a task is the one shown beside the lists. */
export const useIsOpen = (id: string) => useUI((s) => s.mainView === "work" && s.workItem?.kind === "task" && s.workItem.id === id);

/** Opens the menu of the TaskMenuArea around it, below the button. */
function openTaskMenu(e: MouseEvent<HTMLElement>) {
  // Over selected text the browser's own menu would be kept.
  window.getSelection()?.removeAllRanges();
  const { left, bottom } = e.currentTarget.getBoundingClientRect();
  e.currentTarget.dispatchEvent(new window.MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: left, clientY: bottom + 2 }));
}

/** The state of a task, which opens the choice of another. */
export function StatusButton({ task }: { task: ListedTask }) {
  return (
    <button
      type="button"
      data-asks="status"
      aria-haspopup="menu"
      aria-label={`#${task.number} 상태 바꾸기, 지금 ${STATUS_LABEL[task.status]}`}
      onClick={openTaskMenu}
      className="touch-hit h-7 w-7 inline-flex items-center justify-center rounded-md hover:bg-panel3 cursor-pointer shrink-0"
    >
      <StatusMark status={task.status} size={15} />
    </button>
  );
}

/** The menu button of a task. With a mouse it shows on the row or card under the pointer (`group/task`). */
export function TaskMenuButton({ task }: { task: ListedTask }) {
  return (
    <button
      type="button"
      aria-haspopup="menu"
      aria-label={`#${task.number} 메뉴`}
      onClick={openTaskMenu}
      className="touch-hit h-7 w-7 inline-flex items-center justify-center rounded-md text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0 pointer-fine:opacity-0 pointer-fine:group-hover/task:opacity-100 focus-visible:opacity-100"
    >
      <MoreHorizontal size={14} />
    </button>
  );
}

/** What the user answers to a task an agent proposes. */
export function ProposalAnswer({ task }: { task: ListedTask }) {
  return (
    <>
      <Button size="xs" className="touch-hit h-7" aria-label={`#${task.number} 받아들이기`} onClick={() => void setTaskStatus(task, "todo")}>
        받아들이기
      </Button>
      <Button size="xs" variant="ghost" className="touch-hit h-7" aria-label={`#${task.number} 거절`} onClick={() => useUI.getState().setWorkDialog({ kind: "remove", task })}>
        거절
      </Button>
    </>
  );
}
