import { describe, expect, it } from "vitest";
import {
  agentsText,
  askText,
  atWork,
  doingOf,
  whenText,
  durationText,
  failureText,
  groupsOf,
  lineOf,
  placeOf,
  quietText,
  remarksOf,
  resultText,
  type ProgressPlace,
} from "./progress";
import type { ProgressSummary, ProgressTool } from "./types";

const working = (more: Partial<ProgressSummary> = {}): ProgressSummary => ({ state: "working", since: 1000, started: 1000, signal: 1000, phase: "model", ...more });

describe("where a session belongs", () => {
  it("puts each state in its group", () => {
    expect(placeOf({ state: "reply", since: 5 })).toEqual({ group: "reply", at: 5 });
    expect(placeOf({ state: "failed", ended: 7 })?.group).toBe("failed");
    expect(placeOf({ state: "done", ended: 7 })?.group).toBe("done");
    expect(placeOf(working())).toEqual({ group: "working", at: 1000 });
    expect(placeOf({ state: "idle", ended: 7 })).toBeUndefined();
  });

  it("counts a model request that is tried again as work, a command left in the background as waiting", () => {
    const retry: ProgressSummary = { state: "waiting", since: 9, started: 2, wait: { kind: "retry", until: 20 } };
    const job: ProgressSummary = { state: "waiting", since: 9, wait: { kind: "job", text: "npm run dev" } };
    expect(placeOf(retry)).toEqual({ group: "working", at: 2 });
    expect(atWork(retry)).toBe(true);
    expect(placeOf(job)).toEqual({ group: "waiting", at: 9 });
    expect(atWork(job)).toBe(false);
  });

  it("lists who waits longest, what ended last and what began first at the top, and no empty group", () => {
    const summaries: Record<string, ProgressSummary> = {
      late: { state: "reply", since: 20 },
      early: { state: "reply", since: 10 },
      old: { state: "done", ended: 30 },
      recent: { state: "done", ended: 40 },
      second: working({ started: 6 }),
      first: working({ started: 5 }),
      rest: { state: "idle" },
    };
    const places: Record<string, ProgressPlace> = {};
    for (const [key, summary] of Object.entries(summaries)) {
      const place = placeOf(summary);
      if (place) places[key] = place;
    }
    const sessions = [...Object.keys(summaries), "unknown"].map((key) => ({ key }));
    expect(groupsOf(sessions, places).map((g) => [g.label, g.sessions.map((s) => s.key)])).toEqual([
      ["응답 필요", ["early", "late"]],
      ["실행 중", ["first", "second"]],
      ["확인할 결과", ["recent", "old"]],
    ]);
    expect(groupsOf(sessions.filter((s) => s.key === "rest"), places)).toEqual([]);
  });
});

describe("what a session is at", () => {
  it.each<[ProgressTool, string, string, boolean]>([
    [{ name: "bash", kind: "shell", target: "go test ./..." }, "명령", "go test ./...", false],
    [{ name: "edit", kind: "edit", target: "web/src/App.tsx" }, "수정", "web/src/App.tsx", true],
    [{ name: "read", kind: "read", target: "go.mod" }, "읽기", "go.mod", true],
    [{ name: "grep", kind: "read", target: "func main" }, "찾기", "func main", false],
    [{ name: "webfetch", kind: "web", target: "example.com" }, "웹", "example.com", false],
    [{ name: "docs_search", kind: "mcp", target: "queue" }, "도구", "docs_search queue", false],
    [{ name: "mystery", kind: "tool" }, "도구", "mystery", false],
  ])("words the call of %o", (tool, verb, target, file) => {
    expect(doingOf(working({ phase: "tool", tool: { ...tool, started: 3 } }))).toEqual({ text: verb, target, file, since: 3 });
  });

  it("words the phases between calls", () => {
    expect(doingOf(working()).text).toBe("모델 응답을 기다리는 중");
    expect(doingOf(working({ phase: "thinking" })).text).toBe("생각하는 중");
    expect(doingOf(working({ phase: "writing" })).text).toBe("답을 쓰는 중");
    expect(doingOf(working({ phase: "compacting" })).text).toBe("대화를 압축하는 중");
    // A phase a newer Daemon knows.
    expect(doingOf(working({ phase: "dreaming" as never })).text).toBe("모델 응답을 기다리는 중");
  });

  it("tells of the agents it waits for, and that their results are being taken in", () => {
    expect(doingOf(working({ phase: "agents", agents: { running: 2, waiting: 1, done: 3 } })).text).toBe("서브에이전트 2개 실행, 1개 대기");
    expect(doingOf(working({ phase: "agents", agents: { done: 3 } })).text).toBe("서브에이전트의 결과를 받는 중");
    expect(agentsText({ running: 1, failed: 1 })).toBe("서브에이전트 1개 실행, 1개 실패");
    expect(agentsText({ failed: 1, done: 2 })).toBe("");
  });

  it("names a retry and a command left in the background", () => {
    expect(doingOf({ state: "waiting", wait: { kind: "retry", until: 5 } }).text).toBe("모델 요청을 다시 시도");
    expect(doingOf({ state: "waiting", since: 4, wait: { kind: "job", text: "npm run dev" } })).toEqual({ text: "백그라운드 명령", target: "npm run dev", since: 4 });
  });

  it("names the checks that follow the work, and when a session goes on after its usage limit", () => {
    const at = new Date(2026, 11, 24, 0, 5).getTime();
    expect(doingOf({ state: "waiting", wait: { kind: "checks" }, plan: { done: 1, total: 2, next: "문서" } }).text).toBe("마친 일을 검사하는 중");
    expect(whenText(at, at - 60_000 * 4)).toBe("00:05");
    expect(whenText(at, at - 60_000 * 6)).toBe("12월 24일 00:05");
    expect(doingOf({ state: "waiting", wait: { kind: "limit", until: at } }).text).toBe(`사용 한도가 풀리면 이어감 (${whenText(at)})`);
    expect(doingOf({ state: "waiting", wait: { kind: "limit" } }).text).toBe("사용 한도가 풀리면 이어감");
  });

  it("says in one line the step of the plan, or else the call", () => {
    const plan = { done: 3, total: 7, current: "만료 검사 테스트" };
    expect(lineOf(working({ plan }))).toEqual({ count: "3/7", text: "만료 검사 테스트" });
    expect(lineOf(working({ plan: { done: 0, total: 2, next: "설정 읽기" } }))).toEqual({ count: "0/2", text: "설정 읽기" });
    // All done, yet it works on: what it is at says more than 7/7.
    expect(lineOf(working({ plan: { done: 7, total: 7 }, phase: "writing" }))).toEqual({ text: "답을 쓰는 중", target: "" });
    expect(lineOf({ state: "idle" })).toBeNull();
    expect(lineOf({ state: "reply" })?.text).toBe("응답 필요");
    // The run is over; the plan it left does not say what the command does.
    expect(lineOf({ state: "waiting", plan, wait: { kind: "job", text: "npm run dev" } })?.target).toBe("npm run dev");
  });

  it("tells only what is worth knowing beside it", () => {
    expect(remarksOf(working({ calls: 30, files: 2 }))).toEqual([]);
    expect(remarksOf(working({ phase: "tool", agents: { running: 1 }, jobs: 1, repeat: 6, queued: 2, note: { level: "warning", text: "한도의 80%를 썼습니다", at: 1 } }))).toEqual([
      { id: "agents", text: "서브에이전트 1개 실행" },
      { id: "jobs", text: "백그라운드 명령 1개" },
      { id: "repeat", text: "같은 호출 6회 반복", warn: true },
      { id: "queued", text: "대기열 2" },
      { id: "note", text: "한도의 80%를 썼습니다", warn: true },
    ]);
    // Once is enough.
    expect(remarksOf(working({ phase: "agents", agents: { running: 1 } }))).toEqual([]);
    expect(remarksOf({ state: "waiting", jobs: 1, wait: { kind: "job" } })).toEqual([]);
  });
});

describe("what came of it", () => {
  it("words requests, results and failures", () => {
    expect(askText({ kind: "permission", text: "rm -rf build" })).toBe("승인 요청: rm -rf build");
    expect(askText({ kind: "question", agent: "ses_1" })).toBe("서브에이전트의 질문");
    expect(resultText({ state: "done", started: 1000, ended: 361_000, files: 5 })).toBe("파일 5개 변경, 6분 걸림");
    expect(resultText({ state: "done", ended: 5 })).toBe("답변을 마쳤습니다");
    expect(resultText({ state: "done", ended: 5, outcome: "unknown" })).toBe("실행 종료 · 결과 미확인");
    expect(failureText({ state: "failed", outcome: "cut", note: { level: "error", text: "EOF", at: 1 } })).toBe("Provider가 꺼져 실행이 중단되었습니다");
    expect(failureText({ state: "failed", outcome: "failed", note: { level: "error", text: "한도를 넘었습니다", at: 1 } })).toBe("한도를 넘었습니다");
    expect(failureText({ state: "failed", outcome: "failed" })).toBe("실행이 실패했습니다");
  });
});

describe("a session whose Worktree is not prepared", () => {
  // It ran before: what came of that is not what it waits for now.
  const earlier = { started: 1, ended: 2, outcome: "cut", queued: 1, plan: { done: 1, total: 3, next: "문서" }, note: { level: "error", text: "EOF", at: 1 } } as const;
  const runs: ProgressSummary = { ...earlier, note: undefined, state: "waiting", since: 50, wait: { kind: "prepare", text: "준비" } };
  const failed: ProgressSummary = { ...earlier, state: "failed", since: 70, wait: { kind: "prepare", text: "준비" } };

  it("waits while the preparation runs, and is among the failed ones by when that failed", () => {
    expect(placeOf(runs)).toEqual({ group: "waiting", at: 50 });
    expect(atWork(runs)).toBe(false);
    expect(placeOf(failed)).toEqual({ group: "failed", at: -70 });
  });

  it("says that, and nothing of the plan or the end of the run before", () => {
    expect(lineOf(runs)).toEqual({ text: "준비 명령 실행 중", target: "" });
    expect(lineOf(failed)?.text).toBe("준비 명령이 실패해 시작하지 못했습니다");
    expect(quietText({ ...runs, signal: 1 }, 900_000)).toBe("");
    expect(remarksOf(runs)).toEqual([]);
    expect(remarksOf({ ...runs, queued: 2 })).toEqual([{ id: "queued", text: "대기열 2" }]);
  });
});

describe("times", () => {
  it.each([
    [-5, "0초"],
    [8_900, "8초"],
    [60_000, "1분"],
    [72_000, "1분 12초"],
    [299_000, "4분 59초"],
    [300_000, "5분"],
    [359_000, "5분"],
    [3_600_000, "1시간"],
    [3_900_000, "1시간 5분"],
    [90_000_000, "1일 1시간"],
  ])("words %i ms as %s", (ms, text) => {
    expect(durationText(ms)).toBe(text);
  });

  it("says that work has been quiet only from three minutes on, and only of work", () => {
    expect(quietText(working({ signal: 0 }), 500_000)).toBe("");
    expect(quietText(working({ signal: 1000 }), 180_999)).toBe("");
    expect(quietText(working({ signal: 1000 }), 245_000)).toBe("4분째 새 신호 없음");
    expect(quietText(working({ signal: 1000 }), 4_000_000)).toBe("1시간째 새 신호 없음");
    expect(quietText({ state: "reply", signal: 1000 }, 900_000)).toBe("");
    // Its next try has a time of its own.
    expect(quietText({ state: "waiting", signal: 1000, wait: { kind: "retry" } }, 900_000)).toBe("");
  });
});
