export interface CoalescedTask {
  request(): void;
  dispose(): void;
}

/**
 * At most one run in flight plus one trailing run. Requests made while a run
 * is in flight never abort it; they schedule a single follow-up instead.
 */
export function createCoalescedTask(run: (signal: AbortSignal) => Promise<void>): CoalescedTask {
  let inflight: AbortController | null = null;
  let trailing = false;
  let disposed = false;
  const start = () => {
    const ac = new AbortController();
    inflight = ac;
    void run(ac.signal)
      .catch(() => undefined)
      .finally(() => {
        if (inflight !== ac) return;
        inflight = null;
        if (trailing && !disposed) {
          trailing = false;
          start();
        }
      });
  };
  return {
    request() {
      if (disposed) return;
      if (inflight) trailing = true;
      else start();
    },
    dispose() {
      disposed = true;
      trailing = false;
      inflight?.abort();
      inflight = null;
    },
  };
}

/** One call `ms` after the last request (trailing): a burst of requests runs `fn` once. */
export function createDebounce(fn: () => void, ms: number) {
  let timer: ReturnType<typeof setTimeout> | null = null;
  return {
    call() {
      if (timer !== null) clearTimeout(timer);
      timer = setTimeout(() => {
        timer = null;
        fn();
      }, ms);
    },
    cancel() {
      if (timer !== null) clearTimeout(timer);
      timer = null;
    },
  };
}

/** Leading call, then at most one trailing call per window. */
export function createThrottle(fn: () => void, ms: number) {
  let last = -Infinity;
  let timer: ReturnType<typeof setTimeout> | null = null;
  const fire = () => {
    timer = null;
    last = Date.now();
    fn();
  };
  return {
    call() {
      if (timer !== null) return;
      const wait = last + ms - Date.now();
      if (wait <= 0) fire();
      else timer = setTimeout(fire, wait);
    },
    cancel() {
      if (timer !== null) clearTimeout(timer);
      timer = null;
    },
  };
}
