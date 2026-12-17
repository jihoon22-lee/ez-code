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

export interface TurnPerformance {
  source: "live" | "estimated";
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
  let firstTtft: number | undefined;
  let firstTtfa: number | undefined;

  for (const m of messages) {
    if (m.role !== "assistant" || !m.timing) continue;
    const t = m.timing;
    const d = t.durationMs ?? 0;
    const isLive = t.source === "live" && t.ttftMs !== undefined;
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
      if (firstTtft === undefined) firstTtft = t.ttftMs;
      if (firstTtfa === undefined && t.ttfaMs !== undefined) firstTtfa = t.ttfaMs;
      const stepGenMs = t.genMs ?? 0;
      if (genTokens > 0 && stepGenMs >= MIN_GEN_MS) {
        liveGenTokens += genTokens;
        liveGenMs += stepGenMs;
      }
    }
  }

  if (stepCount === 0) return null;

  const isLiveTurn = liveStepCount > 0;
  let tokPerSec: number | undefined;
  let genMs = Math.max(0, modelMs - waitMs);
  if (isLiveTurn && liveGenTokens > 0 && liveGenMs >= MIN_GEN_MS) {
    tokPerSec = Math.round((liveGenTokens / (liveGenMs / 1000)) * 10) / 10;
    genMs = liveGenMs;
  } else if (!isLiveTurn && estGenTokens > 0 && estModelMs >= MIN_GEN_MS) {
    tokPerSec = Math.round((estGenTokens / (estModelMs / 1000)) * 10) / 10;
    genMs = estModelMs;
  } else if (estGenTokens > 0 && estModelMs >= MIN_GEN_MS) {
    // Mixed turn where only non-live steps had valid gen duration.
    tokPerSec = Math.round((estGenTokens / (estModelMs / 1000)) * 10) / 10;
  }

  return {
    source: isLiveTurn ? "live" : "estimated",
    ttftMs: firstTtft,
    ttfaMs: firstTtfa,
    durationMs,
    waitMs: Math.min(waitMs, modelMs),
    toolMs,
    modelMs,
    genMs,
    genTokens: totalGenTokens,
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
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const secs = ms / 1000;
  if (secs < 60) return `${secs.toFixed(secs < 10 ? 2 : 1).replace(/\.00$/, ".0")}s`;
  const mins = Math.floor(secs / 60);
  const rem = Math.round(secs % 60);
  return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`;
}

export function formatTokPerSec(tps: number | null | undefined, estimated = false): string {
  if (tps === null || tps === undefined || !Number.isFinite(tps) || tps <= 0) return "—";
  const rounded = tps >= 100 ? Math.round(tps).toString() : tps.toFixed(1);
  return `${estimated ? "~" : ""}${rounded} tok/s`;
}

export function formatDurationShort(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms) || ms <= 0) return "—";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const secs = ms / 1000;
  if (secs < 60) return `${secs.toFixed(1)}s`;
  const mins = Math.floor(secs / 60);
  const rem = Math.round(secs % 60);
  if (mins < 60) return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`;
}
