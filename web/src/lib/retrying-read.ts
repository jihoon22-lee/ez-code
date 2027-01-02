// A read that is tried again by itself when it fails.
//
// Lists the page reads on an event (the attention list, a session's surfaces
// and plan) had no second try: when the one request failed, what was on
// screen stayed as it was until some later event asked again, with nothing
// to say that it was old. The stream can be healthy while one request fails.

import { ApiError } from "./api";

/**
 * A failure another try can get past: no answer at all, or the server's own
 * failure. A refusal (4xx: the session is gone, the page is signed out) is an
 * answer, and asking again gets the same one.
 */
export function transient(err: unknown): boolean {
  return !(err instanceof ApiError) || err.status === 0 || err.status >= 500;
}

/** The waits before each new try; after the last one it is left to the next caller. */
export const READ_RETRY_MS: readonly number[] = [2_000, 5_000, 15_000];

export interface RetryingRead {
  /** Reads now. A failure plans the next try; it is not thrown. */
  run(): Promise<void>;
  /**
   * For the effect of what shows the answer: a failure is tried again until
   * the returned function is called. From then on nothing planned runs and no
   * failure plans anything, also not that of a read which something ending
   * late begins (the answer to what was sent before the screen was left). The
   * same effect may start it again, as React's strict mode does on mount.
   */
  start(): () => void;
}

export function retryingRead(
  read: () => Promise<void>,
  options: {
    waits?: readonly number[];
    /** False when this failure, or the page's state now, makes another try pointless. */
    again?: (err: unknown) => boolean;
  } = {},
): RetryingRead {
  const waits = options.waits ?? READ_RETRY_MS;
  let latest = 0;
  let failures = 0;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let ended = false;

  function unplan() {
    if (timer !== null) clearTimeout(timer);
    timer = null;
  }

  async function run() {
    const mine = ++latest;
    unplan();
    try {
      await read();
      if (mine === latest) failures = 0;
    } catch (err) {
      // A later read is out: that one decides. Or nobody shows the answer any more.
      if (mine !== latest || ended) return;
      if (options.again && !options.again(err)) return;
      const wait = waits[failures];
      if (wait === undefined) return;
      failures += 1;
      timer = setTimeout(() => {
        timer = null;
        if (options.again && !options.again(undefined)) return;
        void run();
      }, wait);
    }
  }

  return {
    run,
    start() {
      ended = false;
      return () => {
        ended = true;
        latest += 1;
        failures = 0;
        unplan();
      };
    },
  };
}
