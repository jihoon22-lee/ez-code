import { describe, expect, it } from "vitest";
import {
  formatDurationShort,
  formatLatencyMs,
  formatTokPerSec,
  preferredTokPerSec,
  summarizeTurnPerformance,
} from "./performance";
import type { Message } from "./types";

describe("performance calculations and formatters", () => {
  it("aggregates multi-step live turn performance excluding TTFT and tool time", () => {
    const messages: Message[] = [
      {
        id: "m1",
        role: "assistant",
        text: "",
        usage: { output: 100, reasoning: 50, total: 500 },
        timing: {
          durationMs: 4000,
          ttftMs: 500,
          ttfaMs: 1200,
          toolMs: 1500,
          modelMs: 2500,
          genMs: 2000,
          tokPerSec: 75,
          source: "live",
        },
      },
      {
        id: "m2",
        role: "assistant",
        text: "done",
        usage: { output: 150, reasoning: 0, total: 600 },
        timing: {
          durationMs: 2500,
          ttftMs: 400,
          ttfaMs: 400,
          toolMs: 100,
          modelMs: 2400,
          genMs: 2000,
          tokPerSec: 75,
          source: "live",
        },
      },
    ];
    const perf = summarizeTurnPerformance(messages);
    expect(perf).not.toBeNull();
    expect(perf?.source).toBe("live");
    expect(perf?.ttftMs).toBe(500);
    expect(perf?.ttfaMs).toBe(1200);
    expect(perf?.durationMs).toBe(6500);
    expect(perf?.toolMs).toBe(1600);
    expect(perf?.modelMs).toBe(4900);
    expect(perf?.genTokens).toBe(300);
    // 300 tokens / (2.0s + 2.0s) = 75.0 tok/s
    expect(perf?.tokPerSec).toBe(75);
    expect(perf?.stepCount).toBe(2);
    expect(perf?.liveStepCount).toBe(2);
  });

  it("falls back to estimated tok/s with undefined TTFT for historical turns", () => {
    const messages: Message[] = [
      {
        id: "m_old",
        role: "assistant",
        text: "history",
        usage: { output: 200, reasoning: 0, total: 900 },
        timing: {
          durationMs: 5000,
          toolMs: 1000,
          modelMs: 4000,
          genMs: 4000,
          tokPerSec: 50,
          source: "estimated",
        },
      },
    ];
    const perf = summarizeTurnPerformance(messages);
    expect(perf?.source).toBe("estimated");
    expect(perf?.ttftMs).toBeUndefined();
    expect(perf?.ttfaMs).toBeUndefined();
    expect(perf?.tokPerSec).toBe(50);
  });

  it("prefers live tok/s over estimated tok/s and formats latencies cleanly", () => {
    expect(preferredTokPerSec({ genTokPerSec: 82.4, estTokPerSec: 60.1 })).toEqual({ value: 82.4, estimated: false });
    expect(preferredTokPerSec({ estTokPerSec: 60.1 })).toEqual({ value: 60.1, estimated: true });
    expect(preferredTokPerSec({})).toBeNull();

    expect(formatLatencyMs(420)).toBe("420ms");
    expect(formatLatencyMs(1250)).toBe("1.25s");
    expect(formatLatencyMs(65_000)).toBe("1m 5s");
    expect(formatTokPerSec(64.24)).toBe("64.2 tok/s");
    expect(formatTokPerSec(58.1, true)).toBe("~58.1 tok/s");
    expect(formatTokPerSec(124.8)).toBe("125 tok/s");
    expect(formatDurationShort(12_400)).toBe("12.4s");
  });
});

describe("timing provenance across the whole response", () => {
  const step = (id: string, durationMs: number, genMs: number, answer?: number): Message => ({
    id, text: answer === undefined ? "" : "답", role: "assistant", usage: { output: 25 },
    timing: { source: "live", durationMs, genMs, ttftMs: durationMs - genMs, ttfaMs: answer },
  });

  it("selects the speed source independently for every sub-50 ms generation interval", () => {
    for (let ms = 0; ms <= 50; ++ms) {
      const perf = summarizeTurnPerformance([step("fast", 1000, ms, 1000 - ms)])!;
      expect(perf.ttftSource).toBe("live");
      expect(perf.ttfaSource).toBe("live");
      expect(perf.source).toBe(ms < 50 ? "estimated" : "live");
      expect(perf.tokPerSecSource).toBe(ms < 50 ? "estimated" : "live");
      expect(perf.tokPerSec).toBe(ms < 50 ? 25 : 500);
      expect(perf.genMs).toBe(ms < 50 ? 1000 : 50);
    }
    expect(summarizeTurnPerformance([step("none", 49, 49)])?.tokPerSecSource).toBeUndefined();
  });

  it("counts the time spent before an answer in a later step and distinguishes absolute timestamps", () => {
    const first = step("tool", 2000, 1800);
    const reply = step("reply", 1200, 1100, 200);
    const summed = summarizeTurnPerformance([first, reply])!;
    expect(summed).toMatchObject({ ttftMs: 200, ttfaMs: 2200, ttfaSource: "estimated", tokPerSecSource: "live" });
    const gap = summarizeTurnPerformance([
      { ...first, created: 10000 },
      { ...reply, created: 12500, timing: { ...reply.timing, firstTextAt: 12700 } },
    ]);
    expect(gap).toMatchObject({ ttftMs: 200, ttfaMs: 2700, ttfaSource: "live" });
    expect(summarizeTurnPerformance([
      { ...first, completed: 12000 },
      { ...reply, timing: { ...reply.timing, firstTokenAt: 12100 } },
    ])).toMatchObject({ ttfaMs: 2200, ttfaSource: "live" });
  });

  it("does not infer latency from a later step when the time since the beginning is unknown", () => {
    const unknown: Message = { id: "first", role: "assistant", text: "" };
    const reply = step("later", 500, 200, 300);
    expect(summarizeTurnPerformance([unknown, reply])?.ttfaMs).toBeUndefined();
    expect(summarizeTurnPerformance([unknown])).toBeNull();
    expect(summarizeTurnPerformance([{ ...unknown, role: "user" }])).toBeNull();
  });

  it("propagates rounding through seconds, minutes and hours", () => {
    for (const fmt of [formatDurationShort, formatLatencyMs]) {
      expect(fmt(59_999)).toBe("1m");
      expect(fmt(119_999)).toBe("2m");
      expect(fmt(119_499)).toBe("1m 59s");
      expect(fmt(999.9)).not.toContain("1000ms");
      expect(fmt(NaN)).toBe("—");
      expect(fmt(-1)).toBe("—");
    }
    expect(formatDurationShort(3_599_999)).toBe("1h");
    expect(formatDurationShort(3_660_000)).toBe("1h 1m");
    expect(formatLatencyMs(3_599_999)).toBe("60m");
  });
});
