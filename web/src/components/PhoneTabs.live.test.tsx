// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { choose, closeMenu, componentFixture, input, openMenu, provider, session } from "../../tests/component-fixture";
import { answer, ciOf, flowOf, forgetFlows, pullOf } from "../../tests/flow-fixture";
import { sessionState } from "../../tests/session-state";
import type { WorkspaceFlow } from "../lib/flow";
import { allTabs, focusedTab } from "../lib/pane-layout";
import type { Session } from "../lib/types";
import { baseTask } from "../lib/wire-fixtures";
import type { TaskRow } from "../lib/work";
import { useAppStore } from "../store/app-store";
import { pullsArrived, workspaceFlow } from "../store/flow";
import { progressArrived } from "../store/progress";
import { useUI } from "../store/ui-store";
import { reloadWork } from "../store/work";
import { SessionDialogs } from "./SessionDialogs";
import { SessionWorkspace } from "./SessionWorkspace";

vi.mock("../ui/use-is-desktop", () => ({ useIsDesktop: () => false }));

const second: Session = { ...session, key: "fixture~ses_2", native: "ses_2", title: "자료 모으기" };
const third: Session = { ...session, key: "fixture~ses_3", native: "ses_3", title: "번역 검토" };
const child: Session = { ...session, key: "fixture~kid", native: "kid", title: "용어 정리", parentNative: session.native };
let tasks: TaskRow[];
let flow: WorkspaceFlow | undefined;
const { get, click, render, writes } = componentFixture(({ url, method, body }) => {
  if (url === "/api/workspaces/w/flow") return flow;
  if (url === "/api/work") return { projects: [{ project: "p", tasks, notes: [], closed: 0 }] };
  if (method === "PATCH") return (tasks[0] = { ...tasks[0], ...body, revision: tasks[0].revision + 1 });
  if (url.endsWith("/manage")) return new Response(null, { status: 204 });
});
const ui = () => useUI.getState();
const menu = () => get<HTMLButtonElement>("[data-session-menu]");
const others = () => document.querySelector<HTMLButtonElement>("[data-phone-tabs]");
const shown = () => focusedTab(ui().layout);
const name = () => get<HTMLButtonElement>("[data-session-title] [data-open-session]");

function Screen() {
  const dialog = useUI((s) => s.sessionDialog);
  return <><SessionWorkspace />{dialog && <SessionDialogs dialog={dialog} />}</>;
}
/** Opens the sessions one after the other, so that the last one is on screen. */
const show = async (...keys: string[]) => {
  await act(async () => keys.forEach((key) => ui().openSession(key)));
  await render(<Screen />);
};
beforeEach(async () => {
  tasks = [];
  flow = undefined;
  await workspaceFlow.reload("w"); // what the test before has read
  forgetFlows();
  const providers = [{ ...provider, capabilities: { ...provider.capabilities, manageSessions: true } }];
  useAppStore.setState({ ...sessionState([session, second, third, child]), providers, authState: "authenticated" });
});

it("names the tab in the line of the conversation, and leads to the others once there are any", async () => {
  await show(session.key);
  expect(document.querySelector("[role=tablist][aria-label*='탭']")).toBeNull();
  expect(name().textContent).toBe("일정 점검");
  expect(others()).toBeNull();
  await click(name());
  expect(ui().sidebarReveal?.key).toBe(session.key);

  await act(async () => ui().openSession(second.key));
  await act(async () => progressArrived(session.key, { state: "reply", ask: { kind: "permission" }, asks: 2 }));
  expect(others()!.textContent).toBe("탭 2");
  expect(others()!.getAttribute("aria-label")).toBe("열린 탭 2개");
  const entries = await openMenu(others()!);
  expect(entries.map((el) => el.textContent)).toEqual(["일정 점검팀 노트 · 응답 필요 2건", "자료 모으기팀 노트", "다른 탭 닫기", "모두 닫기"]);
  expect(entries.map((el) => el.getAttribute("aria-current"))).toEqual([null, "true", null, null]);
  await closeMenu();

  await choose(others()!, "일정 점검");
  expect(shown()).toBe(session.key);
  expect(name().textContent).toBe("일정 점검");
  expect(document.activeElement).toBe(others());
});

it("closes the tab on screen, and goes on at the menu of the next one", async () => {
  await show(session.key, second.key);
  const before = menu();
  await choose(before, "탭 닫기");
  expect(allTabs(ui().layout)).toEqual([session.key]);
  expect(before.isConnected).toBe(false);
  expect(document.activeElement).toBe(menu());
  expect(others()).toBeNull();
  await choose(menu(), "탭 닫기");
  expect(document.body.textContent).toContain("열려 있는 세션이 없습니다");
});

it("lists the tabs of both panes of a wide screen, and closes them in both", async () => {
  await act(async () => {
    ui().openSession(session.key);
    ui().openSession(second.key);
    ui().openSession(third.key, "other");
  });
  await render(<Screen />);
  expect(ui().layout.right?.tabs).toEqual([third.key]);
  expect(others()!.textContent).toBe("탭 3");
  await choose(others()!, "일정 점검");
  expect(shown()).toBe(session.key);
  expect(ui().layout.right?.tabs).toEqual([third.key]);

  await choose(others()!, "번역 검토");
  await choose(others()!, "다른 탭 닫기");
  expect(ui().layout).toMatchObject({ left: { tabs: [third.key], active: third.key }, right: null });
  expect(name().textContent).toBe("번역 검토");
  // The button that had the menu is gone with the other tabs.
  expect(document.activeElement).toBe(menu());

  await act(async () => ui().openSession(second.key, "other"));
  await choose(others()!, "모두 닫기");
  expect(allTabs(ui().layout)).toEqual([]);
});

it("leads to the other tabs while the session of this one is not there", async () => {
  await show(session.key, second.key);
  await act(async () => useAppStore.setState(sessionState([session, child])));
  expect(get("[data-missing-session]").dataset.missingSession).toBe(second.key);
  expect(document.querySelector("[data-session-menu]")).toBeNull();
  await choose(others()!, "일정 점검");
  expect(shown()).toBe(session.key);

  await act(async () => useAppStore.setState(sessionState([])));
  expect(others()).toBeNull();
});

it("has the tasks the session was given in its menu, and only there", async () => {
  tasks = [{ ...baseTask, number: 7, status: "review", met: 2, total: 3, links: [{ kind: "session", target: session.key, role: "assigned", created: 1 }] }];
  const openWork = vi.fn();
  useUI.setState({ openWork });
  await show(session.key);
  await act(async () => reloadWork());
  expect(get("[data-session-title]").textContent).toBe("일정 점검");
  const about = (await openMenu(menu())).map((el) => el.textContent).filter((text) => text?.includes("#7"));
  expect(about).toEqual(["#7 로그인 고치기확인 필요 · 완료 조건 3개 중 2개 충족", "#7 완료"]);
  await closeMenu();
  await choose(menu(), "#7 로그인 고치기");
  expect(openWork).toHaveBeenCalledWith(undefined, { kind: "task", project: "p", id: "t1" });
  await choose(menu(), "#7 완료");
  expect(writes().at(-1)!.body).toEqual({ revision: 1, status: "done" });
  expect((await openMenu(menu())).some((el) => el.textContent?.includes("#7"))).toBe(false);
});

it("keeps the name of the tab above a sub-agent, whose menu closes that tab", async () => {
  await show(second.key, child.key);
  expect(name().textContent).toBe("일정 점검");
  const labels = (await openMenu(menu())).map((el) => el.textContent);
  expect(labels).toEqual(expect.arrayContaining(["탭 닫기", "이름 변경", "세션 영구 삭제"]));
  expect(labels).not.toContain("상단 고정");
  await closeMenu();
  await choose(menu(), "탭 닫기");
  expect(allTabs(ui().layout)).toEqual([second.key]);
});

it("has the focus in the line of the next tab once the session of this one is deleted", async () => {
  await show(session.key, second.key);
  await choose(menu(), "세션 영구 삭제");
  await input(get<HTMLInputElement>("[role=dialog] input"), second.title);
  await click("영구 삭제");
  await act(async () => { await new Promise((done) => setTimeout(done, 30)); });
  expect(writes().at(-1)!.body).toMatchObject({ action: "delete" });
  expect(document.querySelector("[role=dialog]")).toBeNull();
  expect(shown()).toBe(session.key);
  expect(document.activeElement).toBe(name());
});

it("has on top of the menu how far the work is, where that is more than the files below", async () => {
  flow = flowOf({ ahead: 2, unpushed: 2 });
  await show(session.key);
  const first = (entries: HTMLElement[]) => [entries[0].textContent, entries.length] as const;
  await vi.waitFor(() => expect(workspaceFlow.get("w").data).toEqual(flow));
  const before = (await openMenu(menu())).length;
  // The rows of an open menu stay where they are: the next one has what came meanwhile.
  await act(async () => pullsArrived(answer(pullOf({ checks: "running", runs: [ciOf("running")] }))));
  const now = () => [...document.querySelectorAll<HTMLElement>("[role^=menuitem]")];
  expect(first(now())).toEqual(["PR #12 · 커밋 2 · 푸시PR에 푸시하지 않은 커밋 2개", before]);
  flow = undefined;
  await closeMenu();

  flow = flowOf({ ahead: 2, pushed: "a1" });
  await act(() => workspaceFlow.reload("w"));
  expect(first(await openMenu(menu()))).toEqual(["PR #12 · CI 실행 중검사 1개 중 1개 진행 중", before]);
  await act(async () => pullsArrived(answer(pullOf({ state: "merged" }))));
  expect(first(now())).toEqual(["PR #12 · CI 실행 중검사 1개 중 1개 진행 중", before]);
  await closeMenu();
  expect(first(await openMenu(menu()))[0]).toContain("대화 내 검색");
  await closeMenu();

  await act(async () => pullsArrived(answer(pullOf({ checks: "failed", runs: [ciOf("failed")] }))));
  await choose(menu(), "PR #12 · CI 실패");
  expect(ui()).toMatchObject({ rightTab: "git", mobileToolsOpen: true, flowTarget: { workspace: "w", row: "CI" } });
});
