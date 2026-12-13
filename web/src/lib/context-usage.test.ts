import { describe, expect, it } from "vitest";
import {
  bucketLabel,
  CONTEXT_USAGE_FEATURE,
  contextBar,
  contextUsageVisible,
  percentLabel,
  runEnded,
  shouldAskContextUsage,
  topBuckets,
  type ContextUsage,
} from "./context-usage";
import { isRunningStatus } from "./utils";

// The Daemon's answer for the journey's 2.5.1 session (internal/ade/testdata/context-usage-v2.5.1.json).
function usage(extra: Partial<ContextUsage> = {}, window: Partial<ContextUsage["window"]> = {}): ContextUsage {
  return {
    session: "journey~ses_1",
    provider: "journey",
    compacted: false,
    compactionCount: 0,
    estimatedTotal: 5605,
    window: { measured: 10, limit: 200000, compactionTrigger: 170000, reserve: 30000, ...window },
    cache: { last: { input: 10, cacheRead: 0, cacheWrite: 0 }, session: { input: 130, cacheRead: 0, cacheWrite: 0 }, misses: 12 },
    buckets: [
      { id: "cm_catalog", tokens: 4235, count: 2 },
      { id: "baseline", tokens: 604, count: 4 },
      { id: "skills", tokens: 314, count: 1 },
      { id: "files", tokens: 241, count: 4 },
      { id: "chat", tokens: 188, count: 19 },
      { id: "shell", tokens: 16, count: 1 },
      { id: "reasoning", tokens: 7, count: 1 },
    ],
    ...extra,
  };
}

describe("context usage bar", () => {
  it("measures against the limit and marks the compaction trigger", () => {
    const bar = contextBar(usage({}, { measured: 50000 }));
    expect(bar.ratio).toBe(0.25);
    expect(bar.trigger).toBe(0.85);
    expect(bar.over).toBe(false);
  });

  it("has no ratio while the limit is unknown (a session before its first answer)", () => {
    expect(contextBar(usage({}, { measured: 0, limit: 0, compactionTrigger: undefined }))).toEqual({ over: false });
  });

  it("leaves out a trigger that is absent or beyond the limit", () => {
    expect(contextBar(usage({}, { compactionTrigger: undefined })).trigger).toBeUndefined();
    expect(contextBar(usage({}, { compactionTrigger: 300000 })).trigger).toBeUndefined();
  });

  it("reports more measured than the limit", () => {
    const bar = contextBar(usage({}, { measured: 250000 }));
    expect(bar.over).toBe(true);
    expect(bar.ratio).toBe(1.25);
  });
});

describe("percentLabel", () => {
  it("never shows a non-zero share as 0%", () => {
    expect(percentLabel(10 / 200000)).toBe("<1%");
    expect(percentLabel(0)).toBe("0%");
    expect(percentLabel(0.256)).toBe("26%");
    expect(percentLabel(1.25)).toBe("125%");
    expect(percentLabel(Number.NaN)).toBe("0%");
  });
});

describe("topBuckets", () => {
  it("lists the largest parts first with their share and Korean names", () => {
    const top = topBuckets(usage());
    expect(top.map((b) => b.id)).toEqual(["cm_catalog", "baseline", "skills", "files"]);
    expect(top[0].label).toBe("코드 모드 목록");
    expect(top[0].share).toBeCloseTo(4235 / 5605);
  });

  it("skips empty buckets and keeps an unknown id as it is", () => {
    const top = topBuckets(usage({ buckets: [{ id: "chat", tokens: 0, count: 0 }, { id: "future_kind", tokens: 5, count: 1 }, { id: "files", tokens: 5, count: 1 }] }));
    expect(top.map((b) => [b.id, b.label])).toEqual([
      ["files", "파일"],
      ["future_kind", "future_kind"],
    ]);
    expect(bucketLabel("chat")).toBe("대화");
  });
});

describe("when to ask and show", () => {
  const provider = { id: "journey", epoch: "e1" };

  it("asks a Provider not known yet once the Daemon has the route", () => {
    expect(shouldAskContextUsage([CONTEXT_USAGE_FEATURE], provider, new Set())).toBe(true);
    expect(shouldAskContextUsage([], provider, new Set())).toBe(false);
    expect(shouldAskContextUsage([CONTEXT_USAGE_FEATURE], undefined, new Set())).toBe(false);
  });

  it("does not ask a Provider process that refused, but asks it again after a restart", () => {
    const refused = new Set(["journey:e1"]);
    expect(shouldAskContextUsage([CONTEXT_USAGE_FEATURE], provider, refused)).toBe(false);
    expect(shouldAskContextUsage([CONTEXT_USAGE_FEATURE], { id: "journey", epoch: "e2" }, refused)).toBe(true);
  });

  it("is hidden while the capability is false and nothing was served", () => {
    expect(contextUsageVisible(false, false)).toBe(false);
    expect(contextUsageVisible(undefined, false)).toBe(false);
    expect(contextUsageVisible(true, false)).toBe(true);
    expect(contextUsageVisible(false, true)).toBe(true);
  });

  it("reads again when a run ends, not while it runs", () => {
    expect(runEnded("running", "succeeded", isRunningStatus)).toBe(true);
    expect(runEnded("busy", "idle", isRunningStatus)).toBe(true);
    expect(runEnded("idle", "running", isRunningStatus)).toBe(false);
    expect(runEnded("running", "retry", isRunningStatus)).toBe(false);
    expect(runEnded(undefined, "idle", isRunningStatus)).toBe(false);
  });
});
