// One reader for each thing several parts of the screen show (a workspace's
// Git status): they share one answer and one request, and all of them see a
// newer answer when the Daemon says it changed or the stream comes back.
//
// What a failed read leaves is the last answer with the error beside it, so
// a view can say that what it shows may be old.

export interface QueryState<T> {
  /** The last answer. Kept while a newer read is under way or has failed. */
  readonly data: T | undefined;
  /** Why the last read failed; cleared by the next read that succeeds. */
  readonly error: unknown;
  readonly loading: boolean;
}

export interface KeyedQuery<T> {
  /** The same object until something about the key changes. */
  get(key: string): QueryState<T>;
  /** Listens for changes of the key. The first listener of a key reads it, as does one that comes after an invalidation nobody was there for. */
  subscribe(key: string, listener: () => void): () => void;
  /** Reads now and tells every listener. An answer that a later read overtook is dropped. */
  reload(key: string): Promise<void>;
  /** The answer came another way, such as with a refusal: it is newer than what a read on its way would bring. */
  put(key: string, data: T): void;
  /**
   * The key changed: read again soon, once for a burst of calls, and after a
   * read that is on its way: with changes that come faster than an answer, there
   * would never be one. With no listener the read waits for the next one.
   */
  invalidate(key: string): void;
  /** Everything may have changed (the stream came back). */
  invalidateAll(): void;
}

interface Entry<T> {
  state: QueryState<T>;
  listeners: Set<() => void>;
  serial: number;
  abort?: AbortController;
  timer?: ReturnType<typeof setTimeout>;
  /** Changed while nobody listened. */
  stale: boolean;
  /** Changed while it was read. */
  again: boolean;
}

const EMPTY: QueryState<never> = Object.freeze({ data: undefined, error: undefined, loading: false });

export function createKeyedQuery<T>(
  read: (key: string, signal: AbortSignal) => Promise<T>,
  /** How long a burst of invalidations is gathered before one read. */
  gatherMs = 150,
): KeyedQuery<T> {
  const entries = new Map<string, Entry<T>>();

  const entry = (key: string) => {
    let e = entries.get(key);
    if (!e) {
      e = { state: EMPTY, listeners: new Set(), serial: 0, stale: true, again: false };
      entries.set(key, e);
    }
    return e;
  };
  const set = (e: Entry<T>, state: QueryState<T>) => {
    e.state = state;
    for (const listener of [...e.listeners]) listener();
  };

  /** Ends what is planned or on its way: something newer comes. */
  const overtake = (e: Entry<T>) => {
    clearTimeout(e.timer);
    e.timer = undefined;
    e.stale = e.again = false;
    e.abort?.abort();
    return ++e.serial;
  };

  async function reload(key: string) {
    if (!key) return;
    const e = entry(key);
    const serial = overtake(e);
    const abort = new AbortController();
    e.abort = abort;
    if (!e.state.loading) set(e, { ...e.state, loading: true });
    try {
      const data = await read(key, abort.signal);
      if (serial === e.serial) set(e, { data, error: undefined, loading: false });
    } catch (error) {
      if (serial === e.serial) set(e, { data: e.state.data, error, loading: false });
    }
    if (serial === e.serial && e.again) invalidate(key);
  }

  function invalidate(key: string) {
    if (!key) return;
    const e = entry(key);
    if (e.listeners.size === 0) {
      e.stale = true;
      return;
    }
    if (e.timer !== undefined) return;
    if (e.state.loading) e.again = true;
    else e.timer = setTimeout(() => void reload(key), gatherMs);
  }

  return {
    get: (key) => entries.get(key)?.state ?? EMPTY,
    subscribe(key, listener) {
      if (!key) return () => {};
      const e = entry(key);
      e.listeners.add(listener);
      // Also when a read is on its way: it began before the change.
      if (e.stale) void reload(key);
      return () => {
        e.listeners.delete(listener);
        if (e.listeners.size > 0) return;
        // What is on its way is still taken; a read that was only planned
        // waits for whoever looks next.
        if (e.timer !== undefined) {
          clearTimeout(e.timer);
          e.timer = undefined;
          e.stale = true;
        }
      };
    },
    reload,
    put(key, data) {
      const e = entry(key);
      overtake(e);
      set(e, { data, error: undefined, loading: false });
    },
    invalidate,
    invalidateAll() {
      for (const key of entries.keys()) invalidate(key);
    },
  };
}
