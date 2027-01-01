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
const choose = async (label: string) => {
  const row = Array.from(document.querySelectorAll<HTMLElement>("[cmdk-item]")).find(n => n.textContent?.startsWith(label));
  expect(row, label).toBeTruthy();
  await click(row!);
  expect(useUI.getState().commandPaletteOpen).toBe(false);
};

it.each([
  ["새 에이전트 세션", { mainView: "draft" }],
  ["프로젝트 등록", { addProjectOpen: true }],
  ["전체 프로젝트", { mainView: "overview" }],
  ["작업 추가", { workDialog: { kind: "new" } }],
  ["작업과 메모 열기", { mainView: "work" }],
  ["응답 필요 열기", { attentionOpen: true }],
  ["실행 중인 세션 보기", { mainView: "collection", collection: "running" }],
  ["확인할 결과 보기", { mainView: "collection", collection: "review" }],
  ["Provider 관리", { mainView: "providers" }],
  ["사용량 보기", { mainView: "usage" }],
  ["예약 열기", { mainView: "schedules" }],
  ["진단 열기", { mainView: "diagnostics" }],
  ["설정 열기", { mainView: "settings", settingsPart: "" }],
  [project.name, { mainView: "draft", draftProjectId: project.id }],
] as const)("opens %s without writing or changing the sidebar search", async (label, expected) => {
  useUI.setState({ sidebarQuery: "일정" });
  await render(<CommandPalette />);
  await choose(label);
  expect(useUI.getState()).toMatchObject({ ...expected, sidebarQuery: "일정" });
  expect(writes()).toEqual([]);
});

const toolRows = () => Array.from(document.querySelectorAll("[cmdk-item]")).map((n) => n.textContent ?? "").filter((t) => t.startsWith("도구: "));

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
  expect(document.body.textContent).not.toContain("src/지연.ts");
  act(() => { list.dispatchEvent(new PointerEvent("pointerup", { bubbles: true })); });
  await act(async () => { await vi.advanceTimersByTimeAsync(10); });
  expect(document.body.textContent).toContain("대화 색인 1/2");
  expect(document.body.textContent).toContain("지연 기록");
  await choose("src/지연.ts");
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
    expect(get('[cmdk-item][data-value*="점검.md"]').textContent).toContain(project.directory);
    await select("프로젝트 필터", "second");
    expect(document.body.textContent).not.toContain("점검.md");
    await tick();
    expect(calls.at(-1)?.url).toContain("project=second");
    await select("검색할 작업 경로", "docs");
    await tick();
    await act(async () => { late.resolve(new Response("stale", { status: 503 })); });
    expect(document.body.textContent).not.toContain("stale");
    expect(get('[cmdk-item][data-value*="점검.md"]').textContent).toContain("/compare/docs");
    expect(document.querySelectorAll('[cmdk-item][data-value*="점검 노트"]')).toHaveLength(1);
    expect(get('[cmdk-item][data-value*="점검 노트"]').textContent).toContain("비교 자료");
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
  expect(document.querySelectorAll('[cmdk-item][data-value*="needle.txt"]')).toHaveLength(1);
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
