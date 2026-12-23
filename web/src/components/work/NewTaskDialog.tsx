import type { TaskDraft } from "../../lib/work";

/** Adds a task, filled with what is known. */
export function NewTaskDialog(_: { project?: string; draft?: Partial<TaskDraft>; onClose: () => void }) {
  return null;
}
