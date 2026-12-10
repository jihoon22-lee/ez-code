// Fetch orchestration for the diagnostics screen, free of React so it can be
// tested (the usage-loader pattern).
//
// - The screen loads once when it opens, then refreshes every 5 s while the
//   page is visible, and once more when the page becomes visible again.
// - A refresh never runs beside another load; it is skipped instead.
// - A failed load keeps the last data and says what failed.
// - Closing the screen stops the load in flight and the timer. The last data
//   stays, so the screen shows it at once when opened again, and refreshes.
import { ApiError } from "./api";
import { DIAGNOSTICS_REFRESH_MS, type Diagnostics, type TelemetrySettings } from "./diagnostics";

export interface DiagnosticsSnapshot {
  data: Diagnostics | null;
  /** This browser's clock when `data` arrived (0: never). */
  receivedAt: number;
  /** A load the user is waiting for: the first one, or a retry. */
  loading: boolean;
  /** A background refresh is running (show at most a quiet hint). */
  refreshing: boolean;
  /** Why the last load failed; "" after a success. */
  error: string;
  /** The Daemon has no diagnostics route (an older Daemon after a rollback). */
  unsupported: boolean;
}

export const emptyDiagnostics: DiagnosticsSnapshot = {
  data: null,
  receivedAt: 0,
  loading: false,
  refreshing: false,
  error: "",
  unsupported: false,
};

export type DiagnosticsFetcher = (signal: AbortSignal) => Promise<Diagnostics>;

function message(err: unknown): string {
  return err instanceof Error && err.message ? err.message : "진단 정보를 불러오지 못했습니다.";
}

export class DiagnosticsLoader {
  private snapshot: DiagnosticsSnapshot = emptyDiagnostics;
  private readonly listeners = new Set<() => void>();
  private inflight: AbortController | null = null;
  private generation = 0;

  constructor(
    private readonly fetcher: DiagnosticsFetcher,
    private readonly clock: () => number = Date.now,
  ) {}

  // For useSyncExternalStore: stable functions, one snapshot object per change.
  readonly getSnapshot = (): DiagnosticsSnapshot => this.snapshot;

  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  private set(patch: Partial<DiagnosticsSnapshot>) {
    this.snapshot = { ...this.snapshot, ...patch };
    for (const listener of this.listeners) listener();
  }

  /** A background refresh; skipped while a load is in flight. */
  refresh(): Promise<void> {
    if (this.inflight) return Promise.resolve();
    return this.load(true);
  }

  /** A load the user waits for (opening the screen, 다시 시도, after saving): replaces one in flight. */
  reload(): Promise<void> {
    this.inflight?.abort();
    this.inflight = null;
    return this.load(false);
  }

  /** Stops the load in flight; its answer is dropped. The last data stays. */
  stop() {
    this.generation++;
    this.inflight?.abort();
    this.inflight = null;
    if (this.snapshot.loading || this.snapshot.refreshing) this.set({ loading: false, refreshing: false });
  }

  private async load(background: boolean): Promise<void> {
    const generation = ++this.generation;
    const controller = new AbortController();
    this.inflight = controller;
    this.set(background ? { refreshing: true } : { loading: true });
    try {
      const data = await this.fetcher(controller.signal);
      if (generation !== this.generation) return;
      this.set({ data, receivedAt: this.clock(), loading: false, refreshing: false, error: "", unsupported: false });
    } catch (err) {
      if (generation !== this.generation) return;
      this.set({
        loading: false,
        refreshing: false,
        error: message(err),
        // A 404 means the route is missing: a Daemon from before diagnostics.
        unsupported: err instanceof ApiError && err.status === 404,
      });
    } finally {
      if (this.inflight === controller) this.inflight = null;
    }
  }
}

/** What the poller needs of `document`. */
export interface VisibilitySource {
  readonly visibilityState: string;
  addEventListener(type: "visibilitychange", listener: () => void): void;
  removeEventListener(type: "visibilitychange", listener: () => void): void;
}

export interface PollTarget {
  refresh(): unknown;
  reload(): unknown;
  stop(): void;
}

/**
 * Loads now, then refreshes every `interval` ms while `doc` is visible and
 * once when it becomes visible. Returns the function that stops it all.
 */
export function pollDiagnostics(loader: PollTarget, doc: VisibilitySource, interval = DIAGNOSTICS_REFRESH_MS): () => void {
  void loader.reload();
  const tick = () => {
    if (doc.visibilityState === "visible") void loader.refresh();
  };
  const timer = setInterval(tick, interval);
  doc.addEventListener("visibilitychange", tick);
  return () => {
    clearInterval(timer);
    doc.removeEventListener("visibilitychange", tick);
    loader.stop();
  };
}

// ---------------------------------------------------------------------------
// The export settings (GET /api/telemetry)

export interface TelemetrySettingsSnapshot {
  settings: TelemetrySettings | null;
  loading: boolean;
  /** Why the last load failed; "" after a success. */
  error: string;
}

export const emptyTelemetrySettings: TelemetrySettingsSnapshot = { settings: null, loading: false, error: "" };

/**
 * The stored export settings, read when the form opens and replaced by the
 * answer to a save. Never polled: the 5-second diagnostics refresh carries
 * the status only. A load that is still out when a save answers is dropped,
 * so it cannot bring back the old settings.
 */
export class TelemetrySettingsLoader {
  private snapshot: TelemetrySettingsSnapshot = emptyTelemetrySettings;
  private readonly listeners = new Set<() => void>();
  private inflight: AbortController | null = null;
  private generation = 0;

  constructor(private readonly fetcher: (signal: AbortSignal) => Promise<TelemetrySettings>) {}

  readonly getSnapshot = (): TelemetrySettingsSnapshot => this.snapshot;

  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  private set(patch: Partial<TelemetrySettingsSnapshot>) {
    this.snapshot = { ...this.snapshot, ...patch };
    for (const listener of this.listeners) listener();
  }

  /** Reads the settings; the ones held stay on screen meanwhile. */
  async load(): Promise<void> {
    this.inflight?.abort();
    const generation = ++this.generation;
    const controller = new AbortController();
    this.inflight = controller;
    this.set({ loading: true });
    try {
      const settings = await this.fetcher(controller.signal);
      if (generation !== this.generation) return;
      this.set({ settings, loading: false, error: "" });
    } catch (err) {
      if (generation !== this.generation) return;
      this.set({ loading: false, error: err instanceof Error && err.message ? err.message : "내보내기 설정을 불러오지 못했습니다." });
    } finally {
      if (this.inflight === controller) this.inflight = null;
    }
  }

  /** The answer to a successful save is the stored settings. */
  replace(settings: TelemetrySettings) {
    this.generation++;
    this.inflight?.abort();
    this.inflight = null;
    this.set({ settings, loading: false, error: "" });
  }

  /** Forgets the settings held (a sign-out, or a test starting over). */
  clear() {
    this.stop();
    this.set({ settings: null, error: "" });
  }

  /** Stops the load in flight (the form closed); the settings held stay. */
  stop() {
    this.generation++;
    this.inflight?.abort();
    this.inflight = null;
    if (this.snapshot.loading) this.set({ loading: false });
  }
}
