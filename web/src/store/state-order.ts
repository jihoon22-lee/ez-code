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
// Local actions and older servers do not give every change a revision.
// Keep what changed after the read started, within each store. When REST
// overtakes SSE across a store switch the snapshot's epoch and revision
// also tell us which queued frames still belong to the old store.
import type { ProgressSummary, Project, Provider, Session, StateSnapshot } from "../lib/types";
import { providerOfSessionKey } from "./session-storage";

/** What changed between the start of a state read and its answer. */
export interface ChangesSince {
  /** A whole state was applied (the stream's snapshot, or a later read's answer). */
  snapshot: boolean;
  upserted: ReadonlySet<string>;
  removed: ReadonlySet<string>;
  /** Sessions whose progress was told. */
  progressed: ReadonlySet<string>;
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
  const progress = new Map<string, number>();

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
      progressed: new Set([...progress].flatMap(([key, at]) => (at > read.mark ? [key] : []))),
      providers: providersAt > read.mark,
      projects: projectsAt > read.mark,
    };
  }

  function end() {
    out -= 1;
    if (out > 0) return;
    rows.clear();
    progress.clear();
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
    progressed(key: string) {
      seq += 1;
      if (out > 0) progress.set(key, seq);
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
  progress: Readonly<Record<string, ProgressSummary>>;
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
  // A removal or upsert is for one store only. The answer may already
  // show a different store under the same provider and public keys.
  const moved = new Set<string>();
  if (Array.isArray(answer.providers) && (changes.providers || changes.upserted.size || changes.removed.size || changes.progressed.size)) {
    const before = new Map(current.providers.map((p) => [p.id, p.storageScope ?? ""]));
    for (const p of answer.providers) {
      if (before.has(p.id) && before.get(p.id) !== (p.storageScope ?? "")) moved.add(p.id);
    }
  }
  // The providers event that selects a different store is followed by
  // a resync. Never splice the other store's rows into this provider list.
  if (changes.providers && moved.size) return null;
  if (changes.providers) merged.providers = current.providers;
  if (changes.projects) merged.projects = current.projects;
  if (Array.isArray(answer.sessions) && (changes.upserted.size > 0 || changes.removed.size > 0)) {
    const now = new Map(current.sessions.map((s) => [s.key, s]));
    const sessions: Session[] = [];
    const seen = new Set<string>();
    for (const row of answer.sessions) {
      if (!moved.has(row.provider) && changes.removed.has(row.key)) continue;
      seen.add(row.key);
      sessions.push((!moved.has(row.provider) && changes.upserted.has(row.key) && now.get(row.key)) || row);
    }
    for (const key of changes.upserted) {
      const row = now.get(key);
      if (row && !moved.has(row.provider) && !seen.has(key)) sessions.push(row);
    }
    merged.sessions = sessions.sort(order);
  }
  if (answer.progress && (changes.progressed.size > 0 || changes.removed.size > 0)) {
    const progress = { ...answer.progress };
    for (const key of [...changes.progressed, ...changes.removed]) {
      if (moved.has(providerOfSessionKey(key))) continue;
      const now = current.progress[key];
      if (now) progress[key] = now;
      else delete progress[key];
    }
    merged.progress = progress;
  }
  return merged;
}
