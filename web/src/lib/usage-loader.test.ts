import { describe, expect, it } from "vitest";
import type { UsageQuery, UsageSessionRow, UsageSummary } from "./usage-api";
import { UsageLoader, type UsageFetchers, type UsageSnapshot, type UsageSpec } from "./usage-loader";

function summary(total: number, updatedAt = 1): UsageSummary {
  const totals = { input: total, output: 0, reasoning: 0, cacheRead: 0, cacheWrite: 0, total, cost: 0, turns: 1, pricedTurns: 0, sessions: 1 };
  return {
    range: { from: "", to: "", tz: "UTC", bucket: "day", by: "project", weekStart: "monday", start: 0, end: 0, previousFrom: "", previousStart: 0 },
    totals,
    previous: totals,
    buckets: [],
    breakdowns: { project: [], model: [], provider: [], workspace: [] },
    coverage: { sessionsTotal: 1, sessionsIngested: 1, inProgress: false, updatedAt },
  };
}

interface Pending<T> {
  resolve(v: T): void;
  reject(e: unknown): void;
  signal: AbortSignal;
  args: unknown[];
}

/** Fetchers whose promises the test settles by hand. */
function controllable() {
  const summaries: Pending<UsageSummary>[] = [];
  const sessions: Pending<{ rows: UsageSessionRow[]; truncated: boolean }>[] = [];
  const fetchers: UsageFetchers = {
    summary: (q, bucket, by, signal) =>
      new Promise((resolve, reject) => {
        summaries.push({ resolve, reject, signal, args: [q, bucket, by] });
      }),
    sessions: (q, signal) =>
      new Promise((resolve, reject) => {
        sessions.push({ resolve, reject, signal, args: [q] });
      }),
  };
  const states: UsageSnapshot[] = [];
  const loader = new UsageLoader(fetchers, (s) => states.push(s));
  return { loader, summaries, sessions, states };
}

const flush = () => new Promise((r) => setTimeout(r, 0));
const q = (from: string): UsageQuery => ({ from, to: "2026-03-31", tz: "Asia/Seoul", projects: [] });
const spec = (from: string, withSessions = true): UsageSpec => ({ query: q(from), bucket: "day", by: "project", withSessions });
const row = (key: string) => ({ key }) as UsageSessionRow;

describe("UsageLoader", () => {
  it("drops a response that arrives after the query changed", async () => {
    const { loader, summaries, sessions } = controllable();
    loader.setSpec(spec("2026-03-01"));
    loader.setSpec(spec("2026-03-15"));
    expect(summaries[0].signal.aborted).toBe(true);
    summaries[1].resolve(summary(20));
    await flush();
    sessions[0].resolve({ rows: [row("new")], truncated: false });
    // The old query's summary resolves late.
    summaries[0].resolve(summary(10));
    await flush();
    expect(loader.current.summary?.totals.total).toBe(20);
    expect(loader.current.sessions.map((r) => r.key)).toEqual(["new"]);
    expect(loader.current.loading).toBe(false);
  });

  it("refreshes silently, skips while a request is in flight, and re-reads sessions only on change", async () => {
    const { loader, summaries, sessions, states } = controllable();
    loader.setSpec(spec("2026-03-01"));
    summaries[0].resolve(summary(10));
    await flush();
    sessions[0].resolve({ rows: [row("a")], truncated: false });
    await flush();
    const before = states.length;

    loader.refresh();
    loader.refresh(); // in flight: skipped, nothing aborted
    expect(summaries).toHaveLength(2);
    expect(summaries[1].signal.aborted).toBe(false);
    expect(states.slice(before).every((s) => !s.loading)).toBe(true);
    summaries[1].resolve(summary(10)); // unchanged ledger: no session read
    await flush();
    expect(sessions).toHaveLength(1);
    expect(loader.current.refreshing).toBe(false);

    loader.refresh();
    summaries[2].resolve(summary(11, 2)); // ledger changed
    await flush();
    expect(sessions).toHaveLength(2);
    sessions[1].resolve({ rows: [row("a"), row("b")], truncated: false });
    await flush();
    expect(loader.current.sessions).toHaveLength(2);
    expect(states.slice(before).some((s) => s.loading)).toBe(false);
  });

  it("drops the rows of another session at once, and keeps them for another date", async () => {
    const { loader, summaries, sessions } = controllable();
    const of = (session: string | undefined, from = "2026-03-01"): UsageSpec => ({ ...spec(from), query: { ...q(from), session } });
    loader.setSpec(of(undefined));
    summaries[0].resolve(summary(10));
    await flush();
    sessions[0].resolve({ rows: [row("a"), row("b")], truncated: false });
    await flush();
    loader.setSpec(of(undefined, "2026-03-02"));
    expect(loader.current.sessions).toHaveLength(2);
    loader.setSpec(of("a", "2026-03-02"));
    expect(loader.current).toMatchObject({ sessions: [], summary: null, loading: true });
    // Its totals are those of all: its rows are read nevertheless.
    summaries[2].resolve(summary(10));
    await flush();
    expect(sessions.at(-1)!.args).toEqual([expect.objectContaining({ session: "a" })]);
  });

  it("does not refetch sessions when only the grouping changes", async () => {
    const { loader, summaries, sessions } = controllable();
    loader.setSpec(spec("2026-03-01"));
    summaries[0].resolve(summary(10));
    await flush();
    sessions[0].resolve({ rows: [], truncated: false });
    await flush();
    loader.setSpec({ ...spec("2026-03-01"), by: "model" });
    summaries[1].resolve(summary(10));
    await flush();
    expect(sessions).toHaveLength(1);
    expect(loader.current.loading).toBe(false);
  });

  it("keeps data on a background error and reports an old Daemon only without a project filter", async () => {
    const { ApiError } = await import("./api");
    const { loader, summaries, sessions } = controllable();
    loader.setSpec(spec("2026-03-01"));
    summaries[0].resolve(summary(10));
    await flush();
    sessions[0].resolve({ rows: [], truncated: false });
    await flush();
    loader.refresh();
    summaries[1].reject(new ApiError(500, "boom"));
    await flush();
    expect(loader.current.summary?.totals.total).toBe(10);
    expect(loader.current.error).toBe("boom");
    expect(loader.current.unsupported).toBe(false);
    loader.setSpec(spec("2026-02-01"));
    summaries[2].reject(new ApiError(404, "404 page not found"));
    await flush();
    expect(loader.current.unsupported).toBe(true);
  });
});
