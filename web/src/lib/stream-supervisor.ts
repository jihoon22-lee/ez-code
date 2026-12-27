// Reconnect state machine for the live event stream, free of DOM types so it
// can be tested. The caller owns the EventSource; the machine decides when to
// create one, when the current one is dead, and when panes must resync.
//
// - Every error closes the stream and owns the retry: a Gateway 502 ends a
//   native EventSource for good, and native retries reuse the original URL.
// - Retries back off exponentially (capped) with jitter. Before a new stream
//   is created, a cheap probe tells "Daemon still down" (back off again) from
//   "signed out" (stop) from "reachable" (connect).
// - "open" means the stream is open and delivering: once the Daemon has shown
//   it sends heartbeat events, a stream that stays silent past `staleMs` is
//   treated as dead.
// - After any loss, the first frame of the new stream asks for a resync so
//   panes refetch what they missed.

export type StreamStatus = "idle" | "connecting" | "open" | "reconnecting";

export interface StreamView {
  status: StreamStatus;
  /** Failed attempts since the stream was last delivering. */
  attempt: number;
  /** When the next attempt starts (ms timestamp), while reconnecting. */
  retryAt: number;
}

export type ProbeResult = "ok" | "unauthorized" | "down";

export interface SupervisorDeps {
  now(): number;
  random(): number;
  setTimer(fn: () => void, ms: number): number;
  clearTimer(id: number): void;
  /** Creates a new stream. */
  connect(): void;
  /** Closes the current stream (if any). */
  close(): void;
  probe(): Promise<ProbeResult>;
  onStatus(view: StreamView): void;
  onUnauthorized(): void;
}

export const RECONNECT_BASE_MS = 1000;
export const RECONNECT_CAP_MS = 30_000;
export const STALE_MS = 45_000;

/** Capped exponential backoff with "equal jitter": half fixed, half random. */
export function reconnectDelay(attempt: number, random: number): number {
  const ceiling = Math.min(RECONNECT_CAP_MS, RECONNECT_BASE_MS * 2 ** Math.max(0, attempt));
  return Math.round(ceiling / 2 + (ceiling / 2) * Math.min(1, Math.max(0, random)));
}

export function createStreamSupervisor(deps: SupervisorDeps) {
  let status: StreamStatus = "idle";
  let attempt = 0;
  let retryAt = 0;
  let retryTimer: number | null = null;
  let staleTimer: number | null = null;
  let lastFrameAt = -1;
  let heartbeats = false;
  let needsResync = false;
  // Invalidates an in-flight probe when the machine is restarted or stopped.
  let run = 0;

  function emit() {
    deps.onStatus({ status, attempt, retryAt });
  }

  function clearTimers() {
    if (retryTimer !== null) deps.clearTimer(retryTimer);
    if (staleTimer !== null) deps.clearTimer(staleTimer);
    retryTimer = null;
    staleTimer = null;
  }

  function watch(ms: number) {
    if (staleTimer !== null) deps.clearTimer(staleTimer);
    staleTimer = deps.setTimer(() => {
      staleTimer = null;
      if (status !== "open") return;
      const silent = deps.now() - lastFrameAt;
      if (silent >= STALE_MS) fail();
      else watch(STALE_MS - silent);
    }, ms);
  }

  function begin() {
    run++;
    clearTimers();
    heartbeats = false;
    lastFrameAt = -1;
    status = needsResync ? "reconnecting" : "connecting";
    retryAt = 0;
    deps.connect();
    emit();
  }

  /** Creates a stream now (initial connect or a new subscription). */
  function start() {
    begin();
  }

  /** The current stream reported open. */
  function opened() {
    if (status !== "connecting" && status !== "reconnecting") return;
    status = "open";
    lastFrameAt = deps.now();
    emit();
  }

  /**
   * A frame arrived on the current stream. Returns true once after a loss:
   * the caller then resyncs (after applying the frame).
   */
  function received(kind: string): boolean {
    if (status !== "open") opened();
    if (status !== "open") return false;
    lastFrameAt = deps.now();
    if (kind === "heartbeat" && !heartbeats) {
      heartbeats = true;
      watch(STALE_MS);
    }
    if (attempt !== 0) {
      attempt = 0;
      emit();
    }
    if (!needsResync) return false;
    needsResync = false;
    return true;
  }

  /** The current stream failed (error event or silence). */
  function fail() {
    // Idle, or already waiting to retry (a duplicate error report).
    if (status === "idle" || retryTimer !== null) return;
    run++;
    clearTimers();
    deps.close();
    needsResync = true;
    schedule();
  }

  function schedule() {
    status = "reconnecting";
    const delay = reconnectDelay(attempt, deps.random());
    attempt++;
    retryAt = deps.now() + delay;
    const current = run;
    retryTimer = deps.setTimer(() => {
      retryTimer = null;
      void attemptNow(current);
    }, delay);
    emit();
  }

  async function attemptNow(current: number) {
    const result = await deps.probe().catch((): ProbeResult => "down");
    if (current !== run || status !== "reconnecting") return;
    if (result === "unauthorized") {
      stop();
      deps.onUnauthorized();
      return;
    }
    if (result === "down") {
      schedule();
      return;
    }
    begin();
  }

  /** Skips the remaining backoff (user action). */
  function retryNow() {
    if (status !== "reconnecting" || retryTimer === null) return;
    deps.clearTimer(retryTimer);
    retryTimer = null;
    retryAt = deps.now();
    emit();
    void attemptNow(run);
  }

  /** Closes everything; the next start() is a fresh first connect. */
  function stop() {
    run++;
    clearTimers();
    deps.close();
    status = "idle";
    attempt = 0;
    retryAt = 0;
    needsResync = false;
    emit();
  }

  /**
   * Called on mobile network handoff (`online`, `navigator.connection` change)
   * or tab wake (`visibilitychange`): skips remaining reconnect backoff, or
   * probes a half-open stream that has been quiet for at least `quietMs`.
   */
  function nudge(quietMs = 4_000) {
    if (status === "reconnecting") {
      retryNow();
      return;
    }
    if (status !== "open" || lastFrameAt < 0) return;
    if (deps.now() - lastFrameAt < quietMs) return;
    const current = run;
    void deps.probe()
      .catch((): ProbeResult => "down")
      .then((result) => {
        if (current !== run || status !== "open") return;
        if (result === "unauthorized") {
          stop();
          deps.onUnauthorized();
        } else if (result === "down") {
          fail();
        } else {
          // Network route changed while the old EventSource socket may be half-open.
          needsResync = true;
          begin();
        }
      });
  }

  return {
    start,
    opened,
    received,
    fail,
    retryNow,
    nudge,
    stop,
    get status() {
      return status;
    },
  };
}
