import { describe, expect, it } from "vitest";
import type { Session } from "./types";
import { baseTask } from "./wire-fixtures";
import { BEST_ROWS, paletteResults, paletteWork, rankPalette, type PaletteSearch, type PaletteText } from "./palette-results";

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

describe("the order of the command palette", () => {
  const row = (label: string, over: Partial<PaletteText> = {}): PaletteText => ({ id: label, label, ...over });
  const group = (id: string, ...rows: PaletteText[]) => ({ id, heading: id, rows });
  const order = (groups: Parameters<typeof rankPalette>[0], query: string) => rankPalette(groups, query).map((g) => [g.id, ...g.rows.map((r) => r.label)]);

  it("has the group with the best row first, and in it the best row", () => {
    const groups = [
      group("files", row("settings.ts", { score: 0.89 })),
      group("screens", row("예약"), row("설정", { about: "화면, 알림" })),
      group("sessions", row("설정 화면 정리"), row("다른 이야기")),
    ];
    expect(order(groups, " 설정 ")).toEqual([["screens", "설정"], ["sessions", "설정 화면 정리"], ["files", "settings.ts"]]);
    expect(order([group("tasks"), ...groups], "")).toEqual([["files", "settings.ts"], ["screens", "예약", "설정"], ["sessions", "설정 화면 정리", "다른 이야기"]]);
  });

  it("takes a row that is called just like the query for the best, in capitals or not", () => {
    const groups = [group("screens", row("GitHub")), group("sessions", row("github", { score: 1 }))];
    expect(order(groups, "github")).toEqual([["screens", "GitHub"], ["sessions", "github"]]);
  });

  it("finds a row by what is said about it and by words it does not show, after those that are called so", () => {
    const groups = [group("a", row("알림", { about: "푸시 알림" }), row("사용 내역", { words: "토큰" }), row("푸시 켜기")), group("b", row("결제", { place: "푸시 서버" }))];
    expect(order(groups, "푸시")).toEqual([["a", "푸시 켜기", "알림"]]);
    expect(order(groups, "토큰")).toEqual([["a", "사용 내역"]]);
  });

  it("keeps the order given among rows and groups that fit equally well", () => {
    const groups = [group("one", row("결제 둘"), row("결제 하나")), group("two", row("결제 셋"))];
    expect(order(groups, "결제")).toEqual([["one", "결제 둘", "결제 하나"], ["two", "결제 셋"]]);
  });

  it("puts what a long list has beside its best rows behind everything else", () => {
    const many = { ...group("sessions", ...Array.from({ length: BEST_ROWS + 2 }, (_, i) => row(`결제 ${i}`))), others: "그 밖의 세션" };
    const ranked = rankPalette([many, group("files", row("결제.md", { score: 0.89 }))], "결제");
    expect(ranked.map((g) => [g.heading, g.rows.length])).toEqual([["sessions", BEST_ROWS], ["files", 1], ["그 밖의 세션", 2]]);
    expect(rankPalette([many], "").map((g) => g.rows.length)).toEqual([BEST_ROWS + 2]);
  });
});
