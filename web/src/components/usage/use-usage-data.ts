import { useCallback, useEffect, useEffectEvent, useMemo, useState } from "react";
import { fetchUsageSessions, fetchUsageSummary, type UsageBucketUnit, type UsageDimension, type UsageQuery } from "../../lib/usage-api";
import { useAppStore } from "../../store/app-store";
import { emptySnapshot, UsageLoader, type UsageSnapshot } from "../../lib/usage-loader";

export function useUsageStores() {
  // Different stores can have the same totals, timestamp and Native IDs.
  return useAppStore((s) => JSON.stringify(s.providers.map((p) => [p.id, p.storageScope ?? ""]).sort()));
}

export interface UsageData extends UsageSnapshot {
  reload: () => void;
}

/**
 * Loads the summary and session rows for one query (see UsageLoader). While
 * the ledger is still walking history it refreshes every 6 s, otherwise every
 * 30 s, only while the tab is visible, and once when the tab becomes visible.
 */
export function useUsageData(query: UsageQuery, bucket: UsageBucketUnit, by: UsageDimension, withSessions = true, active = true): UsageData {
  const owner = useUsageStores();
  const [data, setData] = useState({ owner, snapshot: emptySnapshot });
  const snapshot = data.owner === owner ? data.snapshot : emptySnapshot;
  // Keep controls and filters in place, but discard the old row cache and
  // abort its reads when even one Native store changes.
  const loader = useMemo(() => new UsageLoader(
    { summary: fetchUsageSummary, sessions: fetchUsageSessions },
    (next) => setData({ owner, snapshot: next }),
  ), [owner]);
  useEffect(() => () => loader.dispose(), [loader]);

  // The query may be a new object every render: its content decides.
  const key = JSON.stringify([query, bucket, by, withSessions]);
  const applySpec = useEffectEvent(() => loader.setSpec({ query, bucket, by, withSessions }));
  useEffect(() => {
    if (!active) return;
    applySpec();
  }, [key, loader, active]);

  const inProgress = snapshot.summary?.coverage.inProgress ?? false;
  useEffect(() => {
    if (!active) return;
    const refresh = () => {
      if (document.visibilityState === "visible") loader.refresh();
    };
    const timer = window.setInterval(refresh, inProgress ? 6000 : 30000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [inProgress, loader, active]);

  const reload = useCallback(() => loader.reload(), [loader]);
  return { ...snapshot, reload };
}
