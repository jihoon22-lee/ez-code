// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending, project, provider, session, type Call } from "../../tests/component-fixture";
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
let answer: (r: Call) => unknown;
const { render, get, click, button, writes } = componentFixture((r) => answer(r));
beforeEach(() => {
  answer = () => ({});
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(750);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(300);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(40);
  editorBuffers.retain(["other"]);
  useAppStore.setState({ projects: [notes, team], ...sessionState([session, child, topic, archive, other]),
    providers: [{ ...provider, capabilities: { ...provider.capabilities, manageSessions: true } }] });
});
const show = (mobile = false) => render(<LeftSidebar mobile={mobile} />);
const ui = useUI.getState;
const field = () => get<HTMLInputElement>("[aria-label='프로젝트 및 세션 필터']");
const rows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-sidebar-session]"), (n) => n.dataset.sidebarSession);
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
  await input(field(), "작은 일");
  expect(rows()).toEqual([session.key, child.key]);
  expect(button("서브에이전트 1개 접기").disabled).toBe(true);
  await click("보관");
  expect(rows()).toHaveLength(0);
  expect(field().value).toBe("작은 일");
  expect(getFocusedSessionKey(ui())).toBe(session.key);
  await click("검색어 지우기");
  expect(rows()).toEqual([archive.key]);
  await click("전체 개요");
  expect(ui().sidebarFilter).toBe("archived");
  await click("활성");
  expect(ui().mainView).toBe("overview");
  expect(rows()).not.toContain(child.key);
});

it("never clears the list filter for a reveal without the user's choice", async () => {
  await show();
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
  useProgressStore.setState({ places: { [topic.key]: { group: "working", at: 1 }, [other.key]: { group: "failed", at: 2 } } });
  await show(true);
  await click("보관");
  for (const [label, collection] of [["작업 중 1", "running"], ["확인할 세션 1, 실패·중단 1", "review"], ["응답 필요 0", "attention"], ["고정됨", "pinned"]]) {
    await click(label);
    expect(ui()).toMatchObject({ mainView: "collection", collection });
  }
  for (const [label, view] of [["작업과 메모", "work"], ["사용량", "usage"], ["예약", "schedules"], ["진단", "diagnostics"]]) {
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
  await click(await menu("feat · topic", "터미널 열기"));
  expect(ui().toolsScope?.workspaceId).toBe("t");
  await click(await menu("feat · topic", "파일 보기"));
  expect(ui()).toMatchObject({ rightTab: "files", toolsScope: { projectId: "p", workspaceId: "t" } });
  await click(await menu("feat · topic", "이 작업 경로에 새 세션"));
  expect(ui()).toMatchObject({ draftProjectId: "p", draftWorkspaceId: "t" });
  await click("기록 새 세션");
  expect(ui().draftProjectId).toBe("n");
  await click(await menu(team.name, "Worktree 목록"));
  expect(ui().flowDialog).toMatchObject({ kind: "worktrees", project: "p" });
  await click("기록 설정");
  expect(ui().projectSettingsId).toBe("n");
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
  await click(get("[data-sidebar-session='" + topic.key + "'] button:not([aria-label])"));
  expect(getFocusedSessionKey(ui())).toBe(topic.key);
});

it("shows why an active project cannot be removed", async () => {
  useAppStore.getState().upsertSession({ ...topic, status: "running" });
  await show();
  const remove = await menu(team.name, "등록 해제");
  expect(remove.getAttribute("aria-disabled")).toBe("true");
  expect(remove.textContent).toContain("실행 중인 작업");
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

it("allows a refused rename to be corrected but submits only once while waiting", async () => {
  const reply = pending<unknown>();
  answer = () => reply.promise;
  await show();
  await click(await menu(session.title, "이름 변경"));
  await input(get<HTMLInputElement>("form input"), " 수정 ");
  await click("저장");
  await click("저장");
  expect(writes()).toHaveLength(1);
  expect(writes()[0].body).toMatchObject({ action: "rename", title: "수정", project: "p", workspace: "w" });
  await act(async () => { reply.resolve(new Response("busy", { status: 409 })); });
  expect(get<HTMLInputElement>("form input").value).toBe(" 수정 ");
  answer = () => ({});
  await click("저장");
  expect(document.querySelector("[role=dialog]")).toBeNull();
});

it("requires an exact title before permanent deletion", async () => {
  await show();
  await click(await menu(topic.title, "세션 영구 삭제"));
  const name = get<HTMLInputElement>("[role=dialog] input");
  await input(name, session.title);
  expect(button("영구 삭제").disabled).toBe(true);
  await input(name, topic.title);
  await click("영구 삭제");
  expect(writes()).toHaveLength(1);
  expect(writes()[0].body).toMatchObject({ action: "delete", title: topic.title, workspace: "t" });
});
