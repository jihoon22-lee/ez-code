import { describe, expect, it } from "vitest";
import type { UsageGroup, UsageMetrics, UsageSessionRow, UsageSummary } from "./usage-api";
import {
  autoBucket,
  cacheHitRate,
  change,
  costPartial,
  formatCost,
  hasCost,
  modelLabel,
  shortModel,
  formatPercent,
  metricValue,
  OTHER_KEY,
  presetRange,
  previousComparable,
  seriesPlan,
  tableLines,
  toCSV,
} from "./usage-model";

const zero: UsageMetrics = { input: 0, output: 0, reasoning: 0, cacheRead: 0, cacheWrite: 0, total: 0, cost: 0, turns: 0, pricedTurns: 0 };

function metrics(total: number, extra: Partial<UsageMetrics> = {}): UsageMetrics {
  return { ...zero, input: total, total, turns: 1, ...extra };
}

function group(key: string, total: number): UsageGroup {
  return { key, label: key.toUpperCase(), sessions: 1, ...metrics(total) };
}

function summary(groups: UsageGroup[][], extra: Partial<UsageSummary> = {}): UsageSummary {
  return {
    range: { from: "2026-03-01", to: "2026-03-02", tz: "UTC", bucket: "day", by: "project", weekStart: "monday", start: 100, end: 200, previousFrom: "2026-02-27", previousStart: 50 },
    totals: { ...metrics(0), sessions: 0 },
    previous: { ...metrics(0), sessions: 0, turns: 0 },
    buckets: groups.map((g, i) => ({ key: `2026-03-0${i + 1}`, start: i, groups: g, sessions: 0, ...metrics(0) })),
    breakdowns: { project: [], model: [], provider: [], workspace: [] },
    coverage: { sessionsTotal: 1, sessionsIngested: 1, inProgress: false, oldestIngested: 10 },
    ...extra,
  };
}

function row(key: string, total: number, extra: Partial<UsageSessionRow> = {}): UsageSessionRow {
  return {
    key,
    title: key,
    project: "p",
    projectName: "Project",
    workspace: "w",
    provider: key.split("~")[0],
    providerName: "OpenCode",
    state: "live",
    depth: 0,
    models: ["anthropic/sonnet"],
    ...metrics(total),
    ...extra,
  };
}

describe("ranges", () => {
  it("presets end today and are inclusive", () => {
    const now = new Date(2026, 2, 10, 15, 0);
    expect(presetRange("today", now)).toEqual({ from: "2026-03-10", to: "2026-03-10" });
    expect(presetRange("7d", now)).toEqual({ from: "2026-03-04", to: "2026-03-10" });
    expect(presetRange("30d", now)).toEqual({ from: "2026-02-09", to: "2026-03-10" });
  });
  it("buckets long ranges by week or month", () => {
    expect(autoBucket("2026-01-01", "2026-03-31")).toBe("day");
    expect(autoBucket("2026-01-01", "2026-06-30")).toBe("week");
    expect(autoBucket("2025-01-01", "2026-06-30")).toBe("month");
  });
});

describe("metrics and KPIs", () => {
  const m: UsageMetrics = { input: 100, output: 40, reasoning: 5, cacheRead: 300, cacheWrite: 20, total: 465, cost: 0.2, turns: 3, pricedTurns: 3 };
  it("picks the metric", () => {
    expect(metricValue(m, "total")).toBe(465);
    expect(metricValue(m, "cache")).toBe(320);
    expect(metricValue(m, "cost")).toBe(0.2);
  });
  it("computes cache hit rate as read ÷ (input + read)", () => {
    expect(cacheHitRate(m)).toBe(0.75);
    expect(cacheHitRate(zero)).toBeNull();
  });
  it("only compares with a covered, non-empty previous period", () => {
    expect(change(150, 100, true)).toBe(0.5);
    expect(change(150, 0, true)).toBeNull();
    expect(change(150, 100, false)).toBeNull();
    const s = summary([], { previous: { ...metrics(10), sessions: 1 } });
    expect(previousComparable(s)).toBe(true);
    expect(previousComparable({ ...s, coverage: { ...s.coverage, oldestIngested: 60 } })).toBe(false);
    expect(previousComparable({ ...s, coverage: { ...s.coverage, oldestIngested: undefined } })).toBe(false);
  });
  it("formats", () => {
    expect(formatPercent(0.756)).toBe("76%");
    expect(formatPercent(null)).toBe("—");
    expect(formatCost(1234.5)).toBe("$1,234.50");
    expect(formatCost(0.0012)).toBe("$0.0012");
  });
});

describe("seriesPlan", () => {
  it("keeps colours on the entity when another series is filtered out", () => {
    const all = summary([[group("a", 5), group("b", 9), group("c", 1)]]);
    const order = ["a", "b", "c"];
    const full = seriesPlan(all, "total", order);
    expect(full.series.map((s) => [s.key, s.slot])).toEqual([
      ["b", 1],
      ["a", 0],
      ["c", 2],
    ]);
    const filtered = seriesPlan(summary([[group("b", 9), group("c", 1)]]), "total", order);
    expect(filtered.series.find((s) => s.key === "c")?.slot).toBe(2);
    expect(full.values[0]).toEqual({ a: 5, b: 9, c: 1 });
  });
  it("folds the tail past seven series into 기타", () => {
    const groups = Array.from({ length: 10 }, (_, i) => group(`k${i}`, 100 - i));
    const plan = seriesPlan(summary([groups, [group("k9", 4)]]), "total", []);
    expect(plan.series).toHaveLength(8);
    expect(plan.series[7]).toMatchObject({ key: OTHER_KEY, slot: -1, label: "기타 3개" });
    // k9 ranks by its range total (91 + 4), so k6–k8 fold.
    expect(plan.values[0][OTHER_KEY]).toBe(94 + 93 + 92);
    expect(plan.values[1]).toEqual({ k9: 4 });
    expect(new Set(plan.series.slice(0, 7).map((s) => s.slot)).size).toBe(7);
  });
  it("drops series with nothing in the chosen metric", () => {
    const plan = seriesPlan(summary([[group("a", 5), { ...group("b", 0) }]]), "total", []);
    expect(plan.series.map((s) => s.key)).toEqual(["a"]);
  });
});

describe("session table", () => {
  const rows = [
    row("p~root", 10, { rollup: { ...metrics(110), turns: 3 }, descendants: 2, title: "Root" }),
    row("p~kid", 100, { parent: "p~root", depth: 1, title: "Kid", rollup: { ...metrics(100) } }),
    row("p~grandkid", 0, { parent: "p~kid", depth: 2, title: "Grand needle" }),
    row("p~solo", 50, { title: "Solo" }),
    row("q~deleted", 70, { title: "Deleted", state: "deleted" }),
  ];
  it("sorts roots by roll-up and nests sub-agents when expanded", () => {
    const lines = tableLines(rows, { key: "total", desc: true }, "", new Set(["p~root"]));
    expect(lines.map((l) => [l.row.key, l.depth])).toEqual([
      ["p~root", 0],
      ["p~kid", 1],
      ["q~deleted", 0],
      ["p~solo", 0],
    ]);
    expect(lines[0]).toMatchObject({ childCount: 1, expanded: true });
    expect(lines[1]).toMatchObject({ childCount: 1, expanded: false });
  });
  it("sorts ascending by text", () => {
    const lines = tableLines(rows, { key: "title", desc: false }, "", new Set());
    expect(lines.map((l) => l.row.title)).toEqual(["Deleted", "Root", "Solo"]);
  });
  it("filters and opens the ancestors of a matching sub-agent", () => {
    const lines = tableLines(rows, { key: "total", desc: true }, "needle", new Set());
    expect(lines.map((l) => l.row.key)).toEqual(["p~root", "p~kid", "p~grandkid"]);
  });
  it("exports CSV with escaping and a formula guard", () => {
    const csv = toCSV([row("p~a", 5, { title: '=cmd, "x"', models: ["m1", "m2"] }), row("p~b", 1, { state: "deleted" })]);
    const lines = csv.replace("﻿", "").trim().split("\r\n");
    expect(lines[0]).toBe(
      "세션,세션 키,상위 세션 키,상태,프로젝트,Provider,모델,턴,입력,출력,추론,캐시 읽기,캐시 쓰기,합계,비용(USD),가격 보고 턴,컨텍스트 토큰(마지막 턴),컨텍스트 한도,컨텍스트 사용률,평균 TTFT(ms),순수 생성 속도(tok/s),추정 속도(tok/s),첫 활동,최근 활동",
    );
    // No price reported: the cost cell is empty, not 0.
    expect(lines[1].startsWith(`"'=cmd, ""x""",p~a,,,Project,OpenCode,m1 m2,1,5,0,0,0,0,5,,0,`)).toBe(true);
    expect(lines[2]).toContain(",삭제됨,");
  });
  it("starts with a BOM and ends lines with CRLF", () => {
    const csv = toCSV([row("p~a", 1)]);
    expect(csv.charCodeAt(0)).toBe(0xfeff);
    expect(csv.endsWith("\r\n")).toBe(true);
    expect(csv.slice(1).split("\r\n")).toHaveLength(3);
  });
  it("guards every formula prefix and quotes embedded newlines", () => {
    const cells = (title: string) => toCSV([row("p~a", 1, { title })]).slice(1).split("\r\n")[1];
    expect(cells("-2+3").startsWith("'-2+3,")).toBe(true);
    expect(cells("+SUM(A1)").startsWith("'+SUM(A1),")).toBe(true);
    expect(cells("@cmd").startsWith("'@cmd,")).toBe(true);
    expect(cells("\tx").startsWith("'\tx,")).toBe(true);
    expect(toCSV([row("p~a", 1, { title: "line\nbreak" })]).slice(1).split("\r\n")[1].startsWith('"line\nbreak",')).toBe(true);
    // Numbers are never prefixed, even when negative.
    expect(toCSV([row("p~a", -5)]).slice(1).split("\r\n")[1]).toContain(",-5,");
  });
  it("writes the price, context and performance columns exactly", () => {
    const priced = row("p~a", 10, {
      cost: 0.125,
      pricedTurns: 1,
      context: { used: 1234, limit: 200000, ratio: 0.00617 },
      performance: { avgTtftMs: 512.4, genTokPerSec: 84.5, estTokPerSec: 70.2 },
    });
    const line = toCSV([priced]).slice(1).split("\r\n")[1].split(",");
    expect(line.slice(14, 22)).toEqual(["0.125", "1", "1234", "200000", "0.0062", "512", "84.5", "70.2"]);
  });
  it("puts rows without a known context limit last in both directions", () => {
    const ctx = [
      row("p~a", 1, { context: { used: 10 } }),
      row("p~b", 1, { context: { used: 10, limit: 100, ratio: 0.1 } }),
      row("p~c", 1, { context: { used: 50, limit: 100, ratio: 0.5 } }),
    ];
    expect(tableLines(ctx, { key: "context", desc: true }, "", new Set()).map((l) => l.row.key)).toEqual(["p~c", "p~b", "p~a"]);
    expect(tableLines(ctx, { key: "context", desc: false }, "", new Set()).map((l) => l.row.key)).toEqual(["p~b", "p~c", "p~a"]);
  });
});

describe("model names and cost", () => {
  it("uses one naming rule and keeps the distinguishing tail", () => {
    expect(modelLabel("anthropic/claude-sonnet-4-5")).toBe("claude-sonnet-4-5");
    expect(shortModel("anthropic/claude-sonnet-4-5")).toBe("claude-sonnet-4-5");
    expect(shortModel("anthropic/claude-3-7-sonnet-20250219")).toBe("claude-3-…t-20250219");
    expect(shortModel("anthropic/claude-3-7-sonnet-20250219").length).toBe(20);
  });
  it("shows cost only when a price was reported", () => {
    expect(hasCost(summary([]))).toBe(false);
    expect(hasCost(summary([], { totals: { ...metrics(5), sessions: 1, pricedTurns: 1, cost: 0.5 } }))).toBe(true);
    expect(costPartial({ ...metrics(5), turns: 3, pricedTurns: 1 })).toBe(true);
    expect(costPartial({ ...metrics(5), turns: 3, pricedTurns: 3 })).toBe(false);
  });
});
