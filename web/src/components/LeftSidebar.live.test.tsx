// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, project, provider, session } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import { useAppStore } from "../store/app-store";
import { editorBuffers } from "../store/editor-buffers";
import { useProgressStore } from "../store/progress";
import { useToasts } from "../store/toast-store";
import { getFocusedSessionKey, useUI } from "../store/ui-store";
import { LeftSidebar } from "./LeftSidebar";

const extra = { id: "t", host: "h", directory: "/topic", branch: "feat" };
const team = { ...project, workspaces: [...project.workspaces, extra] };
const notes = { ...project, id: "n", name: "기록", directory: "/n", order: 2,
  workspaces: [{ id: "wn", host: "h", directory: "/n", branch: "main" }] };
const child = { ...session, native: "child", key: "fixture~child", parentNative: session.native, title: "작은 일" };
const topic = { ...session, native: "topic", key: "fixture~topic", title: "다음 작업", workspace: "t" };
const archive = { ...session, native: "arch", key: "fixture~arch", title: "끝난 일", archived: true };
const other = { ...session, native: "n", key: "fixture~n", title: "기록 보완", project: "n", workspace: "wn" };
const { render, get, click, button, writes } = componentFixture(() => ({}));
beforeEach(() => {
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(750);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(300);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(40);
  editorBuffers.retain(["other"]);
  useAppStore.setState({ projects: [notes, team], ...sessionState([session, child, topic, archive, other]),
    providers: [{ ...provider, capabilities: { ...provider.capabilities, manageSessions: true } }] });
});
const show = (mobile = false) => render(<LeftSidebar mobile={mobile} />);
const ui = useUI.getState;
const field = () => get<HTMLInputElement>("[aria-label='프로젝트와 세션 찾기']");
const rows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-sidebar-session]"), (n) => n.dataset.sidebarSession);
const row = (key: string) => get("[data-sidebar-session='" + key + "']");
async function menu(label: string, item: string) {
  await act(async () => { button(label + " 메뉴").dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 })); });
  const found = Array.from(document.querySelectorAll<HTMLElement>("[role=menuitem]")).find((el) => el.textContent?.startsWith(item));
  expect(found, item).toBeTruthy();
  return found!;
}

it("keeps several projects expanded and finds a child through its parent in the current partition", async () => {
  ui().openSession(session.key);
  await show();
  expect(rows()).toEqual([session.key, topic.key, other.key]);
  await click("서브에이전트 1개 펼치기");
  expect(rows()).toContain(child.key);
  await click("서브에이전트 1개 접기");
  await click("찾기");
  expect(document.activeElement).toBe(field());
  await input(field(), "작은 일");
  expect(rows()).toEqual([session.key, child.key]);
  expect(button("서브에이전트 1개 접기").disabled).toBe(true);
  await click("보관한 세션 보기");
  expect(rows()).toHaveLength(0);
  expect(field().value).toBe("작은 일");
  expect(getFocusedSessionKey(ui())).toBe(session.key);
  await click("찾기 끝내기");
  expect(rows()).toEqual([archive.key]);
  expect(document.activeElement).toBe(button("찾기"));
  // What the list shows is not changed by what the rest of the screen shows,
  // and it says so for as long as it holds.
  await click("전체 프로젝트");
  expect(ui()).toMatchObject({ mainView: "overview", sidebarFilter: "archived" });
  expect(document.body.textContent).toContain("보관한 세션만 보는 중");
  await click("끄기");
  expect(ui().mainView).toBe("overview");
  expect(rows()).toEqual([session.key, topic.key, other.key]);
});

it("ends a search with Esc and leaves the drawer of a phone open", async () => {
  await show(true);
  await click("찾기");
  await input(field(), "점검");
  expect(rows()).toEqual([session.key]);
  // The keys that finish a Korean syllable are the input method's.
  expect((await key(field(), "Escape", { isComposing: true })).defaultPrevented).toBe(false);
  expect(field().value).toBe("점검");
  expect((await key(field(), "Escape")).defaultPrevented).toBe(true);
  expect(document.querySelector("[aria-label='프로젝트와 세션 찾기']")).toBeNull();
  expect(rows()).toHaveLength(3);
});

it("shows a pinned session at the top and not in its Project as well", async () => {
  ui().togglePinSession(topic.key);
  await show();
  expect(rows()).toEqual([topic.key, session.key, other.key]);
  expect(document.body.textContent!.indexOf("고정")).toBeLessThan(document.body.textContent!.indexOf(team.name));
  await click(team.name);
  expect(rows()).toEqual([topic.key, other.key]);
  expect(button(team.name).getAttribute("aria-expanded")).toBe("false");
  expect(button(team.name).textContent).toBe(team.name + "1");
  await click(await menu(topic.title, "고정 해제"));
  expect(rows()).toEqual([other.key]);
  expect(document.body.textContent).not.toContain("고정");
});

it("shows a sub-agent of a pinned session without unfolding its Project", async () => {
  ui().togglePinSession(session.key);
  ui().toggleProjectCollapsed("p");
  await show();
  expect(rows()).toEqual([session.key, other.key]);
  await act(async () => ui().revealInSidebar(child.key));
  expect(rows()).toEqual([session.key, child.key, other.key]);
  expect(row(child.key).className).toContain("ring-2");
  expect(ui().collapsedProjects.p).toBe(true);
  // Without the pin it is in its Project, which has to be unfolded for it.
  ui().togglePinSession(session.key);
  await act(async () => ui().revealInSidebar(child.key));
  expect(rows()).toEqual([session.key, child.key, topic.key, other.key]);
});

it("keeps the order and the heights of the rows while the pointer is on them", async () => {
  vi.useFakeTimers();
  await show();
  const height = (key: string) => (row(key).closest("[data-index]") as HTMLElement).style.height;
  const point = (x: number) => act(async () => { row(session.key).dispatchEvent(new PointerEvent("pointermove", { bubbles: true, pointerType: "mouse", clientX: x, clientY: 9 })); });
  await point(1);
  await act(async () => {
    useProgressStore.setState({ places: { [topic.key]: { group: "working", at: 1 } } });
    useAppStore.getState().upsertSession({ ...topic, status: "running", updated: 900 });
  });
  // The run began: the row would go to the top of its Project, and be higher there.
  expect(rows()).toEqual([session.key, topic.key, other.key]);
  expect(height(topic.key)).toBe("32px");
  // What the user does shows at once.
  await act(async () => ui().togglePinSession(topic.key));
  expect(rows()).toEqual([topic.key, session.key, other.key]);
  await act(async () => ui().togglePinSession(topic.key));
  await act(async () => { vi.advanceTimersByTime(1900); });
  await point(2);
  await act(async () => { vi.advanceTimersByTime(1900); });
  expect(rows()).toEqual([session.key, topic.key, other.key]);
  await act(async () => { vi.advanceTimersByTime(100); });
  expect(rows()).toEqual([topic.key, session.key, other.key]);
  expect(height(topic.key)).toBe("50px");
});

it("never clears the list filter for a reveal without the user's choice", async () => {
  await show();
  await click("찾기");
  await input(field(), "작업");
  await act(async () => ui().revealInSidebar(archive.key));
  expect(ui().sidebarQuery).toBe("작업");
  const toast = useToasts.getState().items.at(-1)!;
  expect(toast.detail).toContain("보관함");
  await act(async () => toast.action!.run());
  expect(field().value).toBe("");
  expect(ui().sidebarFilter).toBe("archived");
  expect(rows()).toEqual([archive.key]);
  expect(get("[data-sidebar-session]").className).toContain("ring-2");
});

it("opens the status lists using daemon counts and retains the selected partition", async () => {
  useProgressStore.setState({ places: { [topic.key]: { group: "working", at: 1 }, [other.key]: { group: "failed", at: 2 }, [session.key]: { group: "reply", at: 3 } } });
  await show(true);
  await click("보관한 세션 보기");
  for (const [label, collection] of [["실행 중 1", "running"], ["확인할 결과 1, 실패·중단 1", "review"]]) {
    await click(label);
    expect(ui()).toMatchObject({ mainView: "collection", collection });
  }
  // How many wait for an answer is told at the top of the screen, and only there.
  expect(get("nav[aria-label='핵심 보기']").innerHTML).not.toContain("응답 필요");
  for (const [label, view] of [["전체 프로젝트", "overview"], ["작업과 메모", "work"], ["사용량", "usage"], ["예약", "schedules"], ["진단", "diagnostics"]]) {
    await click(label);
    expect(ui().mainView).toBe(view);
  }
  expect(ui().sidebarFilter).toBe("archived");
  await click("프로젝트 등록");
  expect(ui().addProjectOpen).toBe(true);
});

it("keeps tool and session actions scoped to the project or the selected worktree", async () => {
  await show();
  for (const [item, tab] of [["Git 변경 보기", "git"], ["터미널 열기", "terminal"], ["파일 보기", "files"]]) {
    await click(await menu(team.name, item));
    expect(ui()).toMatchObject({ rightTab: tab, toolsScope: { projectId: "p", workspaceId: "w" } });
  }
  // What can be done in a Worktree is in the menu of a session that works there.
  const inFolder = async (item: string) => {
    const folder = await menu(topic.title, "작업 경로");
    await act(async () => { folder.focus(); });
    await key(folder, "ArrowRight");
    const found = Array.from(document.querySelectorAll<HTMLElement>("[role=menuitem]")).filter((el) => el.textContent?.startsWith(item)).at(-1);
    await click(found!);
  };
  await inFolder("터미널 열기");
  expect(ui()).toMatchObject({ rightTab: "terminal", toolsScope: { projectId: "p", workspaceId: "t" } });
  await inFolder("파일 보기");
  expect(ui()).toMatchObject({ rightTab: "files", toolsScope: { projectId: "p", workspaceId: "t" } });
  await inFolder("이 작업 경로에 새 세션");
  expect(ui()).toMatchObject({ draftProjectId: "p", draftWorkspaceId: "t" });
  await click("기록 새 세션");
  expect(ui().draftProjectId).toBe("n");
  await click(await menu(team.name, "Worktree 목록"));
  expect(ui().flowDialog).toMatchObject({ kind: "worktrees", project: "p" });
  await click(await menu(notes.name, "프로젝트 설정"));
  expect(ui()).toMatchObject({ mainView: "project", projectShown: { id: "n", part: "" } });
  expect(writes()).toHaveLength(0);
});

it("retains the folded project state independently of the selection and can fold the entire tree", async () => {
  await show();
  await click(team.name);
  expect(rows()).toEqual([other.key]);
  await click(await menu(notes.name, "모든 프로젝트 접기"));
  expect(rows()).toHaveLength(0);
  await click(await menu(notes.name, "모든 프로젝트 펼치기"));
  expect(rows()).toEqual([session.key, topic.key, other.key]);
  await click(get("[data-open-session='" + topic.key + "']"));
  expect(getFocusedSessionKey(ui())).toBe(topic.key);
});

it("shows why an active project cannot be removed", async () => {
  useAppStore.getState().upsertSession({ ...topic, status: "running" });
  await show();
  const remove = await menu(team.name, "등록 해제");
  expect(remove.getAttribute("aria-disabled")).toBe("true");
  expect(remove.textContent).toContain("실행 중인 세션");
  expect(writes()).toHaveLength(0);
});

it("warns about an editor buffer on the exact worktree and preserves it on cancel", async () => {
  editorBuffers.select("t", "test.txt");
  editorBuffers.loaded("t", { path: "test.txt", content: "old", size: 3, etag: "v1" });
  editorBuffers.edit("t", "test.txt", "pending");
  await show();
  await click(await menu(team.name, "등록 해제"));
  expect(get("[role=dialog]").textContent).toContain("test.txt (feat · topic)");
  await click("취소");
  expect(editorBuffers.get("t")?.buffer).toBe("pending");
  expect(writes()).toHaveLength(0);
});
