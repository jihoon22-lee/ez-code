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
