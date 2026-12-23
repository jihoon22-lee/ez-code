import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ACTIVITY_TERMS,
  compactionNotice,
  finishedRuns,
  manualCompactionRun,
  RETRY_REASON_MAX,
  retryReason,
  retryView,
  secondsUntil,
  startCountdown,
} from "./session-activity";
import type { Session, SessionRetry } from "./types";

const NOW = 1_800_000_000_000;
const retry = (over: Partial<SessionRetry> = {}): SessionRetry => ({ attempt: 2, at: NOW + 6000, ...over });

describe("secondsUntil", () => {
  it("rounds up and never goes below 0", () => {
    expect(secondsUntil(NOW + 6000, NOW)).toBe(6);
    expect(secondsUntil(NOW + 5001, NOW)).toBe(6);
    expect(secondsUntil(NOW + 5000, NOW)).toBe(5);
    expect(secondsUntil(NOW + 1, NOW)).toBe(1);
    expect(secondsUntil(NOW, NOW)).toBe(0);
    expect(secondsUntil(NOW - 4000, NOW)).toBe(0);
  });
});

describe("retryReason", () => {
  it("names a rate limit and a server error by the status", () => {
    expect(retryReason(retry({ status: 429, kind: "provider.rate-limit", message: "Probe rate limited" }))).toBe("요청 제한");
    expect(retryReason(retry({ status: 500 }))).toBe("서버 오류");
    expect(retryReason(retry({ status: 503, message: "Service Unavailable" }))).toBe("서버 오류");
  });

  it("otherwise gives the Native's message on one line, clipped, or its error type", () => {
    expect(retryReason(retry({ status: 400, message: "  Overloaded:\n try later " }))).toBe("Overloaded: try later");
    const long = "x".repeat(200);
    const clipped = retryReason(retry({ message: long }));
    expect(clipped.length).toBe(RETRY_REASON_MAX);
    expect(clipped.endsWith("…")).toBe(true);
    expect(retryReason(retry({ message: "y".repeat(RETRY_REASON_MAX) }))).toBe("y".repeat(RETRY_REASON_MAX));
    expect(retryReason(retry({ kind: "provider.overloaded" }))).toBe("provider.overloaded");
    expect(retryReason(retry({ message: "  ", kind: "provider.overloaded" }))).toBe("provider.overloaded");
    expect(retryReason(retry())).toBe("");
  });
});

describe("retryView", () => {
  it("counts down to the attempt", () => {
    const view = retryView(retry({ status: 429 }), NOW);
    expect(view).toEqual({ waiting: true, seconds: 6, label: "다시 시도 예정 · 2번째 시도", countdown: " · 6초 후", reason: "요청 제한" });
    expect(view.label + view.countdown).toBe("다시 시도 예정 · 2번째 시도 · 6초 후");
    expect(retryView(retry(), NOW + 5500).countdown).toBe(" · 1초 후");
  });

  it("says the attempt is under way once its time has passed", () => {
    for (const now of [NOW + 6000, NOW + 60_000]) {
      const view = retryView(retry({ status: 503 }), now);
      expect(view).toEqual({ waiting: false, seconds: 0, label: "다시 시도하는 중…", countdown: "", reason: "서버 오류" });
    }
  });

  it("leaves out an attempt number it does not have", () => {
    expect(retryView(retry({ attempt: 0 }), NOW).label).toBe(ACTIVITY_TERMS.retryWaiting);
  });
});

describe("startCountdown", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("ticks when the rounded-up seconds change, down to 0, then stops", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const ticks: number[] = [];
    const stop = startCountdown(NOW + 5500, (s) => ticks.push(s));
    expect(ticks).toEqual([6]);
    vi.advanceTimersByTime(499);
    expect(ticks).toEqual([6]);
    vi.advanceTimersByTime(1);
    expect(ticks).toEqual([6, 5]);
    vi.advanceTimersByTime(5000);
    expect(ticks).toEqual([6, 5, 4, 3, 2, 1, 0]);
    expect(vi.getTimerCount(), "nothing left to wait for").toBe(0);
    vi.advanceTimersByTime(10_000);
    expect(ticks).toHaveLength(7);
    stop();
  });

  it("stops when cleaned up", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const ticks: number[] = [];
    const stop = startCountdown(NOW + 6000, (s) => ticks.push(s));
    vi.advanceTimersByTime(2000);
    expect(ticks).toEqual([6, 5, 4]);
    stop();
    expect(vi.getTimerCount()).toBe(0);
    vi.advanceTimersByTime(10_000);
    expect(ticks).toEqual([6, 5, 4]);
  });

  it("reports 0 once for a time already past", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const ticks: number[] = [];
    startCountdown(NOW - 1000, (s) => ticks.push(s));
    expect(ticks).toEqual([0]);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("catches up after a late timer (a throttled background tab)", () => {
    let now = NOW;
    const ticks: number[] = [];
    vi.useFakeTimers();
    startCountdown(NOW + 6000, (s) => ticks.push(s), () => now);
    now = NOW + 4200;
    vi.advanceTimersByTime(1000);
    expect(ticks).toEqual([6, 2]);
  });
});

describe("compactionNotice", () => {
  it("has a sentence for each state and nothing without one", () => {
    expect(compactionNotice(undefined)).toBeNull();
    expect(compactionNotice({ state: "running", reason: "manual" })).toEqual({ tone: "running", text: "대화를 압축하는 중…" });
    expect(compactionNotice({ state: "ended", reason: "manual" })).toEqual({ tone: "done", text: "대화를 압축했습니다. 다음 요청부터 요약을 사용합니다." });
    expect(compactionNotice({ state: "failed", message: " Compaction summary did not match the required template " })).toEqual({
      tone: "error",
      text: "대화를 압축하지 못했습니다.",
      detail: "Compaction summary did not match the required template",
    });
    expect(compactionNotice({ state: "failed" })).toEqual({ tone: "error", text: "대화를 압축하지 못했습니다." });
    expect(compactionNotice({ state: "other" as never })).toBeNull();
  });
});

describe("finished runs the tab announces", () => {
  const row = (key: string, over: Partial<Session> = {}): Session => {
    const [provider, native] = key.split("~");
    return { key, native, provider, project: "p1", workspace: "ws1", title: native, status: "idle", agent: "", updated: 1, attention: { known: true, permissions: 0, questions: 0 }, ...over };
  };

  it("announces a root whose run ended, not before a first look", () => {
    const running = [row("pv~a", { status: "running" }), row("pv~b", { status: "busy" })];
    const first = finishedRuns(null, running);
    expect([...first.running]).toEqual(["pv~a", "pv~b"]);
    expect(first.finished).toEqual([]);
    const next = finishedRuns(first.running, [row("pv~a"), row("pv~b", { status: "busy" })]);
    expect(next.finished.map((s) => s.key)).toEqual(["pv~a"]);
    expect([...next.running]).toEqual(["pv~b"]);
  });

  it("leaves out a run that only compacted the conversation on request", () => {
    const before = new Set(["pv~ended", "pv~failed", "pv~auto", "pv~plain"]);
    const after = [
      row("pv~ended", { compaction: { state: "ended", reason: "manual" } }),
      row("pv~failed", { compaction: { state: "failed", reason: "manual", message: "x" } }),
      // Compacted on its own during a task: the task still finished.
      row("pv~auto", { compaction: { state: "ended", reason: "auto" } }),
      row("pv~plain"),
    ];
    expect(finishedRuns(before, after).finished.map((s) => s.key)).toEqual(["pv~auto", "pv~plain"]);
  });

  it("leaves out sub-agents and sessions that are gone", () => {
    const parent = row("pv~root", { status: "running" });
    const child = row("pv~child", { status: "running", parentNative: "root" });
    const first = finishedRuns(null, [parent, child]);
    expect([...first.running]).toEqual(["pv~root"]);
    const next = finishedRuns(new Set([...first.running, "pv~deleted"]), [row("pv~root"), row("pv~child", { parentNative: "root" })]);
    expect(next.finished.map((s) => s.key)).toEqual(["pv~root"]);
  });

  it("manualCompactionRun needs a manual compaction that is over", () => {
    expect(manualCompactionRun({ compaction: { state: "ended", reason: "manual" } })).toBe(true);
    expect(manualCompactionRun({ compaction: { state: "failed", reason: "manual" } })).toBe(true);
    expect(manualCompactionRun({ compaction: { state: "running", reason: "manual" } })).toBe(false);
    expect(manualCompactionRun({ compaction: { state: "ended", reason: "auto" } })).toBe(false);
    expect(manualCompactionRun({ compaction: { state: "ended" } })).toBe(false);
    expect(manualCompactionRun({})).toBe(false);
  });
});
