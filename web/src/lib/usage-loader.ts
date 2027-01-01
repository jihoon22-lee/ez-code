// Fetch orchestration for the usage view, free of React so it can be tested.
//
// - A query change (range, projects, grouping) aborts the request in flight
//   and shows a loading state over the previous data.
// - A background refresh is silent: it never sets `loading`, never aborts a
//   request in flight (it is skipped instead), and re-reads the session list
//   only when the summary shows the ledger changed.
// - A response that belongs to an older query is dropped.
import { ApiError } from "./api";
import type { UsageBucketUnit, UsageDimension, UsageQuery, UsageSessionRow, UsageSummary } from "./usage-api";

export interface UsageSpec {
  query: UsageQuery;
  bucket: UsageBucketUnit;
  by: UsageDimension;
  withSessions: boolean;
}

export interface UsageSnapshot {
  summary: UsageSummary | null;
  sessions: UsageSessionRow[];
  truncated: boolean;
  /** A query change is loading; the previous data is still shown. */
  loading: boolean;
  /** A background refresh is running (show at most a quiet hint). */
  refreshing: boolean;
  error: string;
  /** The Daemon predates the usage ledger (no `usage-ledger` feature). */
  unsupported: boolean;
}

export interface UsageFetchers {
  summary(q: UsageQuery, bucket: UsageBucketUnit, by: UsageDimension, signal: AbortSignal): Promise<UsageSummary>;
  sessions(q: UsageQuery, signal: AbortSignal): Promise<{ rows: UsageSessionRow[]; truncated: boolean }>;
}

export const emptySnapshot: UsageSnapshot = {
  summary: null,
  sessions: [],
  truncated: false,
  loading: true,
  refreshing: false,
  error: "",
  unsupported: false,
};

/** Of whom the rows are: their totals may be equal, and a title says little. */
const subject = (q: UsageQuery | undefined) => JSON.stringify([q?.session, q?.pair?.providerId, q?.pair?.modelId]);

function message(err: unknown): string {
  return err instanceof Error && err.message ? err.message : "사용량을 불러오지 못했습니다.";
}

/** Whether the ledger behind a summary changed (new rows or progress). */
export function ledgerChanged(a: UsageSummary | null, b: UsageSummary): boolean {
  if (!a) return true;
  return (
    a.coverage.updatedAt !== b.coverage.updatedAt ||
    a.coverage.sessionsIngested !== b.coverage.sessionsIngested ||
    a.totals.total !== b.totals.total ||
    a.totals.turns !== b.totals.turns
  );
}

export class UsageLoader {
  private snapshot: UsageSnapshot = emptySnapshot;
  private spec: UsageSpec | null = null;
  private specKey = "";
  /** Sessions were loaded for this spec key (sessions ignore bucket and grouping). */
  private sessionsKey = "";
  private generation = 0;
  private inflight: AbortController | null = null;

  constructor(
    private readonly fetchers: UsageFetchers,
    private readonly onChange: (s: UsageSnapshot) => void,
  ) {}

  get current(): UsageSnapshot {
    return this.snapshot;
  }

  private set(patch: Partial<UsageSnapshot>) {
    this.snapshot = { ...this.snapshot, ...patch };
    this.onChange(this.snapshot);
  }

  setSpec(spec: UsageSpec) {
    const key = JSON.stringify(spec);
    if (key === this.specKey) return;
    // Never show or export another session's or pair's rows while loading or after an error.
    if (subject(this.spec?.query) !== subject(spec.query)) {
      this.snapshot = emptySnapshot;
      this.sessionsKey = "";
    }
    this.spec = spec;
    this.specKey = key;
    this.inflight?.abort();
    this.inflight = null;
    void this.load(false);
  }

  /** A silent refresh; skipped while any request is in flight. */
  refresh() {
    if (!this.spec || this.inflight) return;
    void this.load(true);
  }

  /** A user-requested reload: like a refresh, but it shows the spinner. */
  reload() {
    if (!this.spec) return;
    this.inflight?.abort();
    this.inflight = null;
    this.sessionsKey = "";
    void this.load(false);
  }

  /** Stops work in flight; a later setSpec starts again (React may remount). */
  dispose() {
    this.specKey = "";
    this.generation++;
    this.inflight?.abort();
    this.inflight = null;
  }

  private async load(background: boolean) {
    const spec = this.spec;
    if (!spec) return;
    const generation = ++this.generation;
    const controller = new AbortController();
    this.inflight = controller;
    const sessionsKey = JSON.stringify([spec.query, spec.withSessions]);
    this.set(background ? { refreshing: true } : { loading: true });
    const current = () => generation === this.generation && !controller.signal.aborted;
    try {
      const summary = await this.fetchers.summary(spec.query, spec.bucket, spec.by, controller.signal);
      if (!current()) return;
      let sessions: { rows: UsageSessionRow[]; truncated: boolean } | null = null;
      if (!spec.withSessions) {
        sessions = { rows: [], truncated: false };
      } else if (this.sessionsKey !== sessionsKey || ledgerChanged(this.snapshot.summary, summary)) {
        sessions = await this.fetchers.sessions(spec.query, controller.signal);
        if (!current()) return;
      }
      this.sessionsKey = sessionsKey;
      this.set({
        summary,
        ...(sessions ? { sessions: sessions.rows, truncated: sessions.truncated } : {}),
        error: "",
        unsupported: false,
        loading: false,
        refreshing: false,
      });
    } catch (err) {
      if (!current()) return;
      // A 404 without a project filter means the route is missing (an older
      // Daemon); with a filter it can also mean "not a registered project".
      const unsupported = err instanceof ApiError && err.status === 404 && spec.query.projects.length === 0;
      this.set({ error: message(err), unsupported: unsupported || this.snapshot.unsupported, loading: false, refreshing: false });
    } finally {
      if (this.inflight === controller) this.inflight = null;
    }
  }
}
