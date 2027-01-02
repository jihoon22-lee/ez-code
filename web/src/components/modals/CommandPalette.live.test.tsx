// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, project, session, type Call } from "../../../tests/component-fixture";
import { sessionState } from "../../../tests/session-state";
import { useAppStore } from "../../store/app-store";
import { PANE_TERMS } from "../../lib/pane-terms";
import { SCOPED_SURFACES_FEATURE } from "../../lib/scoped-surfaces";
import { TOOLS } from "../../lib/tools";
import { useUI } from "../../store/ui-store";
import { useWorkStore } from "../../store/work";
import { CommandPalette } from "./CommandPalette";

const device = vi.hoisted(() => ({ desktop: true }));
vi.mock("../../ui/use-is-desktop", () => ({ useIsDesktop: () => device.desktop }));
let response: (req: Call) => unknown;
const { render, click, get, calls, writes } = componentFixture(req => response(req));

beforeEach(() => {
  device.desktop = true;
  useUI.getState().openSession(session.key);
  useUI.setState({ commandPaletteOpen: true, rightSidebarOpen: false, terminalDockedBottom: false });
  response = () => undefined;
});
const query = () => get<HTMLInputElement>("[cmdk-input]");
const items = () => Array.from(document.querySelectorAll<HTMLElement>("[cmdk-item]"));
const rows = () => items().map((n) => n.textContent ?? "");
const found = (words: string) => items().filter((n) => n.textContent?.includes(words));
const choose = async (label: string) => {
  const row = items().find(n => n.textContent?.startsWith(label));
  expect(row, label).toBeTruthy();
  await click(row!);
  expect(useUI.getState().commandPaletteOpen).toBe(false);
};

// Each with the Daemon's features left out: those the Gateway requires are not asked for here.
it.each([
  ["새 세션", { mainView: "draft" }],
  ["프로젝트 등록", { addProjectOpen: true }],
  ["작업 추가", { workDialog: { kind: "new" } }],
  ["스니펫 관리", { snippetsOpen: true }],
  ["전체 프로젝트", { mainView: "overview" }],
  ["응답 필요", { attentionOpen: true }],
  ["실행 중", { mainView: "collection", collection: "running" }],
  ["확인할 결과", { mainView: "collection", collection: "review" }],
  ["작업과 메모", { mainView: "work" }],
  ["예약", { mainView: "schedules" }],
  ["사용량", { mainView: "usage", usageOf: { projects: [] } }],
  ["진단", { mainView: "diagnostics" }],
  ["Provider 관리", { mainView: "providers" }],
  ["설정", { mainView: "settings", settingsPart: "" }],
  ["프로젝트 설정", { mainView: "project", projectShown: { id: project.id, part: "" } }],
  [project.name, { mainView: "draft", draftProjectId: project.id }],
] as const)("opens %s without writing or changing the sidebar search", async (label, expected) => {
  useAppStore.setState({ features: [] });
  useUI.setState({ sidebarQuery: "일정" });
  await render(<CommandPalette />);
  await choose(label);
  expect(useUI.getState()).toMatchObject({ ...expected, sidebarQuery: "일정" });
  expect(writes()).toEqual([]);
});

it("gives the focus back to the field it was opened from", async () => {
  useUI.setState({ commandPaletteOpen: false });
  await render(<><textarea /><CommandPalette /></>);
  const field = get("textarea");
  field.focus();
  await act(async () => useUI.setState({ commandPaletteOpen: true }));
  expect(document.activeElement).toBe(query());
  await key(query(), "Escape");
  await vi.waitFor(() => expect(document.activeElement).toBe(field));
});

it.each([
  ["테마", "설정: 화면", { mainView: "settings", settingsPart: "display" }],
  ["푸시", "설정: 알림", { mainView: "settings", settingsPart: "notify" }],
  ["프리셋", "설정: 에이전트", { mainView: "settings", settingsPart: "agents" }],
  ["Enterprise", "설정: GitHub", { mainView: "settings", settingsPart: "github" }],
  ["로그아웃", "설정: 연결된 브라우저", { mainView: "settings", settingsPart: "browsers" }],
  ["업데이트", "설정: 앱", { mainView: "settings", settingsPart: "app" }],
  ["즐겨찾기", "프로젝트 설정: 기본", { mainView: "project", projectShown: { id: project.id, part: "basic" } }],
  ["경로 추가", "프로젝트 설정: 작업 경로", { mainView: "project", projectShown: { id: project.id, part: "paths" } }],
  ["묻지 않고", "프로젝트 설정: 승인과 접근", { mainView: "project", projectShown: { id: project.id, part: "access" } }],
  ["준비 명령", "프로젝트 설정: 준비 명령과 검사", { mainView: "project", projectShown: { id: project.id, part: "commands" } }],
  ["자동 조회", "프로젝트 설정: GitHub", { mainView: "project", projectShown: { id: project.id, part: "github" } }],
  ["등록 해제", "프로젝트 설정: 등록 해제", { mainView: "project", projectShown: { id: project.id, part: "remove" } }],
] as const)("finds by %s the part of the settings that has it", async (words, label, expected) => {
  await render(<CommandPalette />);
  expect(rows().some((text) => text.startsWith("설정: ") || text.startsWith("프로젝트 설정: "))).toBe(false);
  await input(query(), words);
  await choose(label);
  expect(useUI.getState()).toMatchObject(expected);
});

it("finds the settings of the project the search is limited to", async () => {
  const other = { ...project, id: "second", name: "비교 자료" };
  useAppStore.setState({ projects: [project, other] });
  await render(<CommandPalette />);
  await input(query(), "프로젝트 설정");
  await act(async () => {
    const filter = get<HTMLSelectElement>('[aria-label="프로젝트 필터"]');
    filter.value = "second";
    filter.dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(document.body.textContent).toContain("프로젝트 설정 · 비교 자료");
  await choose("프로젝트 설정: 기본");
  expect(useUI.getState().projectShown).toEqual({ id: "second", part: "basic" });
});

it("keeps a command that is called like the query on top and chosen when files and sessions arrive", async () => {
  vi.useFakeTimers();
  response = ({ url }) => url.includes("mode=name") ? { matches: [{ path: "docs/프로젝트 등록.md" }] } : url.startsWith("/api/search?")
    ? { items: [], messages: [{ session: session.key, project: project.id, snippet: "프로젝트 등록은 여기서" }] } : undefined;
  await render(<CommandPalette />);
  await input(query(), "프로젝트 등록");
  await act(async () => { await vi.advanceTimersByTimeAsync(220); });
  expect(rows().some((text) => text.startsWith("프로젝트 등록.md"))).toBe(true);
  expect(rows()[0]).toMatch(/^프로젝트 등록로컬 폴더/);
  expect(get('[cmdk-item][aria-selected="true"]').textContent).toMatch(/^프로젝트 등록로컬 폴더/);
  await key(query(), "Enter");
  expect(useUI.getState()).toMatchObject({ commandPaletteOpen: false, addProjectOpen: true });
});

const toolRows = () => rows().filter((t) => t.startsWith("도구: "));

it("chooses what stands on top, until the user chooses another row", async () => {
  vi.useFakeTimers();
  // Its letters are all there, one here and one there.
  useAppStore.setState(sessionState([{ ...session, title: "Refactor the payment entry" }]));
  response = ({ url }) => url.includes("mode=name") ? { matches: [{ path: "src/retry.ts" }] } : url.startsWith("/api/search?") ? { items: [], messages: [] } : undefined;
  await render(<CommandPalette />);
  const chosen = () => get('[cmdk-item][aria-selected="true"]');
  const answers = () => act(async () => { await vi.advanceTimersByTimeAsync(220); });

  await input(query(), "retry");
  expect(chosen().textContent).toContain("Refactor the payment entry");
  await answers();
  expect(rows().map((text) => text.slice(0, 8))).toEqual(["retry.ts", "Refactor"]);
  expect(chosen().textContent).toBe("retry.tssrc");
  expect(query().getAttribute("aria-activedescendant")).toBe(chosen().id);

  await input(query(), "retr");
  await key(query(), "ArrowDown");
  await answers();
  expect(rows()[0]).toBe("retry.tssrc");
  expect(chosen().textContent).toContain("Refactor the payment entry");
  await key(query(), "Enter");
  expect(useUI.getState()).toMatchObject({ commandPaletteOpen: false, mainView: "session" });
  expect(useUI.getState().fileTarget).toBeFalsy();
});

it("opens every tool there is by the name of its row, in the phone overlay, and keeps the conversation", async () => {
  device.desktop = false;
  useAppStore.setState({ features: [SCOPED_SURFACES_FEATURE, "opencode-media-v2"] });
  await render(<CommandPalette />);
  for (const t of TOOLS) {
    act(() => useUI.setState({ commandPaletteOpen: true, mobileToolsOpen: false }));
    await choose(`도구: ${t.label} 열기`);
    expect(useUI.getState()).toMatchObject({ rightTab: t.id, mobileToolsOpen: true, mainView: "session" });
  }
  act(() => useAppStore.setState({ features: [] }));
  act(() => useUI.setState({ commandPaletteOpen: true }));
  expect(toolRows().join()).not.toMatch(/Surface|미디어/);
});

it.each([
  ["파일 탐색기", "파일"], ["Git 변경", "변경"], ["Diff", "변경"], ["GitHub 이슈", "GitHub"], ["토큰 사용량", "사용량"],
  ["부하", "사용량"], ["Skill", "확장"], ["MCP", "확장"],
])("finds a tool by %s too", async (words, label) => {
  await render(<CommandPalette />);
  await input(query(), words);
  expect(toolRows()[0]).toContain(`도구: ${label} 열기`);
});

it("keeps the split, theme and CPU preferences when the palette is reopened", async () => {
  const second = { ...session, key: "fixture~ses_2", native: "ses_2", title: "다음" };
  useAppStore.setState(sessionState([session, second]));
  useUI.setState({ theme: "dark", reducedMotion: false });
  const reopen = () => act(() => useUI.getState().setCommandPaletteOpen(true));
  await render(<CommandPalette />);
  await choose("라이트 테마로 전환");
  expect(useUI.getState().theme).toBe("light");
  reopen();
  await choose("CPU 절약 모드 켜기");
  expect(useUI.getState().reducedMotion).toBe(true);
  reopen();
  await choose(PANE_TERMS.toggleSplit);
  expect(useUI.getState().layout.right).toBeTruthy();
  reopen();
  await choose(PANE_TERMS.closeSplit);
  expect(useUI.getState().layout.right).toBeFalsy();
  expect(useUI.getState().layout.left.tabs).toContain(session.key);
});

it("holds network hits during pointer selection, then resolves the file in the focused workspace", async () => {
  vi.useFakeTimers();
  const delayed = pending<unknown>();
  response = ({ url }) => url.includes("mode=name") ? delayed.promise : url.startsWith("/api/search?")
    ? { messages: [{ session: session.key, project: project.id, snippet: "지연 기록" }], messageCoverage: { complete: 1, sessions: 2, characters: 4000 } }
    : undefined;
  await render(<CommandPalette />);
  await input(query(), "지연");
  const list = get("[cmdk-list]");
  act(() => { list.dispatchEvent(new PointerEvent("pointerdown", { button: 0, bubbles: true })); });
  await act(async () => { await vi.advanceTimersByTimeAsync(200); });
  await act(async () => { delayed.resolve({ matches: [{ path: "src/지연.ts" }] }); });
  expect(found("지연.ts")).toHaveLength(0);
  act(() => { list.dispatchEvent(new PointerEvent("pointerup", { bubbles: true })); });
  await act(async () => { await vi.advanceTimersByTimeAsync(10); });
  expect(document.body.textContent).toContain("대화 색인 1/2");
  expect(document.body.textContent).toContain("지연 기록");
  expect(found("지연.ts")[0].textContent).toBe("지연.tssrc");
  await choose("지연.ts");
  expect(useUI.getState().fileTarget).toMatchObject({ path: "src/지연.ts", workspaceId: session.workspace });
  expect(calls.filter(c => c.url.includes("/search?"))).toHaveLength(2);
});

it("draws an answer as it arrives, so that no press can come before the rows move", async () => {
  vi.useFakeTimers();
  const delayed = pending<unknown>();
  response = ({ url }) => url.startsWith("/api/search?") ? delayed.promise : url.includes("mode=name") ? { matches: [] } : undefined;
  await render(<CommandPalette />);
  await input(query(), "지연");
  await act(async () => { await vi.advanceTimersByTimeAsync(200); });
  await act(async () => {
    const drawn = new Promise<string>((resolve) => {
      new MutationObserver(() => resolve("drawn")).observe(document.body, { childList: true, subtree: true, characterData: true });
    });
    delayed.resolve({ messages: [], messageCoverage: { complete: 1, sessions: 2, characters: 4000 } });
    // React would draw it when this act() is over, which stands for a later task.
    await Promise.race([drawn, vi.advanceTimersByTimeAsync(0)]);
    expect(document.body.textContent).toContain("대화 색인 1/2");
  });
});

it("opens the chosen session in the other pane when the selection carries the modifier", async () => {
  const openSession = vi.fn();
  useUI.setState({ openSession });
  await render(<CommandPalette />);
  await key(window, "Control", { ctrlKey: true });
  await choose(session.title);
  expect(openSession).toHaveBeenCalledWith(session.key, "other");
});

const tick = () => act(async () => { await vi.advanceTimersByTimeAsync(220); });

it("switches files, notes and the path actually opened together, dropping a late previous error", async () => {
  vi.useFakeTimers();
  const late = pending<unknown>();
  const other = { ...project, id: "second", name: "비교 자료", directory: "/compare", workspaces: [
    { id: "alt", directory: "/compare", host: "local" }, { id: "docs", directory: "/compare/docs", host: "local" },
  ] };
  useAppStore.setState({ projects: [project, other] });
  const work = useWorkStore.getState();
  const note = { id: "first-note", title: "점검 노트", project: project.id, updated: 1, created: 1, revision: 1, links: [], author: "user", editor: "user" } as const;
  useWorkStore.setState({ notes: [{ ...note, links: [] }, { ...note, id: "other-note", project: "second", links: [] }] });
  response = ({ url }) => url.startsWith("/api/search") ? { items: [], messages: [] }
    : url.includes("/alt/") ? late.promise : { matches: [{ path: "점검.md" }] };
  try {
    await render(<CommandPalette />);
    await input(query(), "점검");
    await tick();
    const select = async (label: string, id: string) => act(async () => {
      const node = get<HTMLSelectElement>(`[aria-label="${label}"]`);
      node.value = id;
      node.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(found("점검.md")).toHaveLength(1);
    expect(document.body.textContent).toContain(`${project.name} · ${project.directory}`);
    await select("프로젝트 필터", "second");
    expect(found("점검.md")).toHaveLength(0);
    await tick();
    expect(calls.at(-1)?.url).toContain("project=second");
    await select("검색할 작업 경로", "docs");
    await tick();
    await act(async () => { late.resolve(new Response("stale", { status: 503 })); });
    expect(document.body.textContent).not.toContain("stale");
    expect(get<HTMLSelectElement>('[aria-label="검색할 작업 경로"]').value).toBe("docs");
    expect(found("점검 노트")).toHaveLength(1);
    expect(found("점검 노트")[0].textContent).toContain("비교 자료");
    await choose("점검.md");
    expect(useUI.getState().fileTarget).toMatchObject({ workspaceId: "docs", path: "점검.md" });
    expect(useUI.getState().toolsScope?.projectId).toBe("second");
  } finally {
    act(() => useWorkStore.setState(work, true));
  }
});

it("counts Unicode code points and waits for an IME commit before remote search", async () => {
  vi.useFakeTimers();
  response = ({ url }) => url.includes("mode=name") ? { matches: [] } : { items: [] };
  await render(<CommandPalette />);
  for (const word of ["앱", "🚀"]) {
    await input(query(), word);
    await tick();
    expect(document.body.textContent).toContain("두 글자부터");
  }
  await act(async () => { query().dispatchEvent(new CompositionEvent("compositionstart", { bubbles: true })); });
  await input(query(), "앱을");
  await tick();
  expect(calls.filter((r) => r.url.includes("/search?"))).toHaveLength(0);
  await act(async () => { query().dispatchEvent(new CompositionEvent("compositionend", { bubbles: true })); });
  await tick();
  expect(calls.filter((r) => r.url.includes("/search?"))).toHaveLength(2);
});

it("shows loading and failed sources, preserves successful hits and retries one source at a time", async () => {
  vi.useFakeTimers();
  let failFiles = true;
  let failIndex = true;
  response = ({ url }) => url.includes("mode=name")
    ? failFiles ? new Response("목록 실패", { status: 503 }) : { matches: [{ path: "needle.txt" }], truncated: true }
    : failIndex ? new Response("읽기 지연", { status: 503 }) : { items: [], messages: [] };
  await render(<CommandPalette />);
  await input(query(), "needle");
  expect(document.body.textContent).toContain("검색 중");
  await tick();
  expect(document.body.textContent).toContain("파일 검색 실패");
  expect(document.body.textContent).toContain("세션·대화 검색 실패");
  expect(document.body.textContent).not.toContain("일치하는 항목이 없습니다");
  failFiles = false;
  await click("파일 다시 검색");
  await tick();
  expect(calls.filter((c) => c.url.startsWith("/api/search?"))).toHaveLength(1);
  expect(document.body.textContent).toContain("needle.txt");
  expect(document.body.textContent).toContain("일부만 표시");
  failIndex = false;
  await click("세션·대화 다시 검색");
  await tick();
  expect(calls.filter((c) => c.url.includes("mode=name"))).toHaveLength(2);
  expect(found("needle.txt")).toHaveLength(1);
  await choose("needle.txt");
});

it("restores the query and filters when returning to the results", async () => {
  vi.useFakeTimers();
  useUI.getState().setCommandPaletteOpen(true, { query: "미발견항목xyz", project: project.id, period: "7d" });
  response = ({ url }) => url.includes("mode=name") ? { matches: null } : { items: [] };
  await render(<CommandPalette />);
  await tick();
  expect(query().value).toBe("미발견항목xyz");
  expect(calls.some((r) => r.url.includes("project=p") && r.url.includes("from="))).toBe(true);
  expect(document.body.textContent).toContain("일치하는 항목이 없습니다");
});
