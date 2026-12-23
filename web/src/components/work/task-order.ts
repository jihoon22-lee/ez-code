// The order of tasks on the board and in the lists, and where one that is
// carried comes to stand. Plain functions: what the pointer and the keyboard
// do with them is in use-board-drag.ts.
import type { TaskStatus } from "../../lib/work";
import type { ListedTask } from "../../store/work";

/**
 * Whether two objects are the same task in the same state. The store makes new
 * objects of all tasks when one of them changes; a row that compares with this
 * draws again only when its own did. Every change of a task moves `updated`.
 */
export function sameTask(a: ListedTask, b: ListedTask): boolean {
  return a === b || (a.id === b.id && a.revision === b.revision && a.updated === b.updated && a.status === b.status && a.project === b.project);
}

export const newestFirst = (a: ListedTask, b: ListedTask) => (b.closed ?? 0) - (a.closed ?? 0);

/** The tasks of a state in the order they are shown: the user's own, or for 완료 the last one first. */
export function columnOf(tasks: readonly ListedTask[], status: TaskStatus): ListedTask[] {
  const own = tasks.filter((t) => t.status === status);
  return status === "done" ? own.sort(newestFirst) : own;
}

/**
 * A place for a task: before another one of its Project, or behind all of them.
 * Each Project has an order of its own; where several are shown their tasks
 * stand one Project after the other.
 */
export interface Landing {
  status: TaskStatus;
  before?: string;
}

/** 완료 is ordered by time and 제안 takes nothing: in them a task has no place to choose. */
const ordered = (status: TaskStatus) => status !== "done" && status !== "proposed";

/** Where a task stands now. */
export function ownLanding(column: readonly ListedTask[], task: ListedTask): Landing {
  if (!ordered(task.status)) return { status: task.status };
  const own = column.filter((t) => t.project === task.project);
  return { status: task.status, before: own[own.findIndex((t) => t.id === task.id) + 1]?.id };
}

/** The places a task can be put to in a column, from the top down. */
export function landingsIn(column: readonly ListedTask[], task: ListedTask, status: TaskStatus): Landing[] {
  if (!ordered(status)) return status === "done" || status === task.status ? [{ status }] : [];
  const others = column.filter((t) => t.project === task.project && t.id !== task.id);
  return [...others.map((t) => ({ status, before: t.id })), { status }];
}

/** The place for a task that is let go in front of the card at `slot`; none where it cannot stand. */
export function landingAt(column: readonly ListedTask[], task: ListedTask, status: TaskStatus, slot: number): Landing | null {
  if (!ordered(status)) return landingsIn(column, task, status)[0] ?? null;
  return { status, before: column.slice(slot).find((t) => t.project === task.project && t.id !== task.id)?.id };
}

/** Behind the last task of a Project; 0 when there is none. */
const endOf = (tasks: readonly ListedTask[], project: string) => tasks.map((t) => t.project).lastIndexOf(project) + 1;

export const sameLanding = (a: Landing | null, b: Landing | null) => a === b || (a?.status === b?.status && a?.before === b?.before);

/**
 * In front of which card of the column the task will stand: where the line is
 * drawn. That may be another place than where the pointer is, because the
 * tasks of a Project stay together. `projects` is the order of the Projects.
 */
export function lineAt(column: readonly ListedTask[], task: ListedTask, landing: Landing, projects: readonly string[]): number {
  if (landing.status === "done") return 0;
  const before = landing.before ? column.findIndex((t) => t.id === landing.before) : -1;
  if (before >= 0) return before;
  const end = endOf(column, task.project);
  if (end) return end;
  const rank = projects.indexOf(task.project);
  const next = column.findIndex((t) => projects.indexOf(t.project) > rank);
  return next < 0 ? column.length : next;
}

export type Columns = Readonly<Record<TaskStatus, readonly ListedTask[]>>;

/** The columns as they will be once the moves on their way are made: each task where its line was. */
export function withMoves(columns: Columns, moves: ReadonlyMap<string, Landing>, projects: readonly string[]): Columns {
  if (!moves.size) return columns;
  const out = { ...columns };
  for (const [id, landing] of moves) {
    const task = Object.values(out).flat().find((t) => t.id === id);
    if (!task) continue;
    out[task.status] = out[task.status].filter((t) => t !== task);
    const column = out[landing.status];
    const at = lineAt(column, task, landing, projects);
    out[landing.status] = [...column.slice(0, at), { ...task, status: landing.status }, ...column.slice(at)];
  }
  return out;
}

/**
 * The tasks that are done, the last one first, from what the store has and the
 * older ones that were read. While a Project has more than was read, nothing
 * older than its last known one is shown: something would be missing between.
 * `more` are the Projects that have more.
 */
export function joinDone(
  tasks: readonly ListedTask[],
  older: Readonly<Record<string, readonly ListedTask[]>>,
  closed: (project: string) => number,
): { tasks: ListedTask[]; more: string[]; total: number } {
  const known = new Set(tasks.map((t) => t.id));
  const byProject = new Map<string, ListedTask[]>();
  // Two registrations of one repository share their tasks: only the one they are listed for counts.
  for (const task of tasks) if (task.status === "done") byProject.set(task.project, [...(byProject.get(task.project) ?? []), task]);
  let from = 0;
  let total = 0;
  const more: string[] = [];
  const all: ListedTask[] = [];
  for (const [project, own] of byProject) {
    const read = [...own, ...(older[project] ?? []).filter((t) => !known.has(t.id))];
    all.push(...read);
    total += Math.max(read.length, closed(project));
    if (read.length >= closed(project)) continue;
    more.push(project);
    from = Math.max(from, Math.min(...read.map((t) => t.closed ?? 0)));
  }
  return { tasks: all.filter((t) => (t.closed ?? 0) >= from).sort(newestFirst), more, total };
}
