// @vitest-environment happy-dom
import { act } from "react";
import { expect, it, vi } from "vitest";
import { componentFixture, pending, project, provider, session } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import { SCOPED_SURFACES_FEATURE, STATUS_SURFACE_PATH, type StatusSurface } from "../lib/scoped-surfaces";
import type { ProgressSummary, Session } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { progressArrived, progressReplaced } from "../store/progress";
import { statusSurface } from "../store/scoped-surfaces";
import { useUI } from "../store/ui-store";
import * as menus from "../ui/action-menu";
import { DashboardView } from "./DashboardView";

const first = pending<StatusSurface>();
let next: Promise<StatusSurface> | StatusSurface = first.promise;
const { calls, writes, render, get, click } = componentFixture(({ url }) => {
  if (url === STATUS_SURFACE_PATH) return next;
  if (url.endsWith("/seen")) return new Response(null, { status: 204 });
});

const row = (id: string, title: string, over: Partial<Session> = {}): Session => ({ ...session, key: `fixture~${id}`, native: id, title, ...over });
const texts = (selector: string) => Array.from(document.querySelectorAll(selector), (node) => node.textContent);

it("shares one status read across project badges without rendering the session menus again", async () => {
  const menu = vi.spyOn(menus, "ActionMenu");
  const openToolFor = vi.fn();
  useUI.setState({ mainView: "overview", openToolFor });
  useAppStore.setState({
    features: [SCOPED_SURFACES_FEATURE],
    projects: [project, { ...project, id: "q", name: "참고", workspaces: [{ id: "z", host: "h", directory: "/notes" }] }],
  });
  await render(<DashboardView />);
  const reads = () => calls.filter((c) => c.url === STATUS_SURFACE_PATH);
  expect(reads()).toHaveLength(1);
  expect(menu).toHaveBeenCalled();
  menu.mockClear();
  await act(async () => first.resolve({ projects: { p: { surfaces: 2, pending: 1 }, q: { surfaces: 5, pending: 0 } } }));
  expect(get("[data-project-forms]").dataset.projectForms).toBe("1");
  expect(document.querySelectorAll("[data-project-surfaces]")).toHaveLength(2);
  await click(get('[data-project-surfaces="5"]'));
  expect(openToolFor).toHaveBeenCalledWith("q", "z", "surfaces");
  next = { projects: { p: { surfaces: 3, pending: 0 } } };
  await act(async () => statusSurface.reload("status"));
  expect(reads()).toHaveLength(2);
  expect(document.querySelector("[data-project-forms]")).toBeNull();
  expect(get("[data-project-surfaces]").dataset.projectSurfaces).toBe("3");
  expect(document.querySelectorAll("[data-project-surfaces]")).toHaveLength(1);
  expect(menu).not.toHaveBeenCalled();
});

it("puts each session in the group of what it is at, and says what that is", async () => {
  const now = Date.now();
  useUI.setState({ mainView: "overview" });
  useAppStore.setState({ stream: { ...useAppStore.getState().stream, status: "open" }, ...sessionState([
    row("ask", "결제 오류 처리"),
    row("fail", "배포 점검"),
    row("work", "로그인 만료 수정"),
    row("agents", "API 속도 개선"),
    row("done", "사이드바 정렬"),
    row("rest", "지난 정리"),
  ]) });
  progressReplaced({
    "fixture~ask": { state: "reply", since: now - 240_000, ask: { kind: "question", text: "재시도를 몇 번까지 할까요?", since: now - 240_000 } },
    "fixture~fail": { state: "failed", ended: now - 1000, outcome: "cut" },
    "fixture~work": {
      state: "working", started: now - 360_000, signal: now, phase: "tool",
      tool: { name: "bash", kind: "shell", target: "go test ./internal/auth", started: now - 72_000 },
      plan: { done: 3, total: 7, current: "만료 검사 테스트 추가" },
    },
    "fixture~agents": { state: "working", started: now - 60_000, signal: now - 200_000, phase: "agents", agents: { running: 2, waiting: 1 } },
    "fixture~done": { state: "done", started: now - 90_000, ended: now - 30_000, outcome: "succeeded", files: 5 },
  });
  await render(<DashboardView />);

  expect(texts("[data-progress-group] h2")).toEqual(["실패·중단1", "작업 중2", "확인할 완료1"]);
  const text = (id: string) => get(`[data-progress-row="fixture~${id}"]`).textContent!;
  expect(text("fail")).toContain("Provider가 꺼져 작업이 중단되었습니다");
  expect(text("work")).toContain("3/7만료 검사 테스트 추가");
  expect(text("work")).toContain("명령go test ./internal/auth1분 12초");
  expect(text("agents")).toContain("서브에이전트 2개 실행, 1개 대기");
  expect(text("agents")).toContain("3분째 새 신호 없음");
  expect(text("done")).toContain("파일 5개 변경, 1분 걸림");
  // The one that waits for an answer has no request in the list here, and is no form: its group is the requests'.
  expect(document.querySelector('[data-progress-row="fixture~ask"]')).toBeNull();
  // Only a session at rest is told again below.
  const last = Array.from(document.querySelectorAll("section")).at(-1)!;
  expect(Array.from(last.querySelectorAll<HTMLElement>("[data-progress-row]"), (n) => n.dataset.progressRow)).toEqual(["fixture~rest"]);
});

it("lists a form an agent drew among the requests and opens the conversation it is in", async () => {
  const openSession = vi.fn();
  useUI.setState({ mainView: "collection", collection: "attention", openSession });
  useAppStore.setState(sessionState([row("root", "릴리스 준비"), row("child", "초안", { parentNative: "root" })]));
  progressReplaced({ "fixture~root": { state: "reply", since: 1, ask: { kind: "form", text: "버전 확인", agent: "child" } } });
  await render(<DashboardView />);
  expect(document.body.textContent).toContain("1건 대기 중");
  expect(get('[data-progress-row="fixture~root"]').textContent).toContain("서브에이전트의 입력 양식: 버전 확인");
  await click(get('[data-progress-row="fixture~root"] button'));
  expect(openSession).toHaveBeenCalledWith("fixture~child", undefined);
});

it("offers to take ends off the list only where there are some: a failed preparation waits for a decision", async () => {
  useUI.setState({ mainView: "collection", collection: "review" });
  useAppStore.setState(sessionState([row("a", "첫째")]));
  const failed: ProgressSummary = { state: "failed", since: 100, queued: 1, wait: { kind: "prepare" } };
  progressReplaced({ "fixture~a": failed });
  await render(<DashboardView />);
  expect(get("[data-progress-row]").textContent).toContain("준비 명령이 실패해 시작하지 못했습니다");
  expect(document.body.textContent).not.toContain("모두 확인");
});

it("takes ends off the list once the user says they were seen, and tells the Daemon", async () => {
  useUI.setState({ mainView: "collection", collection: "review" });
  useAppStore.setState(sessionState([row("a", "첫째"), row("b", "둘째")]));
  const ended = (at: number): ProgressSummary => ({ state: "done", ended: at, outcome: "succeeded" });
  progressReplaced({ "fixture~a": ended(100), "fixture~b": ended(200) });
  await render(<DashboardView />);
  expect(texts("[data-progress-row] .font-semibold")).toEqual(["둘째", "첫째"]);
  await click("모두 확인");
  expect(document.body.textContent).toContain("확인할 세션이 없습니다");
  expect(writes().map((c) => [c.url, c.body])).toEqual([
    ["/api/sessions/fixture~b/seen", { ended: 200 }],
    ["/api/sessions/fixture~a/seen", { ended: 100 }],
  ]);
  // A later run that ends is news again.
  await act(async () => progressArrived("fixture~a", ended(300)));
  expect(texts("[data-progress-row] .font-semibold")).toEqual(["첫째"]);
});

it("says that a session at work shows no plan because its Provider has no to-do tool", async () => {
  useUI.setState({ mainView: "overview" });
  const capabilities = { ...provider.capabilities, todoTool: false, reasons: { todoTool: "꺼져 있어 세션의 진행 단계가 보이지 않습니다." } };
  useAppStore.setState({ ...sessionState([row("plain", "계획 없음"), row("rest", "쉬는 세션")]), providers: [{ ...provider, protocol: "v2", capabilities }] });
  progressReplaced({ "fixture~plain": { state: "working", started: Date.now(), signal: Date.now(), phase: "writing" } });
  await render(<DashboardView />);
  expect(get('[data-progress-row="fixture~plain"]').textContent).toContain("할 일 도구 꺼짐");
  expect(get('[data-progress-row="fixture~rest"]').textContent).not.toContain("할 일 도구");
  await act(async () => progressArrived("fixture~plain", { state: "working", started: Date.now(), plan: { done: 1, total: 2, current: "둘째" } }));
  expect(get('[data-progress-row="fixture~plain"]').textContent).not.toContain("할 일 도구");
});

it("updates a running session and its accessible name without rebuilding the closed menus", async () => {
  const menu = vi.spyOn(menus, "ActionMenu");
  const popup = vi.spyOn(menus, "ContextMenuArea");
  const running = row("steady", "처음", { status: "running", updated: 10 });
  useAppStore.setState(sessionState([running]));
  useUI.setState({ mainView: "overview" });
  progressReplaced({ [running.key]: { state: "working", started: 10 } });
  await render(<DashboardView />);
  const selector = '[data-progress-row="fixture~steady"]';
  const button = get(selector + " button[aria-haspopup]");
  menu.mockClear();
  popup.mockClear();
  for (let n = 1; n <= 10; n++) {
    await act(async () => {
      useAppStore.getState().upsertSession({ ...running, title: "제목 " + n, updated: n + 10 });
      progressArrived(running.key, { state: "working", started: 10, phase: "tool", calls: n, tool: { name: "bash", kind: "shell", target: "실행 " + n } });
    });
  }
  expect(get(selector).textContent).toContain("실행 10");
  expect(button.getAttribute("aria-label")).toBe("제목 10 메뉴");
  expect(menu).not.toHaveBeenCalled();
  expect(popup).not.toHaveBeenCalled();
});
