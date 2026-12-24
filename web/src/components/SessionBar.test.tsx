// @vitest-environment happy-dom
import { act } from "react";
import { expect, it, vi } from "vitest";
import { componentFixture, provider, session } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import type { ProgressSummary } from "../lib/types";
import { baseTask } from "../lib/wire-fixtures";
import type { TaskRow } from "../lib/work";
import { useAppStore } from "../store/app-store";
import { progressArrived } from "../store/progress";
import { useToasts } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { reloadWork, taskArrived } from "../store/work";
import { SessionBar } from "./SessionBar";

const detail = {
  plan: [
    { text: "만료 규칙 확인", status: "completed" },
    { text: "만료 검사 테스트 추가", status: "in_progress" },
    { text: "문서 고치기", status: "pending" },
    { text: "버린 일", status: "cancelled" },
  ],
  agents: [
    { id: "call_1", session: "child", kind: "explore", task: "인증 코드 찾기", status: "running", started: 1 },
    { id: "call_2", name: "검토", status: "failed", note: "모델 응답 없음", started: 1000, ended: 9000 },
  ],
  calls: [{ name: "bash", kind: "shell", target: "make test", started: 1 }],
  jobs: [{ id: "j1", text: "npm run dev", started: 1 }],
  files: ["internal/auth/token.go"],
  texts: [],
};
const path = `/api/sessions/${encodeURIComponent(session.key)}/progress`;
let told: object = detail;
let task: TaskRow | undefined;
const { calls, writes, render, get, click, button } = componentFixture(({ url, method, body }) => {
  if (url === path) return told;
  if (url === "/api/work") return { projects: [{ project: "p", tasks: task ? [task] : [], notes: [], closed: 0 }] };
  if (method === "PATCH" && task) return (task = { ...task, ...body, revision: task.revision + 1, updated: task.updated + 1 });
});

const working = (over: Partial<ProgressSummary> = {}): ProgressSummary => ({
  state: "working", started: Date.now() - 360_000, signal: Date.now(), phase: "tool",
  tool: { name: "bash", kind: "shell", target: "go test ./internal/auth", started: Date.now() - 8_000 }, ...over,
});
const bar = (props: Partial<Parameters<typeof SessionBar>[0]> = {}) => (
  <SessionBar session={session} open={false} onOpenChange={() => {}} onReview={() => {}} {...props}>직접 적은 목록</SessionBar>
);

it("is there only when it has something to say", async () => {
  await render(bar());
  expect(document.querySelector("[data-session-bar]")).toBeNull();
  await act(async () => progressArrived(session.key, working()));
  expect(get("[data-session-bar]").textContent).toContain("작업 중명령go test ./internal/auth8초6분");
  // A plan that is done says nothing about a session at rest; one that is not does.
  await act(async () => progressArrived(session.key, { state: "idle", plan: { done: 3, total: 3 } }));
  expect(document.querySelector("[data-session-bar]")).toBeNull();
  await act(async () => progressArrived(session.key, { state: "idle", plan: { done: 2, total: 3, next: "문서 고치기" } }));
  expect(get("[data-session-bar]").textContent).toBe("남은 계획2/3문서 고치기");
});

it("says that the Worktree is prepared first, not what the run before left", async () => {
  const wait = { kind: "prepare", text: "준비" } as const;
  await render(bar());
  await act(async () => progressArrived(session.key, { state: "waiting", since: Date.now() - 8_000, queued: 1, plan: { done: 1, total: 3 }, wait }));
  expect(get("[data-session-bar]").textContent).toBe("기다리는 중준비 명령 실행 중8초");
  await act(async () => progressArrived(session.key, { state: "failed", since: Date.now() - 180_000, ended: 1, outcome: "cut", queued: 1, wait }));
  expect(get("[data-session-bar]").textContent).toBe("실패·중단준비 명령이 실패해 시작하지 못했습니다3분 전");
});

it("keeps the changes to review beside the work, and alone when there is none", async () => {
  const onReview = vi.fn();
  const changes = { total: 5, staged: 2, branch: "feat/login" };
  await render(bar({ changes, onReview }));
  expect(get("[data-session-bar]").textContent).toBe("5개 파일 변경됨스테이지 2feat/loginDiff 리뷰");
  await act(async () => progressArrived(session.key, { state: "reply", since: Date.now() - 240_000, ask: { kind: "permission", text: "rm -rf build" } }));
  expect(get("[aria-expanded]").textContent).toBe("응답 필요승인 요청: rm -rf build4분째 기다림");
  await click(Array.from(document.querySelectorAll("button")).at(-1)!);
  expect(onReview).toHaveBeenCalledOnce();
});

it("shows the plan, the agents, the commands and the files when opened, and leads to an agent's conversation", async () => {
  const openSession = vi.fn();
  useUI.setState({ openSession });
  const child = { ...session, key: "fixture~child", native: "child", parentNative: session.native, title: "인증 코드 조사" };
  useAppStore.setState(sessionState([session, child]));
  progressArrived(session.key, working({ files: 1, agents: { running: 1, failed: 1 } }));
  progressArrived(child.key, working({ tool: { name: "grep", kind: "read", target: "expires", started: Date.now() } }));
  await render(bar({ open: true }));
  const text = get("[data-session-bar]").textContent!;
  expect(text).toContain("에이전트의 계획 (1/3)");
  expect(Array.from(document.querySelectorAll("[data-plan-item]"), (n) => [n.querySelector("[role=img]")!.getAttribute("aria-label"), n.textContent])).toEqual([
    ["마침", "만료 규칙 확인"], ["하는 중", "만료 검사 테스트 추가"], ["남음", "문서 고치기"],
  ]);
  expect(text).toContain("직접 적은 목록");
  // One call is what the line below says already.
  expect(text).not.toContain("지금 하는 일");
  expect(text).toContain("백그라운드 명령 1npm run dev");
  expect(text).toContain("이번 작업이 고친 파일 1internal/auth/token.go");
  const failed = get('[data-progress-agent="call_2"]');
  expect(failed.tagName).toBe("DIV");
  expect(failed.textContent).toBe("검토실패 8초모델 응답 없음");
  const running = get('[data-progress-agent="call_1"]');
  expect(running.textContent).toContain("인증 코드 조사explore작업 중");
  expect(running.textContent).toContain("찾기expires");
  await click(running);
  expect(openSession).toHaveBeenCalledWith(child.key);
});

it("reads the details while open, at most once a second however often the work changes", async () => {
  vi.useFakeTimers();
  progressArrived(session.key, working());
  const onOpenChange = vi.fn();
  await render(bar({ onOpenChange }));
  const reads = () => calls.filter((c) => c.url === path).length;
  expect(reads()).toBe(0);
  await click(get("[aria-expanded=false]"));
  expect(onOpenChange).toHaveBeenCalledWith(true);
  await render(bar({ open: true, onOpenChange }));
  expect(reads()).toBe(1);
  for (let i = 0; i < 5; i++) await act(async () => progressArrived(session.key, working({ calls: i })));
  expect(reads()).toBe(1);
  await act(async () => vi.advanceTimersByTimeAsync(1000));
  expect(reads()).toBe(2);
  await render(bar({ onOpenChange }));
  await act(async () => progressArrived(session.key, working({ calls: 9 })));
  await act(async () => vi.advanceTimersByTimeAsync(5000));
  expect(reads()).toBe(2);
  expect(button).toBeTruthy();
});

it("says why there is no plan when the Provider has no to-do tool, and leads to where it is turned on", async () => {
  const openProviders = vi.fn();
  useUI.setState({ openProviders });
  told = { ...detail, plan: [], agents: [], calls: [], jobs: [], files: [] };
  const capabilities = { ...provider.capabilities, todoTool: false, reasons: { todoTool: "꺼져 있어 세션의 진행 단계가 보이지 않습니다." } };
  useAppStore.setState({ ...sessionState([session]), providers: [{ ...provider, protocol: "v2", capabilities }] });
  progressArrived(session.key, working());
  await render(bar({ open: true }));
  expect(get("[data-session-bar]").textContent).toContain("할 일 도구가 꺼져 있어 진행 단계가 보이지 않습니다.");
  await click("Provider 관리에서 켜기");
  expect(openProviders).toHaveBeenCalledOnce();
  // Not before the Daemon knows what the running process has.
  await act(async () => useAppStore.setState({ providers: [{ ...provider, protocol: "v2", capabilities: { ...capabilities, reasons: {} } }] }));
  expect(get("[data-session-bar]").textContent).not.toContain("할 일 도구");
});

it("has the task the session was given on top, also when the session rests, and completes it with a way back", async () => {
  const openWork = vi.fn();
  useUI.setState({ openWork });
  const given = (target: string) => [{ kind: "session" as const, target, role: "assigned" as const, created: 1 }];
  task = { ...baseTask, number: 7, status: "review", met: 2, total: 3, links: given(session.key) };
  useAppStore.setState({ authState: "authenticated" });
  await render(bar());
  await act(async () => reloadWork());
  const line = () => document.querySelector<HTMLElement>("[data-session-task]");
  expect(line()!.textContent).toContain("확인 필요#7 로그인 고치기완료 조건 3개 중 2개 충족");
  expect(document.querySelector("[aria-expanded]")).toBeNull();
  await click(get('[title="작업 열기"]'));
  expect(openWork).toHaveBeenCalledWith(undefined, { kind: "task", project: "p", id: "t1" });

  await click("#7 완료");
  expect(writes().at(-1)!.body).toEqual({ revision: 1, status: "done" });
  expect(line()).toBeNull();
  const told = useToasts.getState().items.at(-1)!;
  expect(told).toMatchObject({ title: "#7 작업을 완료했습니다", action: { label: "되돌리기" } });
  await act(async () => told.action!.run());
  expect(writes().at(-1)!.body).toEqual({ revision: 2, status: "review" });
  expect(line()).not.toBeNull();

  // An agent that only wrote on a task, or had it before another session, is not at work on it.
  await act(async () => taskArrived("p", (task = { ...task!, revision: 9, updated: 9, links: [...given(session.key), { kind: "session", target: "fixture~other", role: "assigned", created: 2 }] })));
  expect(line()).toBeNull();
  await act(async () => taskArrived("p", (task = { ...task!, revision: 10, updated: 10, links: [{ kind: "session", target: session.key, created: 3 }] })));
  expect(line()).toBeNull();
  task = undefined;
});
