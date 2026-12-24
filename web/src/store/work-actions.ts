// What the user does to a task from a list, a board or a menu: one step, with
// the answer shown at once and a refusal told in a toast. The views that edit
// more of a task keep its draft themselves.
import { ApiError } from "../lib/api";
import type { Session } from "../lib/types";
import { deleteNote, deleteTask, fetchTask, linkTask, STATUS_LABEL, TASK_CHANGED, updateTask, type Task, type TaskChange, type TaskRow, type TaskStatus } from "../lib/work";
import { toast } from "./toast-store";
import { noteGone, taskArrived, taskGone, useWorkStore, type ListedNote, type ListedTask } from "./work";

/** The words of a refusal; `lost` instead, if given, when no answer came and nobody knows what was done. */
export function refusalText(err: unknown, lost?: string): string {
  if (err instanceof ApiError && err.message && (err.status > 0 || !lost)) return err.message;
  return lost ?? "연결 상태를 확인한 뒤 다시 시도하세요.";
}

const changedMeanwhile = (err: unknown) => err instanceof ApiError && err.code === TASK_CHANGED;

/**
 * Changes one field or the place of a task. When something else of it changed
 * meanwhile, the step is made on the task as it is now; when the same field
 * did, the other change stands and is shown.
 */
async function step(task: ListedTask, change: TaskChange, untouched: (now: TaskRow) => boolean): Promise<Task> {
  try {
    return await updateTask(task.project, task.id, task.revision, change);
  } catch (err) {
    if (!changedMeanwhile(err)) throw err;
    const now = await fetchTask(task.project, task.id);
    if (!untouched(now)) {
      taskArrived(task.project, now);
      throw new ApiError(409, `그사이 다른 곳에서 ‘${STATUS_LABEL[now.status]}’ 상태가 되었습니다.`);
    }
    return updateTask(task.project, task.id, now.revision, change);
  }
}

async function run(task: ListedTask, title: string, change: TaskChange, untouched: (now: TaskRow) => boolean): Promise<boolean> {
  try {
    taskArrived(task.project, await step(task, change, untouched), change.move);
    return true;
  } catch (err) {
    toast(title, "error", refusalText(err));
    return false;
  }
}

/** Also what 받아들이기 does with a proposal: it becomes 할 일. */
export function setTaskStatus(task: ListedTask, status: TaskStatus): Promise<boolean> {
  if (status === "proposed" || status === task.status) return Promise.resolve(false);
  return run(task, `#${task.number} 상태를 바꾸지 못했습니다`, { status }, (now) => now.status === task.status);
}

/** 완료 where only open tasks show: the task goes from there, and the toast has the way back. */
export async function finishTask(task: ListedTask): Promise<void> {
  if (!(await setTaskStatus(task, "done"))) return;
  toast(`#${task.number} 작업을 완료했습니다`, "success", task.title, {
    label: "되돌리기",
    run: () => {
      const now = useWorkStore.getState().tasks.find((t) => t.id === task.id);
      if (now?.status === "done") void setTaskStatus(now, task.status);
    },
  });
}

export function setTaskPriority(task: ListedTask, priority: TaskRow["priority"]): Promise<boolean> {
  return run(task, `#${task.number} 우선순위를 바꾸지 못했습니다`, { priority }, () => true);
}

/** Whether failed checks go back to its session. Throws what was refused. */
export async function saveTaskRetry(task: ListedTask, retry: boolean): Promise<void> {
  taskArrived(task.project, await step(task, { retry }, () => true));
}

/** Puts a task before another one, or at the end, in a state. */
export function moveTask(task: ListedTask, status: TaskStatus, before?: string): Promise<boolean> {
  return run(task, `#${task.number} 작업을 옮기지 못했습니다`, { move: { status, before } }, (now) => now.status === task.status);
}

/** Makes a session that is there already the one that works on a task. Nothing is sent to it. */
export async function giveSessionTask(task: Pick<ListedTask, "project" | "id" | "number">, session: Pick<Session, "key" | "title">): Promise<void> {
  try {
    taskArrived(task.project, await linkTask(task.project, task.id, { kind: "session", target: session.key, label: session.title, role: "assigned" }));
    toast(`#${task.number} 작업에 이 대화를 연결했습니다`, "success", "이제부터 하는 일의 진행과 결과가 작업에 보입니다.");
  } catch (err) {
    toast(`#${task.number} 작업에 연결하지 못했습니다`, "error", refusalText(err));
  }
}

export async function removeTask(task: Pick<ListedTask, "project" | "id" | "number">): Promise<boolean> {
  try {
    await deleteTask(task.project, task.id);
    taskGone(task.project, task.id);
    return true;
  } catch (err) {
    toast(`#${task.number} 작업을 삭제하지 못했습니다`, "error", refusalText(err));
    return false;
  }
}

export async function removeNote(note: Pick<ListedNote, "project" | "id">): Promise<boolean> {
  try {
    await deleteNote(note.project, note.id);
    noteGone(note.project, note.id);
    return true;
  } catch (err) {
    toast("메모를 삭제하지 못했습니다", "error", refusalText(err));
    return false;
  }
}
