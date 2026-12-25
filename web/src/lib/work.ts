// The tasks and notes of a Project: the calls, and the words and the order
// every view of them shares. What a task is and who may change it is decided
// by the Daemon (internal/tasks); the store of what was read is store/work.ts.
import { api } from "./api";
import type {
  AssignedTask,
  HandoffAnswer,
  Note,
  NoteChange,
  NoteDraft,
  ProjectWork,
  ScheduleCalendar,
  Task,
  TaskAssignment,
  TaskChange,
  TaskDraft,
  TaskLink,
  TaskReviewRequest,
  TaskRow,
  WorkHit,
} from "./wire.gen";

export type {
  AssignedTask,
  HandoffAnswer,
  Note,
  NoteChange,
  NoteDraft,
  NoteRow,
  ProjectWork,
  ScheduleCalendar,
  ScheduledDay,
  Task,
  TaskAssignment,
  TaskChange,
  TaskCriterion,
  TaskDraft,
  TaskEntry,
  TaskLink,
  TaskMark,
  TaskRow,
  WorkHit,
} from "./wire.gen";

export type TaskStatus = TaskRow["status"];
export type TaskPriority = TaskRow["priority"];

/** The code of a refused write: what it was based on has changed since. */
export const TASK_CHANGED = "task-changed";

// ---- calls ----

const of = (project: string, rest: string) => `/api/projects/${encodeURIComponent(project)}/${rest}`;
const taskPath = (project: string, task: string, rest = "") => of(project, `tasks/${encodeURIComponent(task)}${rest}`);
const notePath = (project: string, note: string) => of(project, `notes/${encodeURIComponent(note)}`);

/** Everything kept for one Project, or for all of them. */
export async function fetchWork(project?: string, signal?: AbortSignal, overview?: string): Promise<ProjectWork[]> {
  const params = new URLSearchParams();
  if (project) params.set("project", project);
  if (overview) params.set("overview", overview);
  const query = params.size ? "?" + params : "";
  return (await api<{ projects: ProjectWork[] }>(`/api/work${query}`, { signal })).projects;
}

export async function searchWork(query: string, project?: string, signal?: AbortSignal): Promise<WorkHit[]> {
  const params = new URLSearchParams({ q: query, ...(project ? { project } : {}) });
  return (await api<{ hits: WorkHit[] }>(`/api/work/search?${params}`, { signal })).hits;
}

/** Older done tasks: the ones before `before` (their `closed`), newest first, 50 at a time. */
export async function fetchClosedTasks(project: string, before: number, signal?: AbortSignal): Promise<TaskRow[]> {
  return (await api<{ tasks: TaskRow[] }>(of(project, `tasks?before=${before}`), { signal })).tasks;
}

/** `ref` is the ID of a task or its number. */
export function fetchTask(project: string, ref: string, signal?: AbortSignal): Promise<Task> {
  return api<Task>(taskPath(project, ref), { signal });
}

export function createTask(project: string, draft: TaskDraft, requestId: string): Promise<Task> {
  return api<Task>(of(project, "tasks"), { body: { ...draft, requestId } });
}

/** `revision` is that of the task the change was made from. Refused with TASK_CHANGED when it is not the latest. */
export function updateTask(project: string, id: string, revision: number, change: TaskChange): Promise<Task> {
  return api<Task>(taskPath(project, id), { method: "PATCH", body: { revision, ...change } });
}

export function deleteTask(project: string, id: string): Promise<void> {
  return api<void>(taskPath(project, id), { method: "DELETE" });
}

export function commentTask(project: string, id: string, text: string): Promise<Task> {
  return api<Task>(taskPath(project, id, "/comments"), { body: { text } });
}

/** With the role `assigned`, what the session does from now on is work on the task. */
export function linkTask(project: string, id: string, link: Pick<TaskLink, "kind" | "target" | "label" | "role">): Promise<Task> {
  return api<Task>(taskPath(project, id, "/links"), { body: link });
}

export function unlinkTask(project: string, id: string, link: Pick<TaskLink, "kind" | "target">): Promise<Task> {
  const params = new URLSearchParams({ kind: link.kind, target: link.target });
  return api<Task>(taskPath(project, id, `/links?${params}`), { method: "DELETE" });
}

/** What a session, or a new one of a Provider, will be told of the task. */
export async function fetchTaskPrompt(project: string, id: string, to: { session: string } | { provider: string }, signal?: AbortSignal): Promise<string> {
  return (await api<{ text: string }>(taskPath(project, id, `/prompt?${new URLSearchParams(to)}`), { signal })).text;
}

/**
 * Asked again with the same `requestId`, the Daemon goes on with the first try
 * and makes nothing twice. `sessionStore` is the one the page took the session
 * or the Provider from.
 */
export function assignTask(project: string, id: string, assignment: TaskAssignment, sessionStore: string): Promise<AssignedTask> {
  return api<AssignedTask>(taskPath(project, id, "/assign"), { body: assignment, sessionStore });
}

/** Has a session that has not worked on the task hold what changed against its criteria. The answer becomes a comment. */
export function reviewTask(project: string, id: string, review: TaskReviewRequest, sessionStore: string): Promise<AssignedTask> {
  return api<AssignedTask>(taskPath(project, id, "/review"), { body: review, sessionStore });
}

/** Writes down where the work of a session stands, for another one to go on with. The same `requestId` makes no second note. */
export function handOff(session: string, requestId: string): Promise<HandoffAnswer> {
  return api<HandoffAnswer>(`/api/sessions/${encodeURIComponent(session)}/handoff`, { body: { requestId } });
}

export function fetchNote(project: string, id: string, signal?: AbortSignal): Promise<Note> {
  return api<Note>(notePath(project, id), { signal });
}

export function createNote(project: string, draft: NoteDraft, requestId: string): Promise<Note> {
  return api<Note>(of(project, "notes"), { body: { ...draft, requestId } });
}

/** Refused with TASK_CHANGED, as updateTask. */
export function updateNote(project: string, id: string, revision: number, change: NoteChange): Promise<Note> {
  return api<Note>(notePath(project, id), { method: "PATCH", body: { revision, ...change } });
}

export function deleteNote(project: string, id: string): Promise<void> {
  return api<void>(notePath(project, id), { method: "DELETE" });
}

/** The address of a download with all tasks and notes of a Project. */
export function workExportUrl(project: string, format: "markdown" | "json"): string {
  return of(project, `work/export?format=${format}`);
}

/** The runs of the schedules from one day to another, both included (yyyy-mm-dd, 62 days at most). */
export function fetchCalendar(from: string, to: string, signal?: AbortSignal): Promise<ScheduleCalendar> {
  return api<ScheduleCalendar>(`/api/calendar?${new URLSearchParams({ from, to })}`, { signal });
}

// ---- words and order ----

/** The states of a task, in the order the user should look at them. */
export const TASK_STATUSES = [
  { id: "review", label: "확인 필요" },
  { id: "doing", label: "진행 중" },
  { id: "todo", label: "할 일" },
  { id: "proposed", label: "제안" },
  { id: "held", label: "보류" },
  { id: "done", label: "완료" },
] as const satisfies readonly { id: TaskStatus; label: string }[];

/** The columns of the board, as work moves. 보류 stands apart. */
export const BOARD_COLUMNS: readonly TaskStatus[] = ["proposed", "todo", "doing", "review", "done"];

export const STATUS_LABEL = Object.fromEntries(TASK_STATUSES.map((s) => [s.id, s.label])) as Record<TaskStatus, string>;

export const PRIORITY_LABEL: Record<TaskPriority, string> = { [1]: "높음", [0]: "보통", [-1]: "낮음" };

/** The states a task may be put in by hand. 제안 is only what an agent begins with. */
export function statusChoices(status: TaskStatus): TaskStatus[] {
  const all: TaskStatus[] = ["todo", "doing", "review", "done", "held"];
  return all.filter((s) => s !== status);
}

export const isOpen = (task: Pick<TaskRow, "status">) => task.status !== "done";

export interface TaskGroup {
  status: TaskStatus;
  tasks: TaskRow[];
}

/** The groups that have tasks. The order inside a group is the user's, as the Daemon sent it. */
export function groupTasks<T extends TaskRow>(tasks: readonly T[]): { status: TaskStatus; tasks: T[] }[] {
  return TASK_STATUSES.map(({ id }) => ({ status: id, tasks: tasks.filter((t) => t.status === id) })).filter((g) => g.tasks.length > 0);
}

/** The session a task was given to last. */
export function assignedSession(task: Pick<TaskRow, "links">): TaskLink | undefined {
  let last: TaskLink | undefined;
  for (const link of task.links) {
    if (link.kind === "session" && link.role === "assigned" && (link.created ?? 0) >= (last?.created ?? -1)) last = link;
  }
  return last;
}

// ---- days ----
// A task's dates are days (yyyy-mm-dd) and no moments: they are compared as
// text and never turned into another time zone.

const pad = (n: number) => String(n).padStart(2, "0");

/** The day of a moment, on this browser's calendar. */
export function dayOf(epoch: number): string {
  const d = new Date(epoch);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function noon(day: string): number {
  const [y, m, d] = day.split("-").map(Number);
  return Date.UTC(y, m - 1, d, 12);
}

/** Days from one to another; negative when `to` is earlier. */
export function daysBetween(from: string, to: string): number {
  return Math.round((noon(to) - noon(from)) / 86_400_000);
}

export function addDays(day: string, days: number): string {
  const d = new Date(noon(day) + days * 86_400_000);
  return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`;
}

/** 0 is Sunday. */
export function weekdayOf(day: string): number {
  return new Date(noon(day)).getUTCDay();
}

const WEEKDAYS = "일월화수목금토";

/** "12월 30일 (수)", with the year when it is another than `today`'s. */
export function dayText(day: string, today: string): string {
  const [y, m, d] = day.split("-").map(Number);
  return `${day.slice(0, 4) === today.slice(0, 4) ? "" : `${y}년 `}${m}월 ${d}일 (${WEEKDAYS[weekdayOf(day)]})`;
}

export type DueState = "late" | "today" | "soon" | "later";

/** How near a task's due day is. Nothing without one, and for a task that is done. */
export function dueState(task: Pick<TaskRow, "due" | "status">, today: string): DueState | undefined {
  if (!task.due || !isOpen(task)) return undefined;
  const days = daysBetween(today, task.due);
  return days < 0 ? "late" : days === 0 ? "today" : days <= 3 ? "soon" : "later";
}

/** "3일 지남", "오늘", "내일", then the day itself. */
export function dueText(due: string, today: string): string {
  const days = daysBetween(today, due);
  if (days < 0) return `${-days}일 지남`;
  if (days === 0) return "오늘";
  return days === 1 ? "내일" : dayText(due, today);
}

/** Tasks that are due today or late, the latest first. A proposal is not yet anyone's work. */
export function dueNow<T extends TaskRow>(tasks: readonly T[], today: string): T[] {
  return tasks
    .filter((t) => t.status !== "proposed" && t.status !== "held" && ["late", "today"].includes(dueState(t, today) ?? ""))
    .sort((a, b) => (a.due! < b.due! ? -1 : a.due! > b.due! ? 1 : b.priority - a.priority));
}
