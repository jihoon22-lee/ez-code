import { useCallback, useEffect, useRef, useState } from "react";

interface State<T> {
  key: string;
  data?: T;
  error?: unknown;
  loading: boolean;
}

export interface Read<T> extends Omit<State<T>, "key"> {
  again: () => void;
}

/**
 * What `read` answers for `key`, asked again when `revision` changes. An
 * answer for another key never shows, in whatever order they arrive. While a
 * newer one is on its way, or when it failed, the last one of the same key
 * stays, and the same answer again is the same object. An empty key reads
 * nothing.
 */
export function useRead<T>(key: string, revision: unknown, read: (signal: AbortSignal) => Promise<T>): Read<T> {
  const [state, setState] = useState<State<T>>({ key: "", loading: false });
  const [times, setTimes] = useState(0);
  const latest = useRef(read);
  useEffect(() => {
    latest.current = read;
  });
  useEffect(() => {
    if (!key) return;
    const ac = new AbortController();
    const arrive = (next: (last: T | undefined) => Partial<State<T>>) => {
      if (ac.signal.aborted) return;
      setState((s) => {
        const last = s.key === key ? s.data : undefined;
        return { key, data: last, loading: false, ...next(last) };
      });
    };
    arrive(() => ({ loading: true }));
    latest.current(ac.signal).then(
      (data) => arrive((last) => (last !== undefined && JSON.stringify(last) === JSON.stringify(data) ? {} : { data })),
      (error: unknown) => arrive(() => ({ error })),
    );
    return () => ac.abort();
  }, [key, revision, times]);
  const again = useCallback(() => setTimes((n) => n + 1), []);
  // Before the effect ran, the state is still about the key before.
  return state.key === key ? { ...state, again } : { loading: key !== "", again };
}
