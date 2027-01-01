// The tasks and notes of the registered Projects, as lists. The Daemon says
// which Project changed (`work` event) and that one is read again; after a
// break of the stream, all are. Reading begins with the first view that asks.
//
// What one task holds beyond its row (text, criteria, history) belongs to the
// view that shows it.
import { useEffect } from "react";
import { create } from "zustand";
import { useShallow } from "zustand/react/shallow";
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
  /** Rows outside the overview, counted once per shared repository. */
  omittedReview: number;
  omittedDue: number;
  /** Everything was read once. */
  loaded: boolean;
  /** Why the last read failed; what is shown may be old. */
  error: string;
}

const EMPTY: WorkState = { projects: {}, tasks: [], notes: [], bySession: {}, omittedReview: 0, omittedDue: 0, loaded: false, error: "" };

export const useWorkStore = create<WorkState>(() => EMPTY);

// Keep unchanged projects' row identities across a refresh of another
// project. A project no longer registered does not keep a cache entry alive.
const mapped = new WeakMap<ProjectWork, { tasks: ListedTask[]; notes: ListedNote[] }>();

function listed(work: ProjectWork) {
  let rows = mapped.get(work);
  if (!rows) {
    const { project } = work;
    rows = { tasks: work.tasks.map((t) => ({ ...t, project })), notes: work.notes.map((n) => ({ ...n, project })) };
    mapped.set(work, rows);
  }
  return rows;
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
function derived(projects: Record<string, ProjectWork>) {
  const seen = new Set<string>();
  const tasks: ListedTask[] = [];
  const notes: ListedNote[] = [];
  let omittedReview = 0;
  let omittedDue = 0;
  for (const { id } of useAppStore.getState().projects) {
    const work = projects[id];
    if (!work) continue;
    const rows = listed(work);
    // Two registrations sharing an overview share its first task too.
    if (rows.tasks.length && !seen.has(rows.tasks[0].id)) {
      omittedReview += work.omittedReview ?? 0;
      omittedDue += work.omittedDue ?? 0;
    }
    for (const task of rows.tasks) {
      if (!seen.has(task.id)) tasks.push(task);
      seen.add(task.id);
    }
    for (const note of rows.notes) {
      if (!seen.has(note.id)) notes.push(note);
      seen.add(note.id);
    }
  }
  return { projects, tasks, notes, omittedReview, omittedDue, bySession: sessionsOf(tasks) };
}

/** What was read; `all` when nothing else exists. An overview never
 * satisfies a request from the full task view, even for an empty project. */
function arrived(read: readonly ProjectWork[], all: boolean, brief = false) {
  useWorkStore.setState((s) => {
    const projects: Record<string, ProjectWork> = all ? {} : { ...s.projects };
    let changed = all && Object.keys(s.projects).length !== read.length;
    for (const work of read) {
      const was = s.projects[work.project];
      const same = was !== undefined && was.tasks.length === work.tasks.length && was.notes.length === work.notes.length &&
        JSON.stringify(was) === JSON.stringify(work);
      projects[work.project] = same ? was : work;
      changed ||= !same;
    }
    const loaded = s.loaded || (all && !brief);
    if (!changed && loaded === s.loaded && !s.error) return s;
    return { ...(changed ? derived(projects) : {}), loaded, error: "" };
  });
}

// ---- reading ----

/** Projects to read again; "" stands for all. */
let wanted = new Set<string>();
let asked = false;
let overviewDay: string | undefined;
let generation = 0;
let failures = 0;
let retry: ReturnType<typeof setTimeout> | undefined;

const signedIn = () => useAppStore.getState().authState === "authenticated";

const reading = createCoalescedTask(async (signal) => {
  const now = wanted;
  wanted = new Set();
  if (!now.size || !signedIn()) return;
  clearTimeout(retry);
  const run = generation;
  const day = overviewDay;
  try {
    const all = now.has("");
    const changes: ProjectWork[] = [];
    for (const project of all ? [""] : now) {
      const fetched = await fetchWork(project || undefined, signal, day);
      if (generation !== run || !signedIn()) return;
      changes.push(...fetched);
    }
    arrived(changes, all, Boolean(day));
    failures = 0;
  } catch (err) {
    if (generation !== run || !signedIn()) return;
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

function requestLists(day?: string) {
  if (overviewDay !== day) generation++;
  overviewDay = day;
  asked = true;
  failures = 0;
  wanted.add("");
  reading.request();
}

/** A tool needs complete tasks and notes from now on. */
export function reloadWork() {
  requestLists();
}

streamBus.onWork((project) => changed(project));
streamBus.onResync(() => changed(""));
useAppStore.subscribe((state, before) => {
  if (!asked) return;
  if (state.authState !== before.authState) {
    generation++;
    if (signedIn()) return requestLists(overviewDay);
    clearTimeout(retry);
    wanted.clear();
    useWorkStore.setState(EMPTY);
    return;
  }
  // A session that just appeared may have linked tasks outside the preview.
  if (overviewDay && state.listed !== before.listed &&
    (state.listed.length !== before.listed.length || state.listed.some((row) => !before.sessionsByKey[row.key]))) changed("");
  if (state.projects === before.projects) return;
  // One that is new here is read; one that went is no longer listed; and the
  // lists follow the order of the Projects.
  const { projects, loaded } = useWorkStore.getState();
  for (const { id } of state.projects) if ((loaded || overviewDay) && !projects[id]) changed(id);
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
  // A completion from the overview must still be available to Undo.
  if (overviewDay) reloadWork();
  const work = useWorkStore.getState().projects[project];
  if (!work) return changed(project);
  const { id, number, title, status, priority, starts, due, hasBody, total, met, retry, author, revision, created, updated, closed, links } = task;
  const row: TaskRow = { id, number, title, status, priority, starts, due, hasBody, total, met, retry, author, revision, created, updated, closed, links };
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
    if (!asked || overviewDay) reloadWork();
  }, []);
}

/** A part of the tasks and notes. */
export function useWork<T>(select: (s: WorkState) => T): T {
  useWorkRead();
  return useWorkStore(select);
}

/** The overview and sidebar need only the rows they can show. The first
 * tool request supersedes any pending brief response. */
export function useBriefWork<T>(day: string, select: (s: WorkState) => T): T {
  useEffect(() => {
    if (!asked || (overviewDay && overviewDay !== day)) requestLists(day);
  }, [day]);
  return useWorkStore(select);
}

export function useListedTasks(project: string): readonly ListedTask[] {
  return useWork((s) => {
    if (!project) return s.tasks;
    const work = s.projects[project];
    return work ? listed(work).tasks : EMPTY.tasks;
  });
}

export function useListedNotes(project: string): readonly ListedNote[] {
  return useWork((s) => {
    if (!project) return s.notes;
    const work = s.projects[project];
    return work ? listed(work).notes : EMPTY.notes;
  });
}

/** The open tasks a session was given, without those that went to another one since. The one changed last comes first. */
export function useSessionTasks(key: string): readonly ListedTask[] {
  return useWork(useShallow((s) => s.bySession[key]?.filter((task) => isOpen(task) && assignedSession(task)?.target === key) ?? EMPTY.tasks));
}
