// What the lists of sessions are made of: which sessions there are, where each
// belongs and in which order. Titles, states and counts are left out on
// purpose. They change with every event of a running session, and then only the
// row that shows them draws again (it reads its session by key), not the list.
import type { Session } from "./types";
import { isRunningStatus } from "./utils";

export type ListedSession = Pick<Session, "key" | "provider" | "native" | "parentNative" | "project" | "workspace" | "archived"> & {
  /** Last change, for the order. It stands still while the session runs, so that no row moves away under the pointer. */
  updated: number;
};

/** Newest first. */
export function compareListed(a: Pick<Session, "key" | "updated">, b: Pick<Session, "key" | "updated">): number {
  return (b.updated ?? 0) - (a.updated ?? 0) || a.key.localeCompare(b.key);
}

function same(a: ListedSession, b: ListedSession): boolean {
  return (
    a.updated === b.updated &&
    a.project === b.project &&
    a.workspace === b.workspace &&
    (a.parentNative ?? "") === (b.parentNative ?? "") &&
    Boolean(a.archived) === Boolean(b.archived)
  );
}

function entry(row: Session, was: Session | undefined, listed: ListedSession | undefined): ListedSession {
  const { key, provider, native, parentNative, project, workspace, archived } = row;
  const still = listed && was && isRunningStatus(was.status) && isRunningStatus(row.status);
  const next = { key, provider, native, parentNative, project, workspace, archived, updated: still ? listed.updated : (row.updated ?? 0) };
  return listed && same(listed, next) ? listed : next;
}

/** The list after one session came or changed; the same array when nothing a list is made of did. */
export function listOne(listed: ListedSession[], row: Session, was: Session | undefined): ListedSession[] {
  const at = listed.findIndex((s) => s.key === row.key);
  const next = entry(row, was, listed[at]);
  if (at >= 0 && next === listed[at]) return listed;
  const out = listed.slice();
  if (at >= 0) out[at] = next;
  else out.push(next);
  return out.sort(compareListed);
}

/** The list for a whole state; the same array when it says nothing new. */
export function listAll(listed: ListedSession[], sessions: readonly Session[], were: Readonly<Record<string, Session>>): ListedSession[] {
  const before = new Map(listed.map((s) => [s.key, s]));
  const out = sessions.map((row) => entry(row, were[row.key], before.get(row.key))).sort(compareListed);
  return out.length === listed.length && out.every((s, i) => s === listed[i]) ? listed : out;
}
