// The changes a user makes to one open task, and the task as it is known.
//
// Changes go one after another, each on the revision the one before answered,
// so quick edits never collide with themselves. A change is made only on what
// the user saw: when its field is another by now, nothing is sent and the
// caller gets the other value. That is checked before every request and not
// only after a refusal, because the panel reads the task again while the user
// types: the revision is then new although the user has not seen the change.
import { createStore } from "zustand/vanilla";
import { ApiError } from "../../lib/api";
import { retryingRead, transient } from "../../lib/retrying-read";
import {
  commentTask,
  fetchTask,
  isOpen,
  linkTask,
  TASK_CHANGED,
  unlinkTask,
  updateTask,
  type Task,
  type TaskChange,
  type TaskCriterion,
  type TaskLink,
  type TaskPriority,
  type TaskStatus,
} from "../../lib/work";
import { toast } from "../../store/toast-store";
import { taskArrived, type ListedTask } from "../../store/work";
import { refusalText } from "../../store/work-actions";

export interface TaskValues {
  title: string;
  body: string;
  priority: TaskPriority;
  /** "" for none, as `due`. */
  starts: string;
  due: string;
  status: TaskStatus;
  /** Failed checks go back to its session. */
  retry: boolean;
}

/** `theirs` is what somebody else made of it: nothing was written. */
export type Outcome<T = string> = { ok: true } | { ok: false; problem: string } | { ok: false; theirs: T };

export interface OpenTask {
  task?: Task;
  /** Why the last read failed; `task` may be old. */
  error: string;
  /** It was deleted. */
  gone: boolean;
}

/** What a change comes to on the task as it is now. `saved` hears the answer before anyone sees it. */
type Step<T> = (now: Task) => { change: TaskChange; saved?: (task: Task) => void } | { theirs: T } | "done";

/** More changes than this between a read and a write are no accident. */
const TRIES = 5;

export const valueOf = <F extends keyof TaskValues>(task: Partial<Pick<Task, keyof TaskValues>>, field: F) => (task[field] ?? (field === "retry" ? false : "")) as TaskValues[F];

const lastEntry = (task: Task) => task.history.at(-1)?.id ?? 0;
const hasCode = (err: unknown, status: number, code?: string) => err instanceof ApiError && err.status === status && (!code || err.code === code);

export type TaskEditor = ReturnType<typeof createTaskEditor>;

export function createTaskEditor(project: string, id: string) {
  const state = createStore<OpenTask>(() => ({ error: "", gone: false }));
  let row: ListedTask | undefined;
  /** Nobody sees an outcome any more: the panel was closed. */
  let closed = false;

  // ---- reading ----

  /** Every change adds to the history, so its last entry tells which of two answers is the newer. */
  function adopt(next: Task): Task {
    const { task } = state.getState();
    const newest = task && lastEntry(task) > lastEntry(next) ? task : next;
    state.setState({ task: newest, error: "", gone: false });
    return newest;
  }

  async function read(): Promise<Task> {
    try {
      return adopt(await fetchTask(project, id));
    } catch (err) {
      state.setState(hasCode(err, 404) ? { gone: true } : { error: refusalText(err) });
      throw err;
    }
  }

  const reader = retryingRead(async () => void (await read()), { again: transient });

  /** The row in the lists changed, or the task has none there. */
  function look(listed: ListedTask | undefined) {
    row = listed;
    const { task } = state.getState();
    const same = task && row && task.revision === row.revision && task.updated === row.updated && JSON.stringify(task.links) === JSON.stringify(row.links);
    if (!same) void reader.run();
  }

  // ---- writing ----

  let last: Promise<unknown> = Promise.resolve();

  function inTurn<T>(work: () => Promise<Outcome<T>>): Promise<Outcome<T>> {
    const outcome = last.then(work).catch((err: unknown): Outcome<T> => {
      if (hasCode(err, 404)) state.setState({ gone: true });
      return { ok: false, problem: refusalText(err) };
    });
    last = outcome;
    return outcome.then((o) => {
      if (closed && !o.ok) toast("작업을 저장하지 못했습니다", "error", "problem" in o ? o.problem : "그사이 다른 곳에서 바뀌었습니다. 작업을 다시 열어 확인하세요.");
      return o;
    });
  }

  function answered(task: Task): Outcome<never> {
    const newest = adopt(task);
    // An old task that is done is in no list, and does not come into one by a comment.
    if (row || isOpen(newest)) taskArrived(row?.project ?? project, newest);
    return { ok: true };
  }

  const send = (call: () => Promise<Task>) => inTurn(async () => answered(await call()));

  function change<T = never>(step: Step<T>): Promise<Outcome<T>> {
    return inTurn(async () => {
      const known = state.getState().task;
      let now = known ?? (await read());
      // Only what was read for this change can say that there is nothing to
      // do or that somebody was faster.
      let fresh = !known;
      for (let tries = 1; ; tries++) {
        const next = step(now);
        if (next === "done" || "theirs" in next) {
          if (fresh) return next === "done" ? { ok: true } : { ok: false, theirs: next.theirs };
        } else {
          try {
            const task = await updateTask(project, id, now.revision, next.change);
            next.saved?.(task);
            return answered(task);
          } catch (err) {
            if (!hasCode(err, 409, TASK_CHANGED) || tries >= TRIES) throw err;
          }
        }
        now = await read();
        fresh = true;
      }
    });
  }

  /** What this panel wrote last, by field: the user knows it although the edit began before it. */
  const own = new Map<string, unknown>();

  /** `known` is the value the user saw when the edit began. */
  function set<F extends keyof TaskValues>(field: F, value: TaskValues[F], known: TaskValues[F]): Promise<Outcome<TaskValues[F]>> {
    return change<TaskValues[F]>((now) => {
      const current = valueOf(now, field);
      if (current === value) return "done";
      if (current !== known && current !== own.get(field)) return { theirs: current };
      return { change: { [field]: value }, saved: (task) => own.set(field, valueOf(task, field)) };
    });
  }

  // ---- criteria ----
  // An ID belongs to one text: an edited criterion gets another. `origins`
  // leads from the IDs this panel caused back to the one the user began with.

  const origins = new Map<string, string>();
  const origin = (criterion: string) => origins.get(criterion) ?? criterion;
  const indexIn = (now: Task, c: TaskCriterion) => now.criteria.findIndex((x) => origin(x.id) === origin(c.id));

  function mark(c: TaskCriterion, met: boolean): Promise<Outcome<null>> {
    const key = `mark:${origin(c.id)}`;
    return change<null>((now) => {
      const current = now.criteria[indexIn(now, c)];
      if (!current) return { theirs: null };
      if (current.met === met) return "done";
      // Somebody marked it since, maybe with a note the user has not read.
      if (current.at !== c.at && current.at !== own.get(key)) return { theirs: null };
      return { change: { marks: [{ id: current.id, met }] }, saved: (task) => own.set(key, task.criteria[indexIn(task, c)]?.at) };
    });
  }

  const addCriterion = (text: string) => change((now) => ({ change: { criteria: [...now.criteria, { id: "", text, met: false }] } }));

  /** `theirs` when it was removed or got another text meanwhile. */
  function editCriterion(c: TaskCriterion, text: string): Promise<Outcome<null>> {
    return change<null>((now) => {
      const at = indexIn(now, c);
      if (at < 0) return { theirs: null };
      if (now.criteria[at].text === text) return "done";
      return {
        change: { criteria: now.criteria.map((x, i) => (i === at ? { ...x, text } : x)) },
        saved: (task) => task.criteria[at] && origins.set(task.criteria[at].id, origin(c.id)),
      };
    });
  }

  const removeCriterion = (c: TaskCriterion) =>
    change((now) => {
      const at = indexIn(now, c);
      return at < 0 ? "done" : { change: { criteria: now.criteria.filter((_, i) => i !== at) } };
    });

  return {
    state,
    look,
    reload: () => void reader.run(),
    set,
    mark,
    addCriterion,
    editCriterion,
    removeCriterion,
    /** The ID a criterion had when the panel first saw it. */
    origin,
    comment: (text: string) => send(() => commentTask(project, id, text)),
    link: (link: Pick<TaskLink, "kind" | "target">) => send(() => linkTask(project, id, link)),
    unlink: (link: Pick<TaskLink, "kind" | "target">) => send(() => unlinkTask(project, id, link)),
    /** Somebody shows the outcomes, until what this returns is called; then a failure is told in a toast. */
    attach() {
      closed = false;
      const end = reader.start();
      return () => {
        closed = true;
        end();
      };
    },
  };
}
