// The tasks and notes of the registered Projects, as lists. The Daemon says
// which Project changed (`work` event) and that one is read again; after a
// break of the stream, all are. Reading begins with the first view that asks.
//
// What one task holds beyond its row (text, criteria, history) belongs to the
// view that shows it.
import { useEffect } from "react";
import { create } from "zustand";
import { ApiError } from "../lib/api";
import { createCoalescedTask, createThrottle } from "../lib/coalesce";
import { READ_RETRY_MS, transient } from "../lib/retrying-read";
import { assignedSession, fetchWork, isOpen, type NoteRow, type ProjectWork, type TaskRow } from "../lib/work";
import { streamBus, useAppStore } from "./app-store";

/** A task with the Project it is listed for. */
export interface ListedTask extends TaskRow {
  project: string;
}

export interface ListedNote extends NoteRow {
  project: string;
}

interface WorkState {
  /** By the ID of the Project; only what was read. */
  projects: Readonly<Record<string, ProjectWork>>;
  /** All tasks and notes, each once: two registrations of one repository share them. */
  tasks: readonly ListedTask[];
  notes: readonly ListedNote[];
  /** The tasks of a session, by its key: the open one it was given last comes first. */
  bySession: Readonly<Record<string, readonly ListedTask[]>>;
  /** Everything was read once. */
  loaded: boolean;
  /** Why the last read failed; what is shown may be old. */
  error: string;
}

const EMPTY: WorkState = { projects: {}, tasks: [], notes: [], bySession: {}, loaded: false, error: "" };

export const useWorkStore = create<WorkState>(() => EMPTY);

function once<T extends { id: string }>(projects: readonly ProjectWork[], pick: (p: ProjectWork) => readonly T[]) {
  const seen = new Set<string>();
  return projects.flatMap((p) =>
    pick(p).flatMap((item) => {
      if (seen.has(item.id)) return [];
      seen.add(item.id);
      return [{ ...item, project: p.project }];
    }),
  );
}

function sessionsOf(tasks: readonly ListedTask[]): Record<string, ListedTask[]> {
  const out: Record<string, ListedTask[]> = {};
  for (const task of tasks) {
    for (const link of task.links) {
      if (link.kind === "session") (out[link.target] ??= []).push(task);
    }
  }
  const rank = (task: ListedTask, key: string) => (isOpen(task) ? 2 : 0) + (assignedSession(task)?.target === key ? 1 : 0);
  for (const [key, list] of Object.entries(out)) list.sort((a, b) => rank(b, key) - rank(a, key) || b.updated - a.updated);
  return out;
}

/** The state with `projects`, in the order of the page's list of Projects. */
function derived(projects: Record<string, ProjectWork>): Pick<WorkState, "projects" | "tasks" | "notes" | "bySession"> {
  const order = useAppStore.getState().projects.map((p) => p.id);
  const listed = order.flatMap((id) => (projects[id] ? [projects[id]] : []));
  const tasks = once(listed, (p) => p.tasks);
  return { projects, tasks, notes: once(listed, (p) => p.notes), bySession: sessionsOf(tasks) };
}

/** What was read; `all` when nothing else exists. The same answer again changes nothing. */
function arrived(read: readonly ProjectWork[], all: boolean) {
  useWorkStore.setState((s) => {
    const projects: Record<string, ProjectWork> = all ? {} : { ...s.projects };
    let changed = all && Object.keys(s.projects).length !== read.length;
    for (const work of read) {
      const was = s.projects[work.project];
      const same = was !== undefined && JSON.stringify(was) === JSON.stringify(work);
      projects[work.project] = same ? was : work;
      changed ||= !same;
    }
    return { ...(changed ? derived(projects) : {}), loaded: s.loaded || all, error: "" };
  });
}

// ---- reading ----

/** Projects to read again; "" stands for all. */
let wanted = new Set<string>();
let asked = false;
let failures = 0;
let retry: ReturnType<typeof setTimeout> | undefined;

const signedIn = () => useAppStore.getState().authState === "authenticated";

const reading = createCoalescedTask(async (signal) => {
  const now = wanted;
  wanted = new Set();
  if (!now.size || !signedIn()) return;
  clearTimeout(retry);
  try {
    if (now.has("")) {
      arrived(await fetchWork(undefined, signal), true);
    } else {
      for (const project of now) arrived(await fetchWork(project, signal), false);
    }
    failures = 0;
  } catch (err) {
    for (const project of now) wanted.add(project);
    useWorkStore.setState({ error: err instanceof ApiError ? err.message : "작업과 메모를 불러오지 못했습니다." });
    const wait = READ_RETRY_MS[failures];
    if (wait === undefined || !transient(err)) return;
    failures += 1;
    retry = setTimeout(() => reading.request(), wait);
  }
});
// An agent that marks six criteria sends six events.
const soon = createThrottle(() => reading.request(), 250);

function changed(project: string) {
  if (!asked) return;
  wanted.add(project);
  soon.call();
}

/** Reads everything again, now. */
export function reloadWork() {
  asked = true;
  failures = 0;
  wanted.add("");
  reading.request();
}

streamBus.onWork((project) => changed(project));
streamBus.onResync(() => changed(""));
useAppStore.subscribe((state, before) => {
  if (!asked) return;
  if (state.authState !== before.authState && signedIn()) return reloadWork();
  if (state.projects === before.projects) return;
  // One that is new here is read; one that went is no longer listed; and the
  // lists follow the order of the Projects.
  const { projects, loaded } = useWorkStore.getState();
  for (const { id } of state.projects) if (loaded && !projects[id]) changed(id);
  const kept = Object.fromEntries(state.projects.flatMap(({ id }) => (projects[id] ? [[id, projects[id]]] : [])));
  useWorkStore.setState(derived(kept));
});

/** The tasks with one at the end of its state, where the Daemon puts it, or before another; one that is done comes first. */
function placed(tasks: readonly TaskRow[], row: TaskRow, before?: string): TaskRow[] {
  const others = tasks.filter((t) => t.id !== row.id);
  const next = others.findIndex((t) => (row.status === "done" ? t.status === "done" : t.id === before));
  return next < 0 ? [...others, row] : [...others.slice(0, next), row, ...others.slice(next)];
}

/**
 * The answer to a change this page made: shown before the lists are read
 * again. `move` when the change gave the task a place.
 */
export function taskArrived(project: string, task: TaskRow, move?: { before?: string }) {
  const work = useWorkStore.getState().projects[project];
  if (!work) return changed(project);
  const { id, number, title, status, priority, starts, due, hasBody, total, met, author, revision, created, updated, closed, links } = task;
  const row: TaskRow = { id, number, title, status, priority, starts, due, hasBody, total, met, author, revision, created, updated, closed, links };
  const was = work.tasks.find((t) => t.id === id);
  const stays = !move && was?.status === status;
  const count = was ? Number(status === "done") - Number(was.status === "done") : 0;
  arrived([{ ...work, closed: work.closed + count, tasks: stays ? work.tasks.map((t) => (t.id === id ? row : t)) : placed(work.tasks, row, move?.before) }], false);
}

export function taskGone(project: string, id: string) {
  const work = useWorkStore.getState().projects[project];
  if (work) arrived([{ ...work, tasks: work.tasks.filter((t) => t.id !== id) }], false);
}

export function noteArrived(project: string, note: NoteRow) {
  const work = useWorkStore.getState().projects[project];
  if (!work) return changed(project);
  const { id, title, excerpt, pinned, author, editor, revision, created, updated, links } = note;
  const row: NoteRow = { id, title, excerpt, pinned, author, editor, revision, created, updated, links };
  const known = work.notes.some((n) => n.id === id);
  arrived([{ ...work, notes: known ? work.notes.map((n) => (n.id === id ? row : n)) : [row, ...work.notes] }], false);
}

export function noteGone(project: string, id: string) {
  const work = useWorkStore.getState().projects[project];
  if (work) arrived([{ ...work, notes: work.notes.filter((n) => n.id !== id) }], false);
}

// ---- for components ----

/** Starts the reading. Every view that shows tasks or notes calls it, or one of the hooks below. */
export function useWorkRead() {
  useEffect(() => {
    if (!asked) reloadWork();
  }, []);
}

/** A part of the tasks and notes. */
export function useWork<T>(select: (s: WorkState) => T): T {
  useWorkRead();
  return useWorkStore(select);
}

/** The open task a session was given last, unless the task went to another one since. */
export function useSessionTask(key: string): ListedTask | undefined {
  return useWork((s) => {
    const task = s.bySession[key]?.[0];
    return task && isOpen(task) && assignedSession(task)?.target === key ? task : undefined;
  });
}
