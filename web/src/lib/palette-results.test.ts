import { describe, expect, it } from "vitest";
import type { Session } from "./types";
import { baseTask } from "./wire-fixtures";
import { paletteFilter, paletteResults, paletteWork, type PaletteSearch } from "./palette-results";

const projects = new Map([["p", "공용 도구"]]);
const sessions: Session[] = Array.from({ length: 220 }, (_, index) => ({
  key: `provider~session-${String(index).padStart(4, "0")}`,
  native: `session-${index}`,
  project: "p",
  workspace: "w",
  provider: "provider",
  title: `대화 ${index}`,
  updated: 220 - index,
  status: "idle",
  agent: "",
  attention: { known: true, permissions: 0, questions: 0 },
}));

describe("command palette destinations", () => {
  it("limits after matching and ranking, including on the first keystroke before the API answers", () => {
    expect(paletteResults(sessions, projects, "").sessions).toHaveLength(200);
    for (const s of sessions) {
      expect(paletteResults(sessions, projects, s.key).sessions[0]?.session.key).toBe(s.key);
    }
    expect(paletteResults(sessions, projects, "대화 219").sessions[0]?.session.key).toBe(sessions[219].key);
    expect(paletteResults(sessions, projects, "공용").sessions).toHaveLength(200);
  });

  it("keeps tasks, session metadata and indexed snippets without creating repeated destinations", () => {
    const a = sessions[213], b = sessions[214], c = sessions[215];
    const server: PaletteSearch = {
      items: [
        { kind: "session", id: a.key, project: "p", title: "stale title" },
        { kind: "task", id: "work", project: "p", session: b.key, title: "테스트 도구" },
        { kind: "task", id: "work2", project: "p", session: b.key, title: "같은 세션" },
      ],
      messages: [a, b, c, c].map((s) => ({ session: s.key, project: s.project, snippet: "본문" })),
    };
    const results = paletteResults([...sessions, a], projects, "검색 서버 전용", server);
    expect(results.sessions.map((r) => r.label)).toEqual([a.title]);
    expect(results.tasks.map((r) => r.label)).toEqual(["테스트 도구"]);
    expect(results.messages.map((r) => r.session)).toEqual([c]);
    expect(paletteFilter("다른 문구", " 맞춤 검색 ", ["맞춤 검색", "0.9"])).toBe(0.9);
    expect(paletteFilter("일반 명령", "일반")).toBeGreaterThan(0);
    expect(paletteFilter("다른 문구", "새 검색", ["이전", "1"])).toBe(0);
  });

  it("does not surface search rows from inaccessible, moved or archived sessions", () => {
    const a = sessions[0], b = { ...sessions[1], archived: true };
    const result = paletteResults([a, b], projects, "old", {
      items: [
        { kind: "project", id: "p", project: "p", title: "project" },
        { kind: "session", id: a.key, project: "p", title: "old", workspace: "wrong" },
        { kind: "session", id: a.key, project: "p", title: "old", provider: "wrong" },
        { kind: "task", id: "work", project: "p", session: b.key, title: "old" },
      ],
      messages: [{ session: "missing", project: "p", snippet: "old" }, { session: a.key, project: "wrong", snippet: "old" }],
    });
    expect(result).toEqual({ sessions: [], messages: [], tasks: [] });
  });
});

describe("tasks and notes in the command palette", () => {
  const task = (number: number, title: string, over: object = {}) => ({ ...baseTask, id: `t${number}`, number, title, project: "p", ...over });
  const note = { id: "n1", title: "로그인 규칙", author: "user" as const, editor: "user" as const, revision: 1, created: 1, updated: 9, links: [], project: "p" };
  const tasks = [
    task(1, "문서에서 로그인 설명 고치기", { updated: 5 }),
    task(2, "로그인 만료", { status: "done", updated: 9 }),
    task(3, "로그인 화면", { updated: 2 }),
    task(12, "배포"),
    task(21, "12월 정리"),
  ];
  const found = (query: string) => paletteWork(tasks, [note], query).map((h) => h.item.id);

  it("finds a task by its number and by the words of its title, what is open first", () => {
    expect(found("")).toEqual([]);
    expect(found("#12")).toEqual(["t12"]);
    expect(found("12")).toEqual(["t12", "t21"]);
    expect(found("로그인")).toEqual(["n1", "t3", "t2", "t1"]);
    expect(found("고치기 로그인")).toEqual(["t1"]);
  });

  it("lists only the first ones of many", () => {
    expect(paletteWork(Array.from({ length: 30 }, (_, i) => task(i, "반복")), [], "반복")).toHaveLength(8);
  });
});
