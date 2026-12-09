// Client for the Daemon usage ledger (feature token `usage-ledger`).
import { api } from "./api";

export interface UsageMetrics {
  input: number;
  output: number;
  reasoning: number;
  cacheRead: number;
  cacheWrite: number;
  /** input + output + reasoning + cache read + cache write */
  total: number;
  cost: number;
  turns: number;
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
  oldestIngested?: number;
  updatedAt?: number;
  inProgress: boolean;
}

export type UsageDimension = "project" | "model" | "provider" | "workspace";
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
  breakdowns: Record<UsageDimension, UsageGroup[]>;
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
}

export interface UsageQuery {
  from: string;
  to: string;
  tz: string;
  projects: string[];
}

function params(q: UsageQuery, extra: Record<string, string>): string {
  const p = new URLSearchParams({ from: q.from, to: q.to, tz: q.tz, ...extra });
  if (q.projects.length > 0) p.set("project", q.projects.join(","));
  return p.toString();
}

export function fetchUsageSummary(q: UsageQuery, bucket: UsageBucketUnit, by: UsageDimension, signal?: AbortSignal): Promise<UsageSummary> {
  return api<UsageSummary>(`/api/usage/summary?${params(q, { bucket, by })}`, { signal });
}

const SESSION_PAGE = 500;
const SESSION_PAGES = 8;

/** All session rows of the range (paged by root on the server). */
export async function fetchUsageSessions(q: UsageQuery, signal?: AbortSignal): Promise<{ rows: UsageSessionRow[]; truncated: boolean }> {
  const rows: UsageSessionRow[] = [];
  let cursor = "";
  for (let page = 0; page < SESSION_PAGES; page++) {
    const extra: Record<string, string> = { limit: String(SESSION_PAGE), sort: "last" };
    if (cursor) extra.cursor = cursor;
    const res = await api<{ rows: UsageSessionRow[]; next?: string }>(`/api/usage/sessions?${params(q, extra)}`, { signal });
    rows.push(...res.rows);
    if (!res.next) return { rows, truncated: false };
    cursor = res.next;
  }
  return { rows, truncated: true };
}
