import { onStoreSwitch, sessionStorageView, storedSession, updateInactive, visibleKey } from "./session-storage";
import { useCallback, useSyncExternalStore } from "react";
import type { QueueAddOutcome } from "../lib/queue-state";
import { safeStorage } from "../lib/safe-storage";
import { keepsSessionState } from "./session-lifecycle";

// Queue adds whose outcome could not be established (Daemon unreachable).
// Their text is neither in the composer nor known to be queued, so it is
// persisted like drafts (a reload during an outage must not lose it) and
// settled again on load, on resync and on demand.
//
// Several tabs share the stored list. Storage is the source of truth: every
// change re-reads it and applies only that change (an explicit add or an
// explicit remove of one ID) before writing, so one tab never erases or
// resurrects another tab's entries, and other tabs pick changes up through
// the `storage` event. Whoever removes an entry from storage first owns its
// outcome; a tab that finds it already gone reports nothing, so an "absent"
// text goes back to exactly one composer.

export interface UnsettledAdd {
  id: string;
  text: string;
  at: number;
}

export interface KeyValueStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

export const UNSETTLED_STORAGE_KEY = "ez-code-unsettled-queue-v1";
export const UNSETTLED_PER_SESSION = 16;
export const UNSETTLED_TOTAL = 64;

const EMPTY: readonly UnsettledAdd[] = [];

type Stored = Map<string, UnsettledAdd[]>;

export function createUnsettledAdds(
  storage: KeyValueStorage | null,
  /** Calls back when another tab changed the stored list. */
  watchExternal?: (changed: () => void) => void,
) {
  let bySession: Stored = new Map();
  const settling = new Set<string>();
  const listeners = new Set<() => void>();

  function read(): Stored {
    const out: Stored = new Map();
    try {
      const raw = storage?.getItem(UNSETTLED_STORAGE_KEY);
      const parsed = raw ? (JSON.parse(raw) as Record<string, UnsettledAdd[]>) : {};
      for (const [key, adds] of Object.entries(parsed)) {
        const valid = Array.isArray(adds)
          ? adds.filter((a) => a && typeof a.id === "string" && typeof a.text === "string")
          : [];
        if (valid.length > 0) out.set(key, valid);
      }
    } catch { /* ignore unreadable storage */ }
    // Without storage the memory copy is the only one.
    return storage ? out : new Map(bySession);
  }

  function publish(next: Stored) {
    bySession = next;
    for (const fn of listeners) fn();
  }

  function write(next: Stored) {
    try {
      storage?.setItem(UNSETTLED_STORAGE_KEY, JSON.stringify(Object.fromEntries(next)));
    } catch { /* ignore quota errors */ }
    publish(next);
  }

  /** Re-reads the stored list (another tab changed it). */
  function refresh() {
    publish(read());
  }

  /** Removes one entry; true only if this call took it out of storage. */
  function remove(sessionKey: string, id: string): boolean {
    const current = read();
    const list = current.get(sessionKey);
    if (!list?.some((a) => a.id === id)) {
      publish(current);
      return false;
    }
    const rest = list.filter((a) => a.id !== id);
    if (rest.length > 0) current.set(sessionKey, rest);
    else current.delete(sessionKey);
    write(current);
    return true;
  }

  bySession = read();
  watchExternal?.(refresh);

  return {
    list(sessionKey: string): readonly UnsettledAdd[] {
      return bySession.get(sessionKey) ?? EMPTY;
    },
    sessions(): string[] {
      return [...bySession.keys()];
    },
    /**
     * Keeps an add whose outcome is unknown. Returns false (and keeps
     * nothing) at the per-session or total bound: the caller then leaves the
     * text with the user instead of evicting someone else's.
     */
    add(sessionKey: string, add: UnsettledAdd): boolean {
      const current = read();
      const list = current.get(sessionKey) ?? [];
      const total = [...current.values()].reduce((n, l) => n + l.length, 0);
      if (list.length >= UNSETTLED_PER_SESSION || total >= UNSETTLED_TOTAL) {
        publish(current);
        return false;
      }
      current.set(sessionKey, [...list, add]);
      write(current);
      return true;
    },
    remove,
    refresh,
    /**
     * Drops the entries of one session (it is gone). Which sessions are gone
     * is not decided here: an empty or not yet loaded session list proves
     * nothing (see `sessionSurvival`).
     */
    dropSession(sessionKey: string) {
      const current = read();
      if (current.delete(sessionKey)) write(current);
      else publish(current);
    },
    /**
     * Settles every add of a session once. An add already being settled in
     * this tab is skipped; across tabs, only the tab whose remove takes the
     * entry out of storage reports its outcome.
     */
    async settle(
      sessionKey: string,
      resolve: (id: string) => Promise<QueueAddOutcome>,
      onSettled: (add: UnsettledAdd, outcome: Exclude<QueueAddOutcome, "unknown">) => void,
    ) {
      for (const add of [...(read().get(sessionKey) ?? [])]) {
        if (settling.has(add.id)) continue;
        settling.add(add.id);
        try {
          const outcome = await resolve(add.id).catch((): QueueAddOutcome => "unknown");
          if (outcome === "unknown") continue;
          if (remove(sessionKey, add.id)) onSettled(add, outcome);
        } finally {
          settling.delete(add.id);
        }
      }
    },
    subscribe(fn: () => void) {
      listeners.add(fn);
      return () => { listeners.delete(fn); };
    },
  };
}

// A browser with storage disabled still has multiple store namespaces in
// this tab. Keep the same partitioning as a browser that can persist writes.
function queueStorage(): KeyValueStorage {
  const storage = safeStorage();
  if (storage) return storage;
  const memory = new Map<string, string>();
  return {
    getItem: (key) => memory.get(key) ?? null,
    setItem: (key, value) => { memory.set(key, value); },
  };
}

export const unsettledAdds = createUnsettledAdds(
  sessionStorageView(queueStorage()),
  (changed) => {
    onStoreSwitch(changed);
    if (typeof window === "undefined") return;
    window.addEventListener("storage", (e) => {
      if (e.key === UNSETTLED_STORAGE_KEY || e.key === null) changed();
    });
  },
);

// An unanswered queue write is never a plain draft. If the store changed
// during the POST, leave it for receipt reconciliation in that store only.
const delayed = new Map<string, UnsettledAdd[]>();
export function retainInactiveAdd(key: string, scope: string, add: UnsettledAdd) {
  const owner = storedSession(key, scope);
  if (updateInactive<UnsettledAdd[]>(UNSETTLED_STORAGE_KEY, owner, (rows = []) =>
    rows.some((r) => r.id === add.id) ? rows : [...rows, add],
  )) return;
  delayed.set(owner, [...(delayed.get(owner) ?? []), add]);
}
onStoreSwitch(() => {
  for (const [owner, rows] of delayed) {
    const key = visibleKey(owner);
    if (!key) continue;
    const left = rows.filter((add) => !unsettledAdds.add(key, add));
    if (left.length) delayed.set(owner, left);
    else delayed.delete(owner);
  }
});

keepsSessionState({ name: "unsettled queue adds", partitioned: true, drop: unsettledAdds.dropSession, sessions: unsettledAdds.sessions });

export function useUnsettledAdds(sessionKey: string): readonly UnsettledAdd[] {
  const sub = useCallback((fn: () => void) => unsettledAdds.subscribe(fn), []);
  return useSyncExternalStore(sub, () => unsettledAdds.list(sessionKey));
}
