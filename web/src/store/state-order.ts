// Where an answer to GET /api/state belongs among the stream's changes.
//
// The stream reports sessions, Providers and Projects in order. A state read
// is a picture the Daemon takes some time after the request left, and its
// answer lands among those reports at no particular point. Applied whole it
// would undo what the stream said while the request was out: a run that
// ended would run again, a removed session would come back, and a session
// created meanwhile would be missing, which makes its Provider look as if it
// had listed without it, so what was typed for it would be pruned.
//
// Neither a row nor a state answer carries anything to order them by (and a
// v0.8.1 Daemon never will), so the page orders them by what it saw itself:
// whatever the stream, or the page's own actions, changed after a read began
// stays as it is when that read's answer is applied. Such a row is either
// what the answer holds too or newer than it, and anything newer still is
// yet to come over the stream.
import type { Project, Provider, Session, StateSnapshot } from "../lib/types";

/** What changed between the start of a state read and its answer. */
export interface ChangesSince {
  /** A whole state was applied (the stream's snapshot, or a later read's answer). */
  snapshot: boolean;
  upserted: ReadonlySet<string>;
  removed: ReadonlySet<string>;
  providers: boolean;
  projects: boolean;
}

export interface StateRead {
  readonly mark: number;
}

export function createStateJournal() {
  let seq = 0;
  let out = 0;
  let snapshotAt = 0;
  let providersAt = 0;
  let projectsAt = 0;
  // Kept only while a read is out, so it stays small.
  const rows = new Map<string, { at: number; removed: boolean }>();

  function row(key: string, removed: boolean) {
    seq += 1;
    if (out > 0) rows.set(key, { at: seq, removed });
  }

  function since(read: StateRead): ChangesSince {
    const upserted = new Set<string>();
    const removed = new Set<string>();
    for (const [key, change] of rows) {
      if (change.at > read.mark) (change.removed ? removed : upserted).add(key);
    }
    return {
      snapshot: snapshotAt > read.mark,
      upserted,
      removed,
      providers: providersAt > read.mark,
      projects: projectsAt > read.mark,
    };
  }

  function end() {
    out -= 1;
    if (out === 0) rows.clear();
  }

  return {
    /** A state read is leaving. */
    begin(): StateRead {
      out += 1;
      seq += 1;
      return { mark: seq };
    },
    /**
     * The read's answer is here: what changed since it left. Unless a whole
     * state was applied meanwhile, the caller applies the answer, and reads
     * that left before this one find a whole state applied since they left.
     */
    land(read: StateRead): ChangesSince {
      const changes = since(read);
      if (!changes.snapshot) snapshotAt = Math.max(snapshotAt, read.mark);
      end();
      return changes;
    },
    /** The read failed. */
    fail(_read: StateRead) {
      end();
    },
    snapshot() {
      seq += 1;
      snapshotAt = seq;
    },
    upserted(key: string) {
      row(key, false);
    },
    removed(key: string) {
      row(key, true);
    },
    providers() {
      seq += 1;
      providersAt = seq;
    },
    projects() {
      seq += 1;
      projectsAt = seq;
    },
    /** How many reads are out (for tests). */
    get out() {
      return out;
    },
  };
}

export type StateJournal = ReturnType<typeof createStateJournal>;

export interface CurrentState {
  sessions: Session[];
  providers: Provider[];
  projects: Project[];
}

/**
 * The state to apply for a read's answer: the answer, with what changed while
 * the read was out left as it is now. Null when a whole state was applied
 * meanwhile, which leaves nothing of the answer to use.
 */
export function mergeStateAnswer(
  answer: StateSnapshot,
  current: CurrentState,
  changes: ChangesSince,
  order: (a: Session, b: Session) => number,
): StateSnapshot | null {
  if (changes.snapshot) return null;
  if (!answer || typeof answer !== "object") return answer;
  const merged: StateSnapshot = { ...answer };
  if (changes.providers) merged.providers = current.providers;
  if (changes.projects) merged.projects = current.projects;
  if (Array.isArray(answer.sessions) && (changes.upserted.size > 0 || changes.removed.size > 0)) {
    const now = new Map(current.sessions.map((s) => [s.key, s]));
    const sessions: Session[] = [];
    const seen = new Set<string>();
    for (const row of answer.sessions) {
      if (changes.removed.has(row.key)) continue;
      seen.add(row.key);
      sessions.push((changes.upserted.has(row.key) && now.get(row.key)) || row);
    }
    for (const key of changes.upserted) {
      const row = now.get(key);
      if (row && !seen.has(key)) sessions.push(row);
    }
    merged.sessions = sessions.sort(order);
  }
  return merged;
}
