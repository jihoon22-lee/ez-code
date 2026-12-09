// Pure scale, tick and stacking helpers for the hand-built SVG charts.
// Everything here is deterministic and covered by chart-math.test.ts.

/** "Nice" tick values from 0 up to at least `max` (1/2/2.5/5 × 10^k steps). */
export function niceTicks(max: number, target = 4): number[] {
  if (!Number.isFinite(max) || max <= 0) return [0, 1];
  const raw = max / Math.max(1, target);
  const magnitude = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * magnitude).find((s) => s >= raw) ?? 10 * magnitude;
  const ticks: number[] = [];
  const count = Math.ceil(max / step - 1e-9);
  for (let i = 0; i <= count; i++) ticks.push(roundTo(i * step, step));
  return ticks;
}

function roundTo(value: number, step: number): number {
  const decimals = Math.max(0, -Math.floor(Math.log10(step)) + 1);
  return Number(value.toFixed(decimals));
}

/** Maps [0, domainMax] onto [rangeStart, rangeEnd] (rangeEnd may be < start for y). */
export function linearScale(domainMax: number, rangeStart: number, rangeEnd: number): (v: number) => number {
  const span = domainMax > 0 ? domainMax : 1;
  return (v) => rangeStart + ((rangeEnd - rangeStart) * Math.max(0, v)) / span;
}

export interface Band {
  /** Left edge of the bar within its slot. */
  x: number;
  /** Slot start; the slot spans `step` and is the hover/hit target. */
  slot: number;
  width: number;
}

/**
 * Evenly spaced bands across `width`. Bars are capped at `maxBar` px (the
 * leftover stays air) and at least 2px wide; the hit slot always spans the
 * full step.
 */
export function bandLayout(count: number, width: number, maxBar = 24, gap = 2): { step: number; bands: Band[] } {
  if (count <= 0 || width <= 0) return { step: 0, bands: [] };
  const step = width / count;
  const barWidth = Math.max(2, Math.min(maxBar, step * 0.68, step - gap));
  const bands: Band[] = [];
  for (let i = 0; i < count; i++) {
    const slot = i * step;
    bands.push({ slot, x: slot + (step - barWidth) / 2, width: barWidth });
  }
  return { step, bands };
}

export interface StackSegment {
  key: string;
  value: number;
  y0: number;
  y1: number;
}

/**
 * Stacks values per bucket in the given series order (first = bottom).
 * Missing and non-positive values contribute nothing.
 */
export function stackBuckets(buckets: Record<string, number>[], order: string[]): { segments: StackSegment[][]; max: number } {
  let max = 0;
  const segments = buckets.map((values) => {
    let y = 0;
    const out: StackSegment[] = [];
    for (const key of order) {
      const v = values[key] ?? 0;
      if (!(v > 0)) continue;
      out.push({ key, value: v, y0: y, y1: y + v });
      y += v;
    }
    max = Math.max(max, y);
    return out;
  });
  return { segments, max };
}

export type BucketUnit = "day" | "week" | "month";

/** ISO date (YYYY-MM-DD) of a local calendar date. */
export function isoDate(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

export function parseIsoDate(value: string): Date {
  const [y, m, d] = value.split("-").map(Number);
  return new Date(y, (m ?? 1) - 1, d ?? 1);
}

/** Start of the bucket containing a date: the day, its Monday, or the 1st. */
export function bucketStartOf(date: Date, unit: BucketUnit): Date {
  const d = new Date(date.getFullYear(), date.getMonth(), date.getDate());
  if (unit === "week") d.setDate(d.getDate() - ((d.getDay() + 6) % 7));
  if (unit === "month") d.setDate(1);
  return d;
}

/** Every bucket key from `from` to `to` (inclusive dates), in order. */
export function enumerateBuckets(from: string, to: string, unit: BucketUnit): string[] {
  const end = parseIsoDate(to);
  const keys: string[] = [];
  for (let d = bucketStartOf(parseIsoDate(from), unit); d <= end && keys.length < 800; ) {
    keys.push(isoDate(d));
    if (unit === "day") d.setDate(d.getDate() + 1);
    else if (unit === "week") d.setDate(d.getDate() + 7);
    else d.setMonth(d.getMonth() + 1);
  }
  return keys;
}

/** Ensures one entry per bucket key, in key order; absent buckets get `empty(key)`. */
export function fillBuckets<T extends { key: string }>(keys: string[], rows: T[], empty: (key: string) => T): T[] {
  const byKey = new Map(rows.map((r) => [r.key, r]));
  return keys.map((k) => byKey.get(k) ?? empty(k));
}

/** Which tick labels to print so they never collide: every n-th, n ≥ 1. */
export function labelStride(count: number, width: number, labelWidth: number): number {
  if (count <= 0 || width <= 0) return 1;
  const fit = Math.max(1, Math.floor(width / labelWidth));
  return Math.max(1, Math.ceil(count / fit));
}

/** Compact axis/tile number: full under 10,000, then 12.5K / 3.4M / 1.2B. */
export function formatCompact(n: number): string {
  const v = Math.abs(n);
  const sign = n < 0 ? "-" : "";
  if (v < 10_000) return sign + Math.round(v).toLocaleString("en-US");
  const units: [number, string][] = [
    [1e9, "B"],
    [1e6, "M"],
    [1e3, "K"],
  ];
  for (const [size, unit] of units) {
    if (v >= size) {
      const scaled = v / size;
      const digits = scaled >= 100 ? 0 : 1;
      return `${sign}${Number(scaled.toFixed(digits))}${unit}`;
    }
  }
  return sign + String(v);
}

/** Exact count with thousands separators. */
export function formatExact(n: number): string {
  return Math.round(n).toLocaleString("ko-KR");
}
