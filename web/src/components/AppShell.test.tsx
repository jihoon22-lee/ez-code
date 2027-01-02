// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, project, session } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import { useAppStore, connectEventStream, disconnectEventStream } from "../store/app-store";
import { useUI } from "../store/ui-store";
import { workspaceGit, type GitChange } from "../store/workspace-git";
import { AppShell } from "./AppShell";

const device = vi.hoisted(() => ({ desktop: true }));
vi.mock("../ui/use-is-desktop", () => ({ useIsDesktop: () => device.desktop }));
vi.mock("../store/app-store", async (original) => ({
  ...(await original<typeof import("../store/app-store")>()),
  connectEventStream: vi.fn(), disconnectEventStream: vi.fn(),
}));

// Istanbul instruments each lazy module on its first import. Get that
// compilation out of the interaction timeout while still mounting the
// real lazy views only when the user navigates to them.
await Promise.all([
  import("./SessionWorkspace"), import("./RightSidebar"), import("./modals/CommandPalette"),
  import("./modals/AttentionModal"), import("./tools/TerminalPanel"), import("./tools/GitPanel"),
]);

let changes: GitChange[] = [];
const { button, click, get, render, writes } = componentFixture(({ url }) => {
  if (url.includes("/messages?")) return { messages: [] };
  if (url.endsWith("/surfaces")) return { surfaces: [] };
  if (url.endsWith("/checkpoints")) return { checkpoints: [] };
  if (url.endsWith("/terminals")) return { items: [] };
  if (url.endsWith("/git")) return { available: true, branch: "main", changes };
  if (url.endsWith("/seen")) return {};
  if (url.includes("/api/work?")) return { projects: {} };
});
beforeEach(() => {
  device.desktop = true;
  vi.clearAllMocks();
  useAppStore.setState({ authState: "authenticated" });
  useUI.setState({ mainView: "overview", leftSidebarOpen: true, rightSidebarOpen: false });
});
const settle = async () => act(async () => { await vi.dynamicImportSettled(); });
const navigation = () => get("nav[aria-label='모바일 하단 탐색']");

it("distinguishes a pending connection, a retryable error and a browser that needs pairing", async () => {
  const retry = vi.fn();
  useAppStore.setState({ authState: "checking", bootstrap: retry });
  await render(<AppShell />);
  expect(document.body.textContent).toContain("연결 확인 중");
  act(() => useAppStore.setState({ bootstrapError: "연결 대기" }));
  await click("다시 연결");
  expect(retry).toHaveBeenCalledOnce();
  act(() => useAppStore.setState({ authState: "unauthenticated" }));
  expect(get("h1").textContent).toContain("로컬 브라우저 연결");
  expect(disconnectEventStream).toHaveBeenCalled();
  expect(connectEventStream).not.toHaveBeenCalled();
  expect(writes()).toEqual([]);
});

it("restores a session and returns to the overview without changing the user's sidebar filter", async () => {
  useUI.getState().openSession(session.key);
  await render(<AppShell />);
  await settle();
  expect(connectEventStream).toHaveBeenLastCalledWith([session.key]);
  expect(get("[data-session-key]").getAttribute("data-session-key")).toBe(session.key);
  await click("찾기");
  const filter = get<HTMLInputElement>('[aria-label="프로젝트와 세션 찾기"]');
  await input(filter, "점검");
  await click("ez-code, 전체 프로젝트로 이동");
  expect(useUI.getState().mainView).toBe("overview");
  expect(connectEventStream).toHaveBeenLastCalledWith([]);
  expect(filter.value).toBe("점검");
  await click("찾기 끝내기");
  expect(useUI.getState().sidebarQuery).toBe("");
  await click("새 세션");
  expect(useUI.getState().mainView).toBe("draft");
  await click("ez-code, 전체 프로젝트로 이동");
  expect(document.title).toBe("ez-code");
});

it("keeps the tools in the project when a session goes with its worktree, and on a screen without a session", async () => {
  const made = { id: "t", directory: "/trees/pay", branch: "task/1" };
  const pay = { ...project, id: "pay", name: "결제", directory: "/pay", workspaces: [{ id: "m", directory: "/pay", branch: "main" }, made] } as typeof project;
  const here = { ...session, project: "pay", workspace: made.id };
  const place = () => get("[data-tools-place]");
  useAppStore.setState({ projects: [project, pay], ...sessionState([here]) });
  useUI.setState({ rightSidebarOpen: true, rightTab: "git" });
  useUI.getState().openSession(here.key);
  await render(<AppShell />);
  await settle();
  expect(place().querySelector("select")?.value).toBe(made.id);
  await click("ez-code, 전체 프로젝트로 이동");
  expect(place().textContent).toContain("결제");
  expect(place().querySelector("select")?.value).toBe(made.id);
  act(() => useUI.getState().openSession(here.key));
  // The session is told of first, then the worktree.
  act(() => useAppStore.getState().removeSessionLocal(here.key));
  expect(useUI.getState().mainView).toBe("overview");
  expect(place().querySelector("select")?.value).toBe(made.id);
  act(() => useAppStore.setState({ projects: [project, { ...pay, workspaces: [pay.workspaces[0]] }] }));
  await settle();
  expect(place().textContent).toBe("결제main · pay");
});

it("keeps shell shortcuts away from a focused terminal and discards an obsolete tools scope", async () => {
  useUI.setState({ toolsScope: { projectId: "missing", workspaceId: "elsewhere", forKey: "" } });
  await render(<AppShell />);
  expect(useUI.getState().toolsScope).toBeNull();
  const ctrl = { ctrlKey: true };
  expect((await key(window, "b", ctrl)).defaultPrevented).toBe(true);
  expect(useUI.getState().leftSidebarOpen).toBe(false);
  await click("좌측 사이드바 전환");
  expect(useUI.getState().leftSidebarOpen).toBe(true);
  const terminal = document.createElement("textarea");
  terminal.className = "xterm";
  document.body.append(terminal);
  try {
    terminal.focus();
    expect((await key(terminal, "k", ctrl)).defaultPrevented).toBe(false);
    expect(useUI.getState().commandPaletteOpen).toBe(false);
    expect((await key(terminal, "b", ctrl)).defaultPrevented).toBe(false);
    expect(useUI.getState().leftSidebarOpen).toBe(true);
  } finally {
    terminal.remove();
  }
  await key(window, "k", ctrl);
  await settle();
  expect(useUI.getState().commandPaletteOpen).toBe(true);
  expect(get<HTMLInputElement>('input[placeholder*="대화 내용"]').value).toBe("");
  act(() => useUI.getState().setCommandPaletteOpen(false));
  await key(window, "j", ctrl);
  await settle();
  expect(useUI.getState().rightSidebarOpen).toBe(true);
  await click("우측 도구");
  expect(useUI.getState().rightSidebarOpen).toBe(false);
});

it("moves a phone between the drawer, tools and conversation without losing its session", async () => {
  device.desktop = false;
  useUI.getState().openSession(session.key);
  await render(<AppShell />);
  await settle();
  const choose = (label: string) => click(button(label, navigation()));
  await choose("세션");
  expect(get("#mobile-drawer-title").textContent).toContain("프로젝트와 세션");
  await key(button("사이드바 닫기"), "Escape");
  expect(useUI.getState().mobileNavOpen).toBe(false);
  await choose("세션");
  await click("사이드바 닫기");
  await choose("변경");
  await settle();
  const sheet = get('[aria-label="작업 경로 도구"]');
  expect(useUI.getState()).toMatchObject({ mobileToolsOpen: true, rightTab: "git" });
  await key(sheet, "Escape");
  expect(useUI.getState()).toMatchObject({ mobileToolsOpen: false, mainView: "session" });
  expect(sheet.hasAttribute("inert")).toBe(true);
  await choose("터미널");
  await settle();
  expect(useUI.getState().rightTab).toBe("terminal");
  expect(sheet.hasAttribute("inert")).toBe(false);
  await choose("대화");
  expect(useUI.getState()).toMatchObject({ mobileToolsOpen: false, mainView: "session" });
  expect(connectEventStream).toHaveBeenLastCalledWith([session.key]);
  await choose("응답 필요");
  await settle();
  expect(useUI.getState().attentionOpen).toBe(true);
});

it("says on a phone how many files have changed where the tool looks", async () => {
  device.desktop = false;
  changes = [{ path: "a.go", status: "modified" }, { path: "b.go", status: "untracked" }];
  await act(async () => workspaceGit.reload("w"));
  useUI.getState().openSession(session.key);
  await render(<AppShell />);
  await settle();
  const tool = Array.from(navigation().querySelectorAll("button")).find((b) => b.textContent?.startsWith("변경"))!;
  expect(tool.textContent).toBe("변경 2커밋하지 않은 파일 2개");
  expect(tool.querySelector("[aria-hidden=true]:not(svg)")!.textContent).toBe(" 2");
  changes = [];
  await act(async () => workspaceGit.reload("w"));
  expect(tool.textContent).toBe("변경");
});

it("disables both workspace tools on a phone before the first registration", async () => {
  device.desktop = false;
  useAppStore.setState({ projects: [] });
  await render(<AppShell />);
  for (const label of ["변경", "터미널"]) expect(button(label, navigation()).disabled).toBe(true);
  act(() => useAppStore.setState({ projects: [project] }));
  expect(button("변경", navigation()).disabled).toBe(false);
});
