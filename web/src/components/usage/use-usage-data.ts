import { useCallback, useEffect, useEffectEvent, useRef, useState } from "react";
import { fetchUsageSessions, fetchUsageSummary, type UsageBucketUnit, type UsageDimension, type UsageQuery } from "../../lib/usage-api";
import { emptySnapshot, UsageLoader, type UsageSnapshot } from "../../lib/usage-loader";

export interface UsageData extends UsageSnapshot {
  reload: () => void;
}

/**
 * Loads the summary and session rows for one query (see UsageLoader). While
 * the ledger is still walking history it refreshes every 6 s, otherwise every
 * 30 s, only while the tab is visible, and once when the tab becomes visible.
 */
export function useUsageData(query: UsageQuery, bucket: UsageBucketUnit, by: UsageDimension, withSessions = true): UsageData {
  const [snapshot, setSnapshot] = useState<UsageSnapshot>(emptySnapshot);
  const loader = useRef<UsageLoader | null>(null);
  if (!loader.current) {
    loader.current = new UsageLoader({ summary: fetchUsageSummary, sessions: fetchUsageSessions }, setSnapshot);
  }
  useEffect(() => () => loader.current?.dispose(), []);

  // The query may be a new object every render: its content decides.
  const key = JSON.stringify([query, bucket, by, withSessions]);
  const applySpec = useEffectEvent(() => loader.current?.setSpec({ query, bucket, by, withSessions }));
  useEffect(() => applySpec(), [key]);

  const inProgress = snapshot.summary?.coverage.inProgress ?? false;
  useEffect(() => {
    const refresh = () => {
      if (document.visibilityState === "visible") loader.current?.refresh();
    };
    const timer = window.setInterval(refresh, inProgress ? 6000 : 30000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [inProgress]);

  const reload = useCallback(() => loader.current?.reload(), []);
  return { ...snapshot, reload };
}
