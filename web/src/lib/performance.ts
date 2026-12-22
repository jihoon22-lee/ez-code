// Pure performance & latency calculations and formatters shared by ChatPane,
// MessageTurn, UsageView and UsageSessionTable.

import type { Message } from "./types";

export interface PerformanceMetrics {
  liveTurns?: number;
  timedTurns?: number;
  avgTtftMs?: number;
  p50TtftMs?: number;
  avgTtfaMs?: number;
  genTokPerSec?: number;
  estTokPerSec?: number;
  totalDurationMs?: number;
  toolDurationMs?: number;
  modelDurationMs?: number;
}

type MetricSource = "live" | "estimated";

export interface TurnPerformance {
  /** Compatibility for callers showing just one badge. Rate takes precedence. */
  source: MetricSource;
  ttftSource?: MetricSource;
  ttfaSource?: MetricSource;
  tokPerSecSource?: MetricSource;
  ttftMs?: number;
  ttfaMs?: number;
  durationMs: number;
  waitMs: number;
  toolMs: number;
  modelMs: number;
  genMs: number;
  genTokens: number;
  tokPerSec?: number;
  stepCount: number;
  liveStepCount: number;
}

export interface LiveStreamTiming {
  startedAt?: number;
  firstTokenAt?: number;
  firstTextAt?: number;
  chars: number;
}

const MIN_GEN_MS = 50;

function startOf(m: Message) {
  if (m.created !== undefined && Number.isFinite(m.created)) return m.created;
  const t = m.timing;
  const end = t?.completed ?? m.completed;
  if (t?.durationMs && t.durationMs > 0 && end !== undefined) return end - t.durationMs;
  if (t?.firstTokenAt !== undefined && t.ttftMs !== undefined) return t.firstTokenAt - t.ttftMs;
  return undefined;
}

// Native durations are per step. Use absolute timestamps across tool gaps
// and mark a sum of earlier durations as an estimate when clocks are missing.
function latency(first: Message, step: Message, elapsed: number, relative?: number, absolute?: number) {
  const start = startOf(first);
  const here = startOf(step);
  const at = absolute ?? (here !== undefined && relative !== undefined ? here + relative : undefined);
  if (start !== undefined && at !== undefined && Number.isFinite(at - start) && at >= start) {
    return { ms: at - start, source: "live" as const };
  }
  if (relative === undefined || !Number.isFinite(relative) || relative < 0) return undefined;
  if (first === step) return { ms: relative, source: "live" as const };
  if (elapsed > 0) return { ms: elapsed + relative, source: "estimated" as const };
  return undefined;
}

/**
 * Summarizes latency and generation throughput across all assistant steps in
 * a grouped turn. Live steps exclude TTFT wait and tool execution from tok/s;
 * historical steps without live TTFT fall back to model-time estimated tok/s.
 */
export function summarizeTurnPerformance(messages: readonly Message[]): TurnPerformance | null {
  let durationMs = 0;
  let toolMs = 0;
  let modelMs = 0;
  let waitMs = 0;
  let liveGenMs = 0;
  let liveGenTokens = 0;
  let estModelMs = 0;
  let estGenTokens = 0;
  let totalGenTokens = 0;
  let stepCount = 0;
  let liveStepCount = 0;
  let first: Message | undefined;
  let firstTtft: ReturnType<typeof latency>;
  let firstTtfa: ReturnType<typeof latency>;

  for (const m of messages) {
    if (m.role !== "assistant") continue;
    first ??= m;
    if (!m.timing) continue;
    const t = m.timing;
    const elapsed = durationMs;
    const d = Number.isFinite(t.durationMs) ? t.durationMs ?? 0 : 0;
    const isLive = t.source === "live" && t.ttftMs !== undefined && t.ttftMs >= 0 && Number.isFinite(t.ttftMs);
    if (d <= 0 && !isLive) continue;
    stepCount++;
    const genTokens = (m.usage?.output ?? 0) + (m.usage?.reasoning ?? 0);
    totalGenTokens += genTokens;

    if (d > 0) {
      const stepTool = Math.min(Math.max(t.toolMs ?? 0, 0), d);
      const stepModel = Math.max(0, d - stepTool);
      durationMs += d;
      toolMs += stepTool;
      modelMs += stepModel;
      if (genTokens > 0 && stepModel >= MIN_GEN_MS) {
        estGenTokens += genTokens;
        estModelMs += stepModel;
      }
    }

    if (isLive && t.ttftMs !== undefined) {
      liveStepCount++;
      waitMs += Math.max(0, t.ttftMs);
      firstTtft ??= latency(first, m, elapsed, t.ttftMs, t.firstTokenAt);
      firstTtfa ??= latency(first, m, elapsed, t.ttfaMs, t.firstTextAt);
      const stepGenMs = t.genMs ?? 0;
      if (genTokens > 0 && stepGenMs >= MIN_GEN_MS) {
        liveGenTokens += genTokens;
        liveGenMs += stepGenMs;
      }
    }
  }

  if (stepCount === 0) return null;

  const useLive = liveGenTokens > 0 && liveGenMs >= MIN_GEN_MS;
  const tokens = useLive ? liveGenTokens : estGenTokens;
  const sampleMs = useLive ? liveGenMs : estModelMs;
  const tokPerSec = tokens > 0 && sampleMs >= MIN_GEN_MS ? Math.round(tokens * 10_000 / sampleMs) / 10 : undefined;
  const tokPerSecSource = tokPerSec === undefined ? undefined : useLive ? "live" : "estimated";
  return {
    source: tokPerSecSource ?? firstTtft?.source ?? "estimated",
    tokPerSecSource,
    ttftMs: firstTtft?.ms,
    ttftSource: firstTtft?.source,
    ttfaMs: firstTtfa?.ms,
    ttfaSource: firstTtfa?.source,
    durationMs,
    waitMs: modelMs > 0 ? Math.min(waitMs, modelMs) : waitMs,
    toolMs,
    modelMs,
    genMs: sampleMs || Math.max(0, modelMs - waitMs),
    genTokens: useLive ? liveGenTokens : totalGenTokens,
    tokPerSec,
    stepCount,
    liveStepCount,
  };
}

/** Picks exact live tok/s when available, else historical/estimated tok/s. */
export function preferredTokPerSec(p: PerformanceMetrics | undefined): { value: number; estimated: boolean } | null {
  if (!p) return null;
  if (p.genTokPerSec !== undefined && Number.isFinite(p.genTokPerSec) && p.genTokPerSec > 0) {
    return { value: p.genTokPerSec, estimated: false };
  }
  if (p.estTokPerSec !== undefined && Number.isFinite(p.estTokPerSec) && p.estTokPerSec > 0) {
    return { value: p.estTokPerSec, estimated: true };
  }
  return null;
}

export function formatLatencyMs(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms) || ms < 0) return "—";
  if (Math.round(ms) < 1000) return `${Math.round(ms)}ms`;
  const secs = ms / 1000;
  if (Math.round(ms / 100) < 600) return `${secs.toFixed(secs < 10 ? 2 : 1).replace(/\.00$/, ".0")}s`;
  const rounded = Math.round(secs);
  const mins = Math.floor(rounded / 60);
  const rem = rounded % 60;
  return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`;
}

export function formatTokPerSec(tps: number | null | undefined, estimated = false): string {
  if (tps === null || tps === undefined || !Number.isFinite(tps) || tps <= 0) return "—";
  const rounded = tps >= 100 ? Math.round(tps).toString() : tps.toFixed(1);
  return `${estimated ? "~" : ""}${rounded} tok/s`;
}

export function formatDurationShort(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms) || ms <= 0) return "—";
  if (Math.round(ms) < 1000) return `${Math.round(ms)}ms`;
  const secs = ms / 1000;
  if (Math.round(ms / 100) < 600) return `${secs.toFixed(1)}s`;
  const rounded = Math.round(secs);
  const mins = Math.floor(rounded / 60);
  const rem = rounded % 60;
  if (mins < 60) return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`;
}
