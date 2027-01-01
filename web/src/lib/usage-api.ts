// Client for the Daemon usage ledger (feature token `usage-ledger`).
import { api } from "./api";
import type { PerformanceMetrics } from "./performance";

export interface UsageMetrics {
  input: number;
  output: number;
  reasoning: number;
  cacheRead: number;
  cacheWrite: number;
  /** input + output + reasoning + cache read + cache write */
  total: number;
  /** Sum of the costs Native reported; meaningful only when pricedTurns > 0. */
  cost: number;
  /** Assistant messages that reported tokens or a cost (model response steps). */
  turns: number;
  /** Turns that carried a non-zero cost (0 = the provider reports no price). */
  pricedTurns: number;
  /** Aggregated latency & tok/s metrics (present when timedTurns > 0 or liveTurns > 0). */
  performance?: PerformanceMetrics;
}

export interface UsageTotals extends UsageMetrics {
  sessions: number;
}

export interface UsageGroup extends UsageTotals {
  key: string;
  label: string;
}

export interface UsageBucket extends UsageTotals {
  /** Local start date of the bucket (YYYY-MM-DD). */
  key: string;
  start: number;
  groups: UsageGroup[];
}

export interface UsageCoverage {
  sessionsTotal: number;
  sessionsIngested: number;
  /** Not walked because their provider is offline (excluded, not pending). */
  sessionsOffline?: number;
  /** Not walked because Native keeps failing to serve their history (retried later). */
  sessionsUnreadable?: number;
  oldestIngested?: number;
  updatedAt?: number;
  inProgress: boolean;
}

type BaseDimension = "project" | "model" | "provider" | "workspace";
export type UsageDimension = BaseDimension | "provider_model";
export interface UsagePair {
  key: string;
  label: string;
  providerId: string;
  modelId: string;
}
export type UsageBucketUnit = "day" | "week" | "month";

export interface UsageSummary {
  range: {
    from: string;
    to: string;
    tz: string;
    bucket: UsageBucketUnit;
    by: UsageDimension;
    weekStart: "monday";
    start: number;
    end: number;
    previousFrom: string;
    previousStart: number;
  };
  totals: UsageTotals;
  previous: UsageTotals;
  buckets: UsageBucket[];
  breakdowns: Record<BaseDimension, UsageGroup[]> & { provider_model?: (UsageGroup & UsagePair)[] };
  providerModelOptions?: UsagePair[];
  coverage: UsageCoverage;
}

export interface UsageSessionRow extends UsageMetrics {
  key: string;
  title: string;
  project: string;
  projectName: string;
  workspace: string;
  provider: string;
  providerName: string;
  /** live | deleted (gone from Native) | unavailable (provider offline) */
  state: "live" | "deleted" | "unavailable";
  archived?: boolean;
  parent?: string;
  depth: number;
  models: string[];
  first?: number;
  last?: number;
  context?: { used: number; limit?: number; ratio?: number; model?: string };
  /** This session plus all its sub-agents, within the range. */
  rollup?: UsageMetrics;
  descendants?: number;
  /** Source session's key when this session is a fork (its copied history counts only there). */
  fork?: string;
}

export interface UsageQuery {
  from: string;
  to: string;
  tz: string;
  projects: string[];
  /** Only this session with its sub-agents. */
  session?: string;
  pair?: Pick<UsagePair, "providerId" | "modelId">;
}

function params(q: UsageQuery, extra: Record<string, string>): string {
  const p = new URLSearchParams({ from: q.from, to: q.to, tz: q.tz, ...extra });
  if (q.projects.length > 0) p.set("project", q.projects.join(","));
  if (q.session) p.set("session", q.session);
  if (q.pair) {
    p.set("providerId", q.pair.providerId);
    p.set("modelId", q.pair.modelId);
  }
  return p.toString();
}

export function fetchUsageSummary(q: UsageQuery, bucket: UsageBucketUnit, by: UsageDimension, signal?: AbortSignal): Promise<UsageSummary> {
  return api<UsageSummary>(`/api/usage/summary?${params(q, { bucket, by })}`, { signal });
}

const SESSION_PAGE = 500;
const SESSION_PAGES = 8;

/**
 * All session rows of the range (paged by root on the server with a keyset
 * cursor). A row seen twice across pages (its values changed between
 * requests) is kept once.
 */
export async function fetchUsageSessions(q: UsageQuery, signal?: AbortSignal): Promise<{ rows: UsageSessionRow[]; truncated: boolean }> {
  const rows: UsageSessionRow[] = [];
  const seen = new Set<string>();
  let cursor = "";
  for (let page = 0; page < SESSION_PAGES; page++) {
    const extra: Record<string, string> = { limit: String(SESSION_PAGE), sort: "last" };
    if (cursor) extra.cursor = cursor;
    const res = await api<{ rows: UsageSessionRow[]; next?: string }>(`/api/usage/sessions?${params(q, extra)}`, { signal });
    for (const row of res.rows) {
      if (seen.has(row.key)) continue;
      seen.add(row.key);
      rows.push(row);
    }
    if (!res.next) return { rows, truncated: false };
    cursor = res.next;
  }
  return { rows, truncated: true };
}

/** The top roots of a range by roll-up total (one small page). */
export async function fetchTopUsageSessions(q: UsageQuery, limit: number, signal?: AbortSignal): Promise<UsageSessionRow[]> {
  const res = await api<{ rows: UsageSessionRow[] }>(`/api/usage/sessions?${params(q, { limit: String(limit), sort: "total" })}`, { signal });
  return res.rows.filter((r) => r.depth === 0);
}

/** One session's row with its sub-agents' roll-up, or null when it has no usage in range. */
export async function fetchUsageSession(q: UsageQuery, key: string, signal?: AbortSignal): Promise<UsageSessionRow | null> {
  const res = await api<{ rows: UsageSessionRow[] }>(`/api/usage/sessions?${params(q, { session: key, limit: "1" })}`, { signal });
  return res.rows.find((r) => r.key === key) ?? null;
}
