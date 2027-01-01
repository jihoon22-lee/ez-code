import { describe, expect, it } from "vitest";
import { buildSessionForest } from "./session-forest";
import { compareListed, type ListedSession } from "./session-list";
import { hasWords, inPlace, rowHeight, searchText, searchWords, shiftOf, sidebarRows, sortProjects, type SidebarContent, type SidebarRow } from "./sidebar-rows";
import type { Project } from "./types";

const project = (id: string, name: string, ...branches: string[]): Project =>
  ({ id, name, directory: `/work/${id}`, order: 0, workspaces: ["main", ...branches].map((branch, i) => ({ id: `${id}${i || ""}`, host: "h", directory: i ? `/trees/${branch}` : `/work/${id}`, branch })) }) as Project;
const pay = project("pay", "결제 서비스", "feat/retry");
const auth = project("auth", "사내 인증");
const docs = project("docs", "문서 포털");

const listed = (key: string, updated: number, over: Partial<ListedSession> = {}): ListedSession => ({ key: `o~${key}`, provider: "o", native: key, project: "pay", workspace: "pay", updated, ...over });
const retry = listed("retry", 90, { workspace: "pay1" });
const hook = listed("hook", 80);
const refund = listed("refund", 70);
const passkey = listed("passkey", 60, { project: "auth", workspace: "auth" });
const agent = listed("agent", 50, { parentNative: "hook" });
const deeper = listed("deeper", 40, { parentNative: "agent" });
const old = listed("old", 30, { archived: true });
const all = [retry, hook, refund, passkey, agent, deeper, old];

function rows(over: Partial<SidebarContent> & { sessions?: ListedSession[] } = {}): SidebarRow[] {
  const { sessions = all, archived = false } = over;
  return sidebarRows({
    projects: [pay, auth, docs],
    forest: buildSessionForest([...sessions].sort(compareListed).filter((s) => Boolean(s.archived) === archived)),
    archived,
    words: [],
    found: new Set(),
    pinned: {},
    folded: {},
    unfolded: {},
    tall: new Set(),
    ...over,
  });
}
/** Every row in a word or two. */
const read = (list: SidebarRow[]) =>
  list.map((row) =>
    row.kind === "pinned" ? "고정"
    : row.kind === "project" ? `${row.project.name}${row.folded ? ` (${row.count})` : ""}`
    : row.kind === "empty" ? `- ${row.text}`
    : `${"  ".repeat(row.depth)}${row.session.slice(2)}${row.branch && ` @${row.branch}`}${row.children && !row.unfolded ? ` +${row.below}` : ""}${row.lines === 2 ? " ." : ""}`,
  );

describe("the rows of the sidebar", () => {
  it("has the sessions of a Project newest first, whatever folder they work in", () => {
    expect(read(rows())).toEqual(["결제 서비스", "retry @feat/retry", "hook +2", "refund", "사내 인증", "passkey", "문서 포털", "- 세션 없음"]);
  });

  it("puts the Projects in the user's order, favorites first", () => {
    const of = (name: string, order: number, favorite = false) => ({ ...docs, name, order, favorite });
    expect(sortProjects([of("나", 1), of("다", 0), of("가", 1), of("라", 9, true)]).map((p) => p.name)).toEqual(["라", "다", "가", "나"]);
  });

  it("shows the sub-agents of a session in one line each, where the user unfolded them", () => {
    const tall = new Set([hook.key, agent.key, deeper.key]);
    expect(read(rows({ tall, unfolded: { [hook.key]: true } })).slice(2, 5)).toEqual(["hook .", "  agent +1", "refund"]);
    expect(read(rows({ tall, unfolded: { [hook.key]: true, [agent.key]: true } })).slice(2, 5)).toEqual(["hook .", "  agent", "    deeper"]);
  });

  it("counts the sessions of a folded Project and names them for their states", () => {
    const folded = rows({ folded: { pay: true, docs: true } });
    expect(read(folded)).toEqual(["결제 서비스 (3)", "사내 인증", "passkey", "문서 포털 (0)"]);
    expect(folded[0]).toMatchObject({ roots: [retry, hook, refund].map((s) => s.key).join("\n") });
    expect(rows()[0]).toMatchObject({ roots: "" });
  });

  it("puts the pinned sessions on top in the order of the list, and nowhere else", () => {
    const pinned = { [passkey.key]: true, [hook.key]: true };
    expect(read(rows({ pinned }))).toEqual(["고정", "hook +2", "passkey", "결제 서비스", "retry @feat/retry", "refund", "사내 인증", "- 고정한 세션만 있습니다", "문서 포털", "- 세션 없음"]);
    // A folded Project hides none of them and does not count them.
    expect(read(rows({ pinned, folded: { pay: true, auth: true } }))).toEqual(["고정", "hook +2", "passkey", "결제 서비스 (2)", "사내 인증 (0)", "문서 포털", "- 세션 없음"]);
    expect(rows({ pinned, folded: { pay: true } }).find((row) => row.kind === "project")).toMatchObject({ roots: [retry, refund].map((s) => s.key).join("\n") });
    // Its sub-agents are with it.
    expect(read(rows({ pinned, unfolded: { [hook.key]: true } })).slice(0, 4)).toEqual(["고정", "hook", "  agent +1", "passkey"]);
  });

  it("leaves a pinned sub-agent with the session that sent it", () => {
    expect(read(rows({ pinned: { [agent.key]: true } }))).toEqual(read(rows()));
  });

  it("keeps an archived session that is still pinned in its Project", () => {
    const pinned = { [old.key]: true };
    expect(read(rows({ pinned }))).toEqual(read(rows()));
    expect(read(rows({ pinned, archived: true }))).toEqual(["결제 서비스", "old", "사내 인증", "- 보관한 세션 없음", "문서 포털", "- 보관한 세션 없음"]);
  });

  it("does not show the sessions of a Project that is not registered", () => {
    const lost = listed("lost", 99, { project: "gone", workspace: "gone" });
    expect(read(rows({ sessions: [lost, passkey], pinned: { [lost.key]: true } }))).toEqual(["결제 서비스", "- 세션 없음", "사내 인증", "passkey", "문서 포털", "- 세션 없음"]);
  });
});

describe("a search", () => {
  const search = (query: string, found: ListedSession[], over: Partial<SidebarContent> = {}) =>
    read(rows({ words: searchWords(query), found: new Set(found.map((s) => s.key)), ...over }));

  it("shows what was found, also in a folded Project, and its Projects only", () => {
    expect(search("x", [refund], { folded: { pay: true } })).toEqual(["결제 서비스", "refund"]);
    expect(search("x", [])).toEqual([]);
  });

  it("shows a sub-agent below the sessions that lead to it", () => {
    expect(search("x", [deeper])).toEqual(["결제 서비스", "hook", "  agent", "    deeper"]);
  });

  it("shows of the pinned sessions those that were found", () => {
    const pinned = { [hook.key]: true, [passkey.key]: true };
    expect(search("x", [passkey, refund], { pinned })).toEqual(["고정", "passkey", "결제 서비스", "refund"]);
    expect(search("x", [passkey], { pinned })).toEqual(["고정", "passkey"]);
  });

  it("finds a Project without sessions by its name", () => {
    expect(search("포털 문서", [])).toEqual(["문서 포털", "- 세션 없음"]);
  });

  it("looks at all that a row shows or tells, for every word", () => {
    const session = { title: "재시도 간격 늘리기", workspace: "pay1", provider: "v2-267", model: "anthropic/claude-sonnet-4-5" };
    const text = searchText(session, pay, "OpenCode");
    for (const query of ["간격", "결제", "feat/", "RETRY", "opencode", "v2-267", "sonnet", "결제 간격", " 늘리기  opencode "]) {
      expect(hasWords(text, searchWords(query)), query).toBe(true);
    }
    for (const query of ["환불", "결제 환불", "main"]) expect(hasWords(text, searchWords(query)), query).toBe(false);
    // A folder name can be stored in parts, as macOS does.
    expect(hasWords("결제".normalize("NFD"), searchWords("결제"))).toBe(true);
    expect(searchWords("  ")).toEqual([]);
    expect(searchText({ ...session, model: undefined }, undefined, "OpenCode")).toBe("재시도 간격 늘리기\nOpenCode\nv2-267");
  });
});

describe("while the list is used", () => {
  it("keeps the order, and shows what the user did to a session", () => {
    const started = { ...refund, updated: 100 };
    const now = [listed("new", 120), started, retry, { ...hook, archived: true }];
    const held = inPlace([retry, hook, refund, passkey], now);
    expect(held.map((s) => s.key)).toEqual([retry.key, hook.key, refund.key]);
    expect(held[1]).toMatchObject({ archived: true });
    expect(held[2]).toMatchObject({ updated: 70 });
    expect(started.updated).toBe(100);
    // The same sessions are the same objects, so nothing is made again for them.
    expect(held[0]).toBe(retry);
  });
});

describe("the height of a row", () => {
  it("follows from its kind and its lines, and is enough for a finger", () => {
    const list = rows({ pinned: { [passkey.key]: true }, unfolded: { [hook.key]: true }, tall: new Set([retry.key]) });
    const heights = (touch: boolean) => list.map((row) => rowHeight(row, touch));
    expect(read(list)).toEqual(["고정", "passkey", "결제 서비스", "retry @feat/retry .", "hook", "  agent +1", "refund", "사내 인증", "- 고정한 세션만 있습니다", "문서 포털", "- 세션 없음"]);
    expect(heights(false)).toEqual([28, 32, 36, 50, 32, 28, 32, 36, 26, 36, 26]);
    expect(heights(true)).toEqual([32, 44, 48, 58, 44, 44, 44, 48, 32, 48, 32]);
  });
});

describe("where the rows in sight went", () => {
  // Heights with a mouse: 결제 36, retry 32, hook 32, refund 32, 인증 36, passkey 32, 문서 36, 없음 26.
  const before = rows();
  const top = 36 + 32; // hook is the first row in sight
  const bottom = top + 100; // hook, refund, 인증

  it("is nowhere when nothing above them changed", () => {
    expect(shiftOf(before, before, false, top, bottom)).toBe(0);
    expect(shiftOf(before, rows({ tall: new Set([passkey.key]) }), false, top, bottom)).toBe(0);
  });

  it("is as far as the rows above them grew, or a new one is high", () => {
    expect(shiftOf(before, rows({ tall: new Set([retry.key]) }), false, top, bottom)).toBe(18);
    expect(shiftOf(before, rows({ tall: new Set([retry.key]) }), true, 48 + 44, 48 + 44 + 100)).toBe(14);
    expect(shiftOf(before, rows({ sessions: [listed("new", 99), ...all] }), false, top, bottom)).toBe(32);
    expect(shiftOf(before, rows({ sessions: all.filter((s) => s !== retry) }), false, top, bottom)).toBe(-32);
  });

  it("does not follow the one that went to the top", () => {
    const started = all.map((s) => (s === hook ? { ...hook, updated: 100 } : s));
    // hook is above retry now: refund and 인증 stay where they are.
    expect(shiftOf(before, rows({ sessions: started }), false, top, bottom)).toBe(0);
  });

  it("is that of the first one when they went as many ways, and none when all are gone", () => {
    const swapped = all.map((s) => (s === refund ? { ...refund, updated: 85 } : s));
    expect(shiftOf(before, rows({ sessions: swapped }), false, top, top + 64)).toBe(32);
    expect(shiftOf(before, rows({ sessions: [passkey] }), false, top, top + 64)).toBe(0);
  });
});
