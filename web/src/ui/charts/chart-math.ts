// Pure scale, tick and stacking helpers for the hand-built SVG charts.
// Everything here is deterministic and covered by chart-math.test.ts.

/**
 * "Nice" tick values from 0 up to at least `max` (1/2/2.5/5 × 10^k steps),
 * with steps of at least `minStep` (1 for token counts).
 */
export function niceTicks(max: number, target = 4, minStep = 0): number[] {
  if (!Number.isFinite(max) || max <= 0) return [0, 1];
  const raw = Math.max(max / Math.max(1, target), minStep);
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

/** Which tick labels to print so they never collide: every n-th, n ≥ 1. */
export function labelStride(count: number, width: number, labelWidth: number): number {
  if (count <= 0 || width <= 0) return 1;
  const fit = Math.max(1, Math.floor(width / labelWidth));
  return Math.max(1, Math.ceil(count / fit));
}

/** Reserve room for today and the final tick before the regular stride.
 * Edge labels shift inward, so their bar centres alone overstate the gap. */
export function dateTicks(count: number, width: number, current: number): Set<number> {
  const ticks = new Set<number>();
  if (!count || width <= 0) return ticks;
  const stride = labelStride(count, width, 48);
  const center = (i: number) => Math.max(22, Math.min(width - 22, (i + 0.5) * width / count));
  if (current >= 0) ticks.add(current);
  const last = count - 1;
  if (current < 0 || center(last) - center(current) >= 48) ticks.add(last);
  const reserved = [...ticks];
  let previous = -Infinity;
  for (let i = 0; i < count; i += stride) {
    const x = center(i);
    if (x - previous < 48 || reserved.some((j) => Math.abs(x - center(j)) < 48)) continue;
    ticks.add(i);
    previous = x;
  }
  return ticks;
}

/**
 * Compact axis/tile number: full under 10,000 (fractions below 10 keep up to
 * two decimals, for ticks like 2.5), then 12.5K / 3.4M / 1.2B. The unit is
 * chosen after rounding, so 999,500 reads 1M, not 1000K.
 */
export function formatCompact(n: number): string {
  const v = Math.abs(n);
  const sign = n < 0 ? "-" : "";
  if (v < 10_000) {
    if (v < 10 && !Number.isInteger(v)) return sign + String(Number(v.toFixed(2)));
    return sign + Math.round(v).toLocaleString("en-US");
  }
  const units: [number, string][] = [
    [1e3, "K"],
    [1e6, "M"],
    [1e9, "B"],
  ];
  let i = 0;
  while (i < units.length - 1 && v >= units[i + 1][0]) i++;
  for (;;) {
    const [size, unit] = units[i];
    const scaled = v / size;
    const rounded = Number(scaled.toFixed(scaled >= 100 ? 0 : 1));
    if (rounded >= 1000 && i < units.length - 1) {
      i++;
      continue;
    }
    return `${sign}${rounded}${unit}`;
  }
}

/** Exact count with thousands separators. */
export function formatExact(n: number): string {
  return Math.round(n).toLocaleString("ko-KR");
}
