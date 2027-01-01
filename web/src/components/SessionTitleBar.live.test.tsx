// @vitest-environment happy-dom
import { act, useRef } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { choose, componentFixture, input, key, openMenu, pending, project, provider, session, type Call } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import { grantsPath, PROJECT_SCOPE_FEATURE } from "../lib/project-boundary";
import { shortcutLabel } from "../lib/shortcuts";
import type { Session } from "../lib/types";
import { baseTask } from "../lib/wire-fixtures";
import type { TaskRow } from "../lib/work";
import { useAppStore } from "../store/app-store";
import { progressArrived } from "../store/progress";
import { useToasts } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { reloadWork, taskArrived } from "../store/work";
import { SessionDialogs } from "./SessionDialogs";
import { SessionTitleBar } from "./SessionTitleBar";
import { SessionWorkspace } from "./SessionWorkspace";

const child: Session = { ...session, key: "fixture~kid", native: "kid", title: "자료 정리", parentNative: session.native };
const given = (target: string) => [{ kind: "session" as const, target, role: "assigned" as const, created: 1 }];
let answer: (r: Call) => unknown;
let tasks: TaskRow[];
const { get, button, click, render, writes } = componentFixture((r) => {
  const told = answer(r);
  if (told !== undefined) return told;
  if (r.url === "/api/work") return { projects: [{ project: "p", tasks, notes: [], closed: 0 }] };
  const at = tasks.findIndex((t) => r.method === "PATCH" && r.url.endsWith("/" + t.id));
  if (at >= 0) return (tasks[at] = { ...tasks[at], ...r.body, revision: tasks[at].revision + 1, updated: tasks[at].updated + 1 });
});
beforeEach(() => {
  answer = () => undefined;
  tasks = [];
  const providers = [{ ...provider, capabilities: { ...provider.capabilities, manageSessions: true } }];
  useAppStore.setState({ ...sessionState([session, child]), providers, authState: "authenticated" });
});

const conversation = { search: vi.fn(), plan: vi.fn(), select: vi.fn(), tree: vi.fn() };
function Line({ of = session }: { of?: Session }) {
  return (
    <SessionTitleBar session={of} planOpen={false} left={0} selecting={false} conversation={conversation} menuButton={useRef<HTMLButtonElement>(null)} />
  );
}
const menu = () => get<HTMLButtonElement>("[data-session-menu]");
const field = () => get<HTMLInputElement>('input[aria-label="세션 이름"]');
const chip = () => document.querySelector<HTMLElement>("[data-session-task]");
const labels = async () => {
  const names = (await openMenu(menu())).map((el) => el.textContent);
  await key(get("[role=menu]"), "Escape");
  return names;
};

it("says where the session works, and shows it in the list", async () => {
  await render(<Line />);
  const place = button("/fixture\nLocal\n누르면 목록에서 이 세션을 보여 줍니다");
  expect(place.textContent).toBe("팀 노트 / main");
  await click(place);
  expect(useUI.getState().sidebarReveal?.key).toBe(session.key);

  // Without Git a folder that is the Project's own needs no name of its own.
  await act(async () => useAppStore.setState({ projects: [{ ...project, workspaces: [{ id: "w", host: "h", directory: "/fixture" }] }] }));
  expect(place.textContent).toBe("팀 노트");
});

it("has the task the session was given, and completes it with a way back", async () => {
  const openWork = vi.fn();
  useUI.setState({ openWork });
  tasks = [{ ...baseTask, number: 7, status: "review", met: 2, total: 3, links: given(session.key) }];
  await render(<Line />);
  expect(chip()).toBeNull();
  await act(async () => reloadWork());
  expect(chip()!.textContent).toBe("#7로그인 고치기완료 조건 3개 중 2개 충족2/3완료");
  expect(chip()!.querySelector("[role=img]")!.getAttribute("aria-label")).toBe("확인 필요");
  await click("#7 로그인 고치기\n작업 열기");
  expect(openWork).toHaveBeenCalledWith(undefined, { kind: "task", project: "p", id: "t1" });

  await click("#7 완료");
  expect(writes().at(-1)!.body).toEqual({ revision: 1, status: "done" });
  expect(chip()).toBeNull();
  const told = useToasts.getState().items.at(-1)!;
  expect(told).toMatchObject({ title: "#7 작업을 완료했습니다", action: { label: "되돌리기" } });
  await act(async () => told.action!.run());
  expect(writes().at(-1)!.body).toEqual({ revision: 2, status: "review" });
  expect(chip()).not.toBeNull();

  // An agent that only wrote on a task, or had it before another session, is not at work on it.
  await act(async () => taskArrived("p", { ...tasks[0], revision: 9, updated: 9, links: [...given(session.key), { kind: "session", target: "fixture~other", role: "assigned", created: 2 }] }));
  expect(chip()).toBeNull();
  await act(async () => taskArrived("p", { ...tasks[0], revision: 10, updated: 10, links: [{ kind: "session", target: session.key, created: 3 }] }));
  expect(chip()).toBeNull();
});

it("shows the task changed last, and lists the others the session was given", async () => {
  const openWork = vi.fn();
  useUI.setState({ openWork });
  tasks = [
    { ...baseTask, id: "a", number: 1, title: "첫 일", status: "doing", updated: 5, links: given(session.key) },
    { ...baseTask, id: "b", number: 2, title: "다음 일", status: "doing", updated: 9, links: given(session.key) },
    { ...baseTask, id: "c", number: 3, title: "끝난 일", status: "done", updated: 20, links: given(session.key) },
  ];
  await render(<Line />);
  await act(async () => reloadWork());
  expect(chip()!.dataset.sessionTask).toBe("2");
  expect(chip()!.textContent).toBe("#2다음 일+1");
  const others = button("맡은 다른 작업 1개");
  await choose(others, "#1 첫 일");
  expect(openWork).toHaveBeenCalledWith(undefined, { kind: "task", project: "p", id: "a" });
});

it("renames a running session where the line stands, and has the focus at the menu afterwards", async () => {
  const running = { ...session, status: "running" };
  useAppStore.setState(sessionState([running]));
  await render(<><Line of={running} /><textarea /></>);
  await choose(menu(), "이름 변경");
  expect(document.activeElement).toBe(field());
  expect(field().value).toBe("일정 점검");
  await key(field(), "Escape");
  expect(document.querySelector("form")).toBeNull();
  expect(document.activeElement).toBe(menu());

  const reply = pending<Response>();
  answer = ({ url }) => url.endsWith("/manage") ? reply.promise : undefined;
  await choose(menu(), "이름 변경");
  await input(field(), "새 이름");
  await click("제목 저장");
  expect(writes().at(-1)!.body).toMatchObject({ action: "rename", title: "새 이름" });
  // Whoever goes on writing while it is saved is not fetched back.
  await act(async () => get("textarea").focus());
  expect(document.querySelector("form")).toBeNull();
  await act(async () => reply.resolve(new Response(null, { status: 204 })));
  expect(document.activeElement).toBe(get("textarea"));
});

it("lists what older versions allowed for this session alone, as long as there is any", async () => {
  let grants = [{ id: "g1", session: session.key, origin: session.key, target: "other", targetName: "수첩", pattern: "docs/*", created: Date.now() }];
  useAppStore.setState({ features: [PROJECT_SCOPE_FEATURE] });
  answer = ({ url, method }) => {
    if (!url.startsWith(grantsPath(session.key))) return;
    if (method === "DELETE") grants = [];
    return { session: session.key, grants };
  };
  await render(<Line />);
  await choose(menu(), "이전 방식의 허용 1개");
  await click("취소");
  expect(get("[role=dialog]").textContent).toContain("남은 허용이 없습니다.");
  await key(document.activeElement!, "Escape");
  await act(async () => { await new Promise((done) => setTimeout(done, 5)); });
  expect(document.activeElement).toBe(menu());
  expect((await labels()).join()).not.toContain("이전 방식");
});

it("offers the tree where the Provider keeps one, and says what the plan and the selection are at", async () => {
  await render(<Line />);
  expect((await labels()).slice(0, 4)).toEqual([`대화 내 검색${shortcutLabel("F")}`, "계획 보기", "메시지 선택…", "상단 고정"]);
  await act(async () => useAppStore.setState({ providers: [{ ...provider, protocol: "omp-acp" }] }));
  await choose(menu(), "세션 분기 트리");
  expect(conversation.tree).toHaveBeenCalledOnce();
  const at = { current: null };
  await render(<SessionTitleBar session={session} planOpen left={2} selecting conversation={conversation} menuButton={at} />);
  expect((await labels()).slice(1, 3)).toEqual(["계획 접기", "메시지 선택 끝내기"]);
  await render(<SessionTitleBar session={session} planOpen={false} left={2} selecting={false} conversation={conversation} menuButton={at} />);
  expect((await labels())[1]).toBe("계획 보기 (2개 남음)");
  // What its agent has left to do is in the same panel.
  await act(async () => progressArrived(session.key, { state: "idle", outcome: "interrupted", plan: { done: 2, total: 5, next: "문서 고치기" } }));
  expect((await labels())[1]).toBe("계획 보기 (5개 남음)");
});

it("does with the tab what the tab's own menu does, and goes on at the same button of the next line", async () => {
  const other: Session = { ...session, key: "fixture~two", native: "two", title: "다음 작업" };
  useAppStore.setState(sessionState([session, other]));
  await render(<Screen />);
  await act(async () => { useUI.getState().openSession(session.key); useUI.getState().openSession(other.key); });
  const inTab = async (label: string) => {
    const [tabs] = (await openMenu(menu())).filter((el) => el.textContent === "탭");
    await act(async () => tabs.focus());
    await key(tabs, "ArrowRight");
    const entry = Array.from(document.querySelectorAll<HTMLElement>("[role=menuitem]")).find((el) => el.textContent?.startsWith(label))!;
    await act(async () => entry.click());
    await act(async () => { await new Promise((done) => setTimeout(done, 30)); });
  };
  const before = menu();
  await inTab("탭 닫기");
  expect(useUI.getState().layout.left).toEqual({ tabs: [session.key], active: session.key });
  expect(before.isConnected).toBe(false);
  expect(document.activeElement).toBe(menu());

  // With one tab left, the split puts another session beside it: that one is then at work.
  await inTab("옆으로 분할");
  expect(useUI.getState().layout.right?.tabs).toEqual([other.key]);
  expect(get('[data-pane="right"]').contains(document.activeElement)).toBe(true);
  expect(document.activeElement!.hasAttribute("data-session-menu")).toBe(true);
});

/** The panes with their tabs, and the dialogs, which the shell keeps. */
function Screen() {
  const dialog = useUI((s) => s.sessionDialog);
  return <><SessionWorkspace />{dialog && <SessionDialogs dialog={dialog} />}</>;
}
const tab = (title: string) => Array.from(document.querySelectorAll<HTMLElement>("[role=tab]")).find((el) => el.textContent?.includes(title))!;

it("has the menu of the sub-agent on screen, and the focus at the parent's tab once that is deleted", async () => {
  answer = ({ url }) => url.endsWith("/manage") ? new Response(null, { status: 204 }) : undefined;
  await render(<Screen />);
  await act(async () => useUI.getState().openSession(child.key));
  const names = await labels();
  expect(names).toEqual(expect.arrayContaining(["이름 변경", "세션 분기", "협업", "세션 영구 삭제"]));
  expect(names).not.toContain("상단 고정");
  await choose(menu(), "세션 영구 삭제");
  await input(get<HTMLInputElement>("[role=dialog] input"), child.title);
  await click("영구 삭제");
  await act(async () => { await new Promise((done) => setTimeout(done, 5)); });
  expect(writes().at(-1)!.body).toMatchObject({ action: "delete", title: child.title });
  expect(document.querySelector("[role=dialog]")).toBeNull();
  expect(document.activeElement).toBe(tab(session.title));
});

it("renames from a tab and from the chip of a sub-agent in the same line", async () => {
  await render(<Screen />);
  await act(async () => useUI.getState().openSession(session.key));
  for (const title of [session.title, child.title]) {
    await act(async () => {
      tab(title).dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, button: 2, clientX: 10, clientY: 10 }));
    });
    await click(Array.from(document.querySelectorAll<HTMLElement>("[role=menuitem]")).find((el) => el.textContent === "이름 변경")!);
    await act(async () => { await new Promise((done) => setTimeout(done, 30)); });
    expect(document.activeElement).toBe(field());
    expect(field().value).toBe(title);
    await key(field(), "Escape");
  }
});
