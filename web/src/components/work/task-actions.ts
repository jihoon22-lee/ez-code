// What the menu of a task does (lib/menus/task-menus.tsx). It is the same
// wherever the task is shown; what has a dialog opens it.
import type { TaskMenuActions } from "../../lib/menus/task-menus";
import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { setTaskPriority, setTaskStatus } from "../../store/work-actions";

/** Without `open` in a view that shows the task already. */
export function taskActions(task: ListedTask, { open = true }: { open?: boolean } = {}): TaskMenuActions {
  const ui = useUI.getState();
  return {
    open: open ? () => ui.openWork(undefined, { kind: "task", project: task.project, id: task.id }) : undefined,
    assign: () => ui.setWorkDialog({ kind: "assign", task }),
    schedule: () => ui.setWorkDialog({ kind: "schedule", task }),
    openSession: (key) => ui.openSession(key),
    setStatus: (status) => void setTaskStatus(task, status),
    setPriority: (priority) => void setTaskPriority(task, priority),
    remove: () => ui.setWorkDialog({ kind: "remove", task }),
  };
}
