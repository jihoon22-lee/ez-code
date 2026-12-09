import { useCallback, useSyncExternalStore } from "react";
import type { QueueAddOutcome } from "../lib/queue-state";

// Queue adds whose outcome could not be established (Daemon unreachable).
// Their text is neither in the composer nor known to be queued, so it is
// persisted like drafts (a reload during an outage must not lose it) and
// settled again on load, on resync and on demand. Settlement of one add never
// runs twice at once, so an "absent" result returns its text only once.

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

export function createUnsettledAdds(storage: KeyValueStorage | null) {
  const bySession = new Map<string, UnsettledAdd[]>();
  const settling = new Set<string>();
  const listeners = new Set<() => void>();

  try {
    const raw = storage?.getItem(UNSETTLED_STORAGE_KEY);
    const parsed = raw ? (JSON.parse(raw) as Record<string, UnsettledAdd[]>) : {};
    for (const [key, adds] of Object.entries(parsed)) {
      const valid = Array.isArray(adds)
        ? adds.filter((a) => a && typeof a.id === "string" && typeof a.text === "string")
        : [];
      if (valid.length > 0) bySession.set(key, valid);
    }
  } catch { /* ignore unreadable storage */ }

  function save() {
    try {
      storage?.setItem(UNSETTLED_STORAGE_KEY, JSON.stringify(Object.fromEntries(bySession)));
    } catch { /* ignore quota errors */ }
    for (const fn of listeners) fn();
  }

  function remove(sessionKey: string, id: string) {
    const list = bySession.get(sessionKey);
    if (!list?.some((a) => a.id === id)) return;
    const next = list.filter((a) => a.id !== id);
    if (next.length > 0) bySession.set(sessionKey, next);
    else bySession.delete(sessionKey);
    save();
  }

  return {
    list(sessionKey: string): readonly UnsettledAdd[] {
      return bySession.get(sessionKey) ?? EMPTY;
    },
    sessions(): string[] {
      return [...bySession.keys()];
    },
    /**
     * Keeps an add whose outcome is unknown. Bounded: beyond the limits the
     * oldest entries are dropped (each is shown until then).
     */
    add(sessionKey: string, add: UnsettledAdd) {
      const next = [...(bySession.get(sessionKey) ?? []), add].slice(-UNSETTLED_PER_SESSION);
      bySession.set(sessionKey, next);
      let total = [...bySession.values()].reduce((n, l) => n + l.length, 0);
      while (total > UNSETTLED_TOTAL) {
        let oldest: [string, number] | null = null;
        for (const [key, list] of bySession) {
          if (list.length > 0 && (!oldest || list[0].at < oldest[1])) oldest = [key, list[0].at];
        }
        if (!oldest) break;
        const rest = bySession.get(oldest[0])!.slice(1);
        if (rest.length > 0) bySession.set(oldest[0], rest);
        else bySession.delete(oldest[0]);
        total--;
      }
      save();
    },
    remove,
    /**
     * Settles every add of a session once. An add already being settled is
     * skipped, so overlapping calls (mount, resync, "다시 확인") never report
     * the same outcome twice. Settled adds are removed before `onSettled`.
     */
    async settle(
      sessionKey: string,
      resolve: (id: string) => Promise<QueueAddOutcome>,
      onSettled: (add: UnsettledAdd, outcome: Exclude<QueueAddOutcome, "unknown">) => void,
    ) {
      for (const add of [...(bySession.get(sessionKey) ?? [])]) {
        if (settling.has(add.id)) continue;
        settling.add(add.id);
        try {
          const outcome = await resolve(add.id).catch((): QueueAddOutcome => "unknown");
          if (outcome === "unknown") continue;
          if (!bySession.get(sessionKey)?.some((a) => a.id === add.id)) continue;
          remove(sessionKey, add.id);
          onSettled(add, outcome);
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

export const unsettledAdds = createUnsettledAdds(typeof window === "undefined" ? null : window.localStorage);

export function useUnsettledAdds(sessionKey: string): readonly UnsettledAdd[] {
  const sub = useCallback((fn: () => void) => unsettledAdds.subscribe(fn), []);
  return useSyncExternalStore(sub, () => unsettledAdds.list(sessionKey));
}
