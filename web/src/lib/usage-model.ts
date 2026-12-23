// Pure view logic for the usage insights view: ranges, metrics, series
// colours, KPI changes, the session table tree, sorting, filtering and CSV.

import { bucketStartOf, isoDate, parseIsoDate, type BucketUnit } from "../ui/charts/chart-math";
import { preferredTokPerSec } from "./performance";
import { buildSessionForest, matchWithAncestors, type SessionForest } from "./session-forest";
import type { Session } from "./types";
import type { UsageDimension, UsageMetrics, UsageSessionRow, UsageSummary } from "./usage-api";

export type RangePreset = "today" | "7d" | "30d" | "90d" | "custom";
export type UsageMetric = "total" | "input" | "output" | "cache" | "cost";

export const RANGE_PRESETS: { id: Exclude<RangePreset, "custom">; label: string; days: number }[] = [
  { id: "today", label: "오늘", days: 1 },
  { id: "7d", label: "7일", days: 7 },
  { id: "30d", label: "30일", days: 30 },
  { id: "90d", label: "90일", days: 90 },
];

/** Inclusive local dates for a preset ending today. */
export function presetRange(preset: Exclude<RangePreset, "custom">, now: Date): { from: string; to: string } {
  const days = RANGE_PRESETS.find((p) => p.id === preset)?.days ?? 7;
  const to = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const from = new Date(to);
  from.setDate(from.getDate() - (days - 1));
  return { from: isoDate(from), to: isoDate(to) };
}

export function daysBetween(from: string, to: string): number {
  const a = parseIsoDate(from);
  const b = parseIsoDate(to);
  return Math.round((b.getTime() - a.getTime()) / 86_400_000) + 1;
}

/** Day bars up to ~3 months, weeks up to ~13 months, then months. */
export function autoBucket(from: string, to: string): BucketUnit {
  const n = daysBetween(from, to);
  if (n <= 92) return "day";
  if (n <= 400) return "week";
  return "month";
}

/** The browser's IANA zone, or its UTC offset in minutes when unknown. */
export function browserZone(): string {
  try {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (zone && zone !== "Etc/Unknown") return zone;
  } catch {
    /* fall through */
  }
  return String(-new Date().getTimezoneOffset());
}

export function metricValue(m: UsageMetrics, metric: UsageMetric): number {
  switch (metric) {
    case "input":
      return m.input;
    case "output":
      return m.output;
    case "cache":
      return m.cacheRead + m.cacheWrite;
    case "cost":
      return m.cost;
    default:
      return m.total;
  }
}

export const METRIC_LABEL: Record<UsageMetric, string> = {
  total: "전체 토큰",
  input: "입력 토큰",
  output: "출력 토큰",
  cache: "캐시 토큰",
  cost: "비용",
};

/** Share of prompt tokens served from cache: cache read ÷ (input + cache read). */
export function cacheHitRate(m: UsageMetrics): number | null {
  const denominator = m.input + m.cacheRead;
  return denominator > 0 ? m.cacheRead / denominator : null;
}

export function perTurn(m: UsageMetrics): number | null {
  return m.turns > 0 ? m.total / m.turns : null;
}

/**
 * The previous equal period is only comparable when the ledger reaches back
 * to its start; otherwise "change" would compare against missing data.
 */
export function previousComparable(summary: UsageSummary): boolean {
  const oldest = summary.coverage.oldestIngested;
  return oldest !== undefined && oldest > 0 && oldest <= summary.range.previousStart && summary.previous.turns > 0;
}

/** Relative change, or null when there is nothing honest to compare with. */
export function change(current: number | null, previous: number | null, comparable: boolean): number | null {
  if (!comparable || current === null || previous === null || previous === 0) return null;
  return (current - previous) / previous;
}

export const MAX_SERIES = 7;
export const OTHER_KEY = "__other__";

export interface SeriesPlan {
  /** Bottom-to-top stacking order: largest first, "기타" last. */
  series: { key: string; label: string; slot: number; total: number }[];
  /** Per bucket: series key → metric value (folded keys summed into OTHER_KEY). */
  values: Record<string, number>[];
}

/**
 * Chooses chart series for the stacked bars. The largest MAX_SERIES keys
 * stay; the rest fold into "기타". Colour slots follow the entity: their
 * position in `stableOrder` (all keys the user could see, unaffected by
 * legend toggles), so filtering never repaints survivors.
 */
export function seriesPlan(summary: UsageSummary, metric: UsageMetric, stableOrder: string[]): SeriesPlan {
  const totals = new Map<string, { label: string; total: number }>();
  for (const bucket of summary.buckets) {
    for (const g of bucket.groups) {
      const entry = totals.get(g.key) ?? { label: g.label, total: 0 };
      entry.total += metricValue(g, metric);
      totals.set(g.key, entry);
    }
  }
  const ranked = [...totals.entries()].filter(([, v]) => v.total > 0).sort((a, b) => b[1].total - a[1].total || a[0].localeCompare(b[0]));
  const keep = ranked.length > MAX_SERIES + 1 ? ranked.slice(0, MAX_SERIES) : ranked;
  const kept = new Set(keep.map(([k]) => k));
  const order = stableOrder.length > 0 ? stableOrder : [...totals.keys()].sort();
  const position = (key: string) => {
    const i = order.indexOf(key);
    return i < 0 ? order.length + [...kept].sort().indexOf(key) : i;
  };
  // Stable slots: rank of the entity in the stable order among kept keys,
  // or its absolute position when the whole order fits the palette.
  const byStable = [...kept].sort((a, b) => position(a) - position(b));
  const slotOf = (key: string) => (order.length <= MAX_SERIES + 1 && order.includes(key) ? order.indexOf(key) : byStable.indexOf(key)) % (MAX_SERIES + 1);
  const series = keep.map(([key, v]) => ({ key, label: v.label, slot: slotOf(key), total: v.total }));
  const folded = ranked.filter(([k]) => !kept.has(k));
  if (folded.length > 0) {
    series.push({ key: OTHER_KEY, label: `기타 ${folded.length}개`, slot: -1, total: folded.reduce((s, [, v]) => s + v.total, 0) });
  }
  const values = summary.buckets.map((bucket) => {
    const out: Record<string, number> = {};
    for (const g of bucket.groups) {
      const key = kept.has(g.key) ? g.key : OTHER_KEY;
      out[key] = (out[key] ?? 0) + metricValue(g, metric);
    }
    return out;
  });
  return { series, values };
}

/** Stable colour order per dimension. */
export function stableOrderFor(dimension: UsageDimension, summary: UsageSummary, projectOrder: string[]): string[] {
  if (dimension === "project") return projectOrder;
  return (summary.breakdowns[dimension] ?? []).map((g) => g.key).sort();
}

/** Cost is shown only when the provider reported a price for some turn. */
export function hasCost(summary: UsageSummary | null): boolean {
  return Boolean(summary && ((summary.totals.pricedTurns ?? 0) > 0 || (summary.previous.pricedTurns ?? 0) > 0));
}

/** Some turns in range carried no price, so the cost total covers only part. */
export function costPartial(m: UsageMetrics): boolean {
  return (m.pricedTurns ?? 0) > 0 && (m.pricedTurns ?? 0) < m.turns;
}

/**
 * One model naming rule for the table, legend and breakdowns: the provider
 * prefix is dropped ("anthropic/claude-sonnet-4-5" → "claude-sonnet-4-5").
 */
export function modelLabel(id: string): string {
  return id.includes("/") ? id.slice(id.indexOf("/") + 1) : id;
}

/**
 * Shortens a model name from the middle so the distinguishing tail (version,
 * date) stays: "claude-3-7-sonnet-20250219" → "claude-3-7…20250219".
 */
export function shortModel(id: string, max = 20): string {
  const name = modelLabel(id);
  if (name.length <= max) return name;
  const tail = Math.ceil((max - 1) / 2);
  const head = max - 1 - tail;
  return `${name.slice(0, head)}…${name.slice(name.length - tail)}`;
}

// ── Session table ──────────────────────────────────────────────────────────

export type SortKey =
  | "title"
  | "project"
  | "model"
  | "turns"
  | "input"
  | "output"
  | "reasoning"
  | "cacheRead"
  | "cacheWrite"
  /** cache read + cache write (the merged column of the compact table) */
  | "cache"
  | "total"
  | "cost"
  | "ttft"
  | "tokPerSec"
  | "context"
  | "last";

export interface SortState {
  key: SortKey;
  desc: boolean;
}

/** Roots sort by their roll-up so a parent ranks with its sub-agents. */
export function sortValue(row: UsageSessionRow, key: SortKey, rollup: boolean): number | string {
  const m = rollup && row.rollup ? row.rollup : row;
  switch (key) {
    case "title":
      return row.title.toLocaleLowerCase();
    case "project":
      return row.projectName.toLocaleLowerCase();
    case "model":
      return (row.models[0] ?? "").toLocaleLowerCase();
    case "context":
      return row.context?.limit && row.context.ratio !== undefined ? row.context.ratio : Number.NaN;
    case "ttft":
      return m.performance?.avgTtftMs !== undefined ? m.performance.avgTtftMs : Number.NaN;
    case "tokPerSec": {
      const tps = preferredTokPerSec(m.performance);
      return tps ? tps.value : Number.NaN;
    }
    case "last":
      return row.last ?? 0;
    case "cache":
      return m.cacheRead + m.cacheWrite;
    default:
      return m[key];
  }
}

export function compareRows(sort: SortState, rollup: boolean) {
  return (a: UsageSessionRow, b: UsageSessionRow): number => {
    const va = sortValue(a, sort.key, rollup);
    const vb = sortValue(b, sort.key, rollup);
    // Rows without a value (context with an unknown limit) go last either way.
    const missingA = typeof va === "number" && Number.isNaN(va);
    const missingB = typeof vb === "number" && Number.isNaN(vb);
    if (missingA !== missingB) return missingA ? 1 : -1;
    if (missingA && missingB) return a.key.localeCompare(b.key);
    let n = typeof va === "string" && typeof vb === "string" ? va.localeCompare(vb, "ko") : (va as number) - (vb as number);
    if (sort.desc) n = -n;
    return n || a.key.localeCompare(b.key);
  };
}

function asSession(row: UsageSessionRow): Session {
  const parentNative = row.parent ? row.parent.slice(row.parent.indexOf("~") + 1) : undefined;
  return {
    key: row.key,
    native: row.key.slice(row.key.indexOf("~") + 1),
    provider: row.provider,
    project: row.project,
    workspace: row.workspace,
    title: row.title,
    agent: "",
    status: "idle",
    updated: row.last ?? 0,
    archived: row.archived,
    parentNative,
    attention: { known: true, permissions: 0, questions: 0 },
  };
}

/** Sub-agent structure of the table, built by the same forest as the sidebar. */
export function usageForest(rows: UsageSessionRow[]): SessionForest {
  return buildSessionForest(rows.map(asSession));
}

export function matchesQuery(row: UsageSessionRow, query: string): boolean {
  const words = query.toLocaleLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return true;
  const text = [row.title, row.projectName, row.providerName, row.key, ...row.models].join(" ").toLocaleLowerCase();
  return words.every((w) => text.includes(w));
}

export interface TableLine {
  row: UsageSessionRow;
  depth: number;
  /** Number of direct sub-agents shown under this row. */
  childCount: number;
  expanded: boolean;
}

/**
 * Flattens the forest for display: sorted roots, then (when expanded, or
 * when a filter matched a descendant) their sorted sub-agents.
 */
export function tableLines(rows: UsageSessionRow[], sort: SortState, query: string, expanded: Set<string>): TableLine[] {
  const byKey = new Map(rows.map((r) => [r.key, r]));
  const forest = usageForest(rows);
  const filter = query.trim();
  const { visible, expand } = filter ? matchWithAncestors(forest, (s) => matchesQuery(byKey.get(s.key)!, filter)) : { visible: null, expand: new Set<string>() };
  const lines: TableLine[] = [];
  const childrenOf = (key: string) =>
    (forest.children.get(key) ?? [])
      .map((s) => byKey.get(s.key)!)
      .filter((r) => !visible || visible.has(r.key))
      .sort(compareRows(sort, true));
  const walk = (row: UsageSessionRow, depth: number) => {
    const kids = childrenOf(row.key);
    const open = kids.length > 0 && (expanded.has(row.key) || expand.has(row.key));
    lines.push({ row, depth, childCount: kids.length, expanded: open });
    if (open) for (const k of kids) walk(k, depth + 1);
  };
  const roots = forest.roots
    .map((s) => byKey.get(s.key)!)
    .filter((r) => !visible || visible.has(r.key))
    .sort(compareRows(sort, true));
  for (const r of roots) walk(r, 0);
  return lines;
}

const CSV_COLUMNS: { header: string; value: (r: UsageSessionRow) => string | number }[] = [
  { header: "세션", value: (r) => r.title },
  { header: "세션 키", value: (r) => r.key },
  { header: "상위 세션 키", value: (r) => r.parent ?? "" },
  { header: "상태", value: (r) => (r.state === "deleted" ? "삭제됨" : r.state === "unavailable" ? "오프라인" : r.archived ? "보관됨" : "") },
  { header: "프로젝트", value: (r) => r.projectName },
  { header: "Provider", value: (r) => r.providerName },
  { header: "모델", value: (r) => r.models.join(" ") },
  { header: "턴", value: (r) => r.turns },
  { header: "입력", value: (r) => r.input },
  { header: "출력", value: (r) => r.output },
  { header: "추론", value: (r) => r.reasoning },
  { header: "캐시 읽기", value: (r) => r.cacheRead },
  { header: "캐시 쓰기", value: (r) => r.cacheWrite },
  { header: "합계", value: (r) => r.total },
  // Empty when the provider reported no price (not the same as $0).
  { header: "비용(USD)", value: (r) => ((r.pricedTurns ?? 0) > 0 ? r.cost : "") },
  { header: "가격 보고 턴", value: (r) => r.pricedTurns ?? 0 },
  { header: "컨텍스트 토큰(마지막 턴)", value: (r) => r.context?.used ?? "" },
  { header: "컨텍스트 한도", value: (r) => r.context?.limit ?? "" },
  { header: "컨텍스트 사용률", value: (r) => (r.context?.limit && r.context.ratio !== undefined ? r.context.ratio.toFixed(4) : "") },
  { header: "평균 TTFT(ms)", value: (r) => (r.performance?.avgTtftMs !== undefined ? Math.round(r.performance.avgTtftMs) : "") },
  { header: "순수 생성 속도(tok/s)", value: (r) => (r.performance?.genTokPerSec !== undefined ? r.performance.genTokPerSec : "") },
  { header: "추정 속도(tok/s)", value: (r) => (r.performance?.estTokPerSec !== undefined ? r.performance.estTokPerSec : "") },
  { header: "첫 활동", value: (r) => (r.first ? new Date(r.first).toISOString() : "") },
  { header: "최근 활동", value: (r) => (r.last ? new Date(r.last).toISOString() : "") },
];

function csvCell(value: string | number): string {
  let text = String(value);
  // Spreadsheet formula injection guard for text cells.
  if (typeof value === "string" && /^[=+\-@\t\r]/.test(text)) text = `'${text}`;
  return /[",\n\r]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text;
}

/**
 * CSV of the given rows in the given order (each session's own usage;
 * sub-agents are their own rows). Numbers are exact, text is never shortened,
 * text cells that a spreadsheet would run as a formula get a leading quote.
 */
export function toCSV(rows: UsageSessionRow[]): string {
  const lines = [CSV_COLUMNS.map((c) => csvCell(c.header)).join(",")];
  for (const r of rows) lines.push(CSV_COLUMNS.map((c) => csvCell(c.value(r))).join(","));
  return "﻿" + lines.join("\r\n") + "\r\n";
}

// ── Formatting ─────────────────────────────────────────────────────────────

export function formatPercent(ratio: number | null | undefined, digits = 0): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio)) return "—";
  return `${(ratio * 100).toFixed(digits)}%`;
}

export function formatCost(usd: number): string {
  if (usd <= 0) return "$0";
  if (usd < 0.01) return `$${usd.toFixed(4)}`;
  return `$${usd.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

/** Bucket label for axes and tooltips, in Korean locale. */
export function bucketLabel(key: string, unit: BucketUnit, long = false): string {
  const d = parseIsoDate(key);
  if (unit === "month") return d.toLocaleDateString("ko-KR", long ? { year: "numeric", month: "long" } : { month: "short" });
  const base = d.toLocaleDateString("ko-KR", long ? { year: "numeric", month: "long", day: "numeric", weekday: "short" } : { month: "numeric", day: "numeric" });
  if (unit === "week" && long) {
    const end = new Date(d);
    end.setDate(end.getDate() + 6);
    return `${base} – ${end.toLocaleDateString("ko-KR", { month: "long", day: "numeric" })} 주`;
  }
  return base;
}

/** Today's bucket key in local time (used to mark the current bar). */
export function currentBucket(unit: BucketUnit, now: Date): string {
  return isoDate(bucketStartOf(now, unit));
}
