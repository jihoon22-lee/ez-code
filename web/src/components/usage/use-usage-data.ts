import { useCallback, useEffect, useState } from "react";
import { ApiError } from "../../lib/api";
import {
  fetchUsageSessions,
  fetchUsageSummary,
  type UsageBucketUnit,
  type UsageDimension,
  type UsageQuery,
  type UsageSessionRow,
  type UsageSummary,
} from "../../lib/usage-api";

export interface UsageData {
  summary: UsageSummary | null;
  sessions: UsageSessionRow[];
  truncated: boolean;
  loading: boolean;
  error: string;
  /** The Daemon predates the usage ledger (no `usage-ledger` feature). */
  unsupported: boolean;
  reload: () => void;
}

function message(err: unknown): string {
  return err instanceof Error && err.message ? err.message : "사용량을 불러오지 못했습니다.";
}

/**
 * Loads the summary and session rows for one query. A refetch keeps the
 * previous data on screen (the view dims it) instead of flashing a skeleton.
 * While the ledger is still walking history it re-polls quietly.
 */
export function useUsageData(query: UsageQuery, bucket: UsageBucketUnit, by: UsageDimension, withSessions = true): UsageData {
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [sessions, setSessions] = useState<UsageSessionRow[]>([]);
  const [truncated, setTruncated] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [unsupported, setUnsupported] = useState(false);
  const [tick, setTick] = useState(0);
  const key = JSON.stringify([query, bucket, by, withSessions]);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    Promise.all([
      fetchUsageSummary(query, bucket, by, controller.signal),
      withSessions ? fetchUsageSessions(query, controller.signal) : Promise.resolve({ rows: [] as UsageSessionRow[], truncated: false }),
    ])
      .then(([s, rows]) => {
        if (controller.signal.aborted) return;
        setSummary(s);
        setSessions(rows.rows);
        setTruncated(rows.truncated);
        setError("");
        setUnsupported(false);
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        if (err instanceof ApiError && err.status === 404 && !query.projects.length) {
          setUnsupported(true);
        }
        setError(message(err));
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
    // `key` stands for query, bucket, by and withSessions.
  }, [key, tick]);

  const inProgress = summary?.coverage.inProgress ?? false;
  useEffect(() => {
    const delay = inProgress ? 6000 : 30000;
    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") setTick((t) => t + 1);
    }, delay);
    return () => window.clearInterval(timer);
  }, [inProgress, key]);

  const reload = useCallback(() => setTick((t) => t + 1), []);
  return { summary, sessions, truncated, loading, error, unsupported, reload };
}
