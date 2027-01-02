// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, provider, session } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import type { ProgressSummary } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { progressArrived } from "../store/progress";
import { useUI } from "../store/ui-store";
import { ProgressLine } from "./ProgressLine";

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
const { calls, render, get, click } = componentFixture(({ url }) => {
  if (url === path) return told;
});

const NOW = 1_800_000_000_000;
beforeEach(() => void vi.useFakeTimers({ toFake: ["Date"], now: NOW }));
const minutes = (n: number) => NOW - n * 60_000;
const working = (over: Partial<ProgressSummary> = {}): ProgressSummary => ({
  state: "working", started: minutes(6), signal: NOW, phase: "tool",
  tool: { name: "bash", kind: "shell", target: "go test ./internal/auth", started: NOW - 8_000 }, ...over,
});
const line = (props: Partial<Parameters<typeof ProgressLine>[0]> = {}) => (
  <ProgressLine session={session} open={false} onOpenChange={() => {}} {...props}>직접 적은 목록</ProgressLine>
);
/** What is drawn of the line, without what is only read out. */
const says = () => get("[data-progress-line] button").textContent;
const state = () => get("[data-progress-line] [role=status]").textContent;
const gone = () => document.querySelector("[data-progress-line]") === null;

const plan = { done: 4, total: 5, current: "재시도 시험 작성" };

it.each<[string, ProgressSummary, string, string]>([
  ["works", working(), "실행 중", "명령go test ./internal/auth8초6분"],
  ["works on a plan", working({ plan }), "실행 중", "4/5재시도 시험 작성명령go test ./internal/auth8초6분"],
  ["thinks", working({ phase: "thinking", tool: undefined }), "실행 중", "생각하는 중6분"],
  ["waits for an answer, and does not repeat what is asked", { state: "reply", since: minutes(4), ask: { kind: "permission", text: "rm -rf build" } }, "응답 필요", "응답을 기다리는 중4분"],
  ["waits for an answer within a plan", { state: "reply", since: minutes(4), plan, ask: { kind: "permission", text: "rm -rf build" } }, "응답 필요", "4/5재시도 시험 작성4분째 기다림"],
  ["waits for a command in the background", { state: "waiting", since: minutes(3), plan, wait: { kind: "job", text: "npm run dev" } }, "기다리는 중", "백그라운드 명령npm run dev3분"],
  ["has its work checked", { state: "waiting", since: minutes(3), wait: { kind: "checks" } }, "기다리는 중", "마친 일을 검사하는 중3분"],
  ["failed", { state: "failed", outcome: "failed", ended: minutes(3), plan, note: { level: "error", text: "no credit left", at: 1 } }, "실패·중단", "실패: no credit left3분 전"],
  ["failed and was seen", { state: "idle", outcome: "failed", ended: minutes(3), plan, note: { level: "error", text: "no credit left", at: 1 } }, "쉬는 중", "실패: no credit left3분 전"],
  ["failed without a word", { state: "idle", outcome: "failed", ended: minutes(3) }, "쉬는 중", "실행이 실패했습니다3분 전"],
])("tells of a session that %s", async (_, summary, name, text) => {
  progressArrived(session.key, summary);
  await render(line());
  expect([state(), says()]).toEqual([name, text]);
});

it.each<[string, ProgressSummary]>([
  ["at rest", { state: "idle", outcome: "succeeded", ended: 1 }],
  ["at rest before its plan was done", { state: "idle", outcome: "interrupted", ended: 1, plan }],
  ["done", { state: "done", outcome: "succeeded", ended: 1, files: 3 }],
  // The conversation ends with a note about it.
  ["cut", { state: "failed", outcome: "cut", ended: 1 }],
  // The strip above the composer tells of it, with what can be done.
  ["whose Worktree is prepared", { state: "waiting", since: 1, queued: 1, wait: { kind: "prepare" } }],
  ["whose Worktree could not be prepared", { state: "failed", since: 1, outcome: "failed", queued: 1, wait: { kind: "prepare" } }],
])("is not there for a session %s", async (_, summary) => {
  progressArrived(session.key, summary);
  await render(line());
  expect(gone()).toBe(true);
});

it("has a second line only for what the first one leaves out", async () => {
  const second = () => Array.from(document.querySelectorAll("[data-progress-remark]"), (el) => el.textContent);
  progressArrived(session.key, working({ queued: 2 }));
  await render(line());
  // The prompts that wait are listed below it.
  expect(second()).toEqual([]);
  await act(async () => progressArrived(session.key, working({ agents: { running: 2 }, repeat: 6 })));
  expect(second()).toEqual(["서브에이전트 2개 실행", "같은 호출 6회 반복"]);
  await act(async () => {
    useAppStore.setState((s) => ({ stream: { ...s.stream, status: "open" } }));
    progressArrived(session.key, working({ signal: minutes(4) }));
  });
  expect(says()).toContain("4분째 새 신호 없음");
  // That it waits for its agents is what it does, and with a plan it stands below that.
  const delegating = { phase: "agents", tool: undefined, agents: { running: 2, waiting: 1 } } as const;
  await act(async () => progressArrived(session.key, working(delegating)));
  expect([says(), second()]).toEqual(["서브에이전트 2개 실행, 1개 대기6분", []]);
  await act(async () => progressArrived(session.key, working({ ...delegating, plan })));
  expect([says(), second()]).toEqual(["4/5재시도 시험 작성서브에이전트 2개 실행, 1개 대기6분", ["서브에이전트 2개 실행, 1개 대기"]]);
  // And they go on while one of them asks.
  await act(async () => progressArrived(session.key, { state: "reply", since: minutes(1), ...delegating, ask: { kind: "permission", agent: "child" } }));
  expect([says(), second()]).toEqual(["응답을 기다리는 중서브에이전트 2개 실행, 1개 대기1분", ["서브에이전트 2개 실행, 1개 대기"]]);
});

it("opens at rest as well, where its menu opens it, and is put away from there", async () => {
  const onOpenChange = vi.fn();
  progressArrived(session.key, { state: "idle", outcome: "succeeded", plan: { done: 2, total: 3, next: "문서 고치기" } });
  await render(line({ open: true, onOpenChange }));
  await vi.waitFor(() => expect(get("[data-progress-line]").textContent).toContain("백그라운드 명령 1npm run dev"));
  expect([state(), says()]).toEqual(["쉬는 중", "2/3문서 고치기"]);
  await click(get("[aria-expanded=true]"));
  expect(onOpenChange).toHaveBeenCalledWith(false);
  await act(async () => progressArrived(session.key, { state: "idle", outcome: "succeeded", plan: { done: 3, total: 3 } }));
  expect(says()).toBe("쉬는 중");
  await render(line());
  expect(gone()).toBe(true);
});

it("shows the plan, the agents, the commands and the files when opened, and leads to an agent's conversation", async () => {
  const openSession = vi.fn();
  useUI.setState({ openSession });
  const child = { ...session, key: "fixture~child", native: "child", parentNative: session.native, title: "인증 코드 조사" };
  useAppStore.setState(sessionState([session, child]));
  progressArrived(session.key, working({ files: 1, agents: { running: 1, failed: 1 } }));
  progressArrived(child.key, working({ tool: { name: "grep", kind: "read", target: "expires", started: NOW } }));
  await render(line({ open: true }));
  const text = get("[data-progress-line]").textContent!;
  expect(text).toContain("에이전트의 계획 (1/3)");
  expect(Array.from(document.querySelectorAll("[data-plan-item]"), (n) => [n.querySelector("[role=img]")!.getAttribute("aria-label"), n.textContent])).toEqual([
    ["마침", "만료 규칙 확인"], ["하는 중", "만료 검사 테스트 추가"], ["남음", "문서 고치기"],
  ]);
  expect(text).toContain("직접 적은 목록");
  // One call is what the line says already.
  expect(text).not.toContain("지금 하는 일");
  expect(text).toContain("백그라운드 명령 1npm run dev");
  expect(text).toContain("이번 실행에서 고친 파일 1internal/auth/token.go");
  const failed = get('[data-progress-agent="call_2"]');
  expect(failed.tagName).toBe("DIV");
  expect(failed.textContent).toBe("검토실패 8초모델 응답 없음");
  const running = get('[data-progress-agent="call_1"]');
  expect(running.textContent).toContain("인증 코드 조사explore실행 중");
  expect(running.textContent).toContain("찾기expires");
  await click(running);
  expect(openSession).toHaveBeenCalledWith(child.key);
});

it("reads the details while open, at most once a second however often the work changes", async () => {
  vi.useFakeTimers();
  progressArrived(session.key, working());
  const onOpenChange = vi.fn();
  await render(line({ onOpenChange }));
  const reads = () => calls.filter((c) => c.url === path).length;
  expect(reads()).toBe(0);
  await click(get("[aria-expanded=false]"));
  expect(onOpenChange).toHaveBeenCalledWith(true);
  await render(line({ open: true, onOpenChange }));
  expect(reads()).toBe(1);
  for (let i = 0; i < 5; i++) await act(async () => progressArrived(session.key, working({ calls: i })));
  expect(reads()).toBe(1);
  await act(async () => vi.advanceTimersByTimeAsync(1000));
  expect(reads()).toBe(2);
  await render(line({ onOpenChange }));
  await act(async () => progressArrived(session.key, working({ calls: 9 })));
  await act(async () => vi.advanceTimersByTimeAsync(5000));
  expect(reads()).toBe(2);
});

it("says why there is no plan when the Provider has no to-do tool, and leads to where it is turned on", async () => {
  const openProviders = vi.fn();
  useUI.setState({ openProviders });
  told = { ...detail, plan: [], agents: [], calls: [], jobs: [], files: [] };
  const capabilities = { ...provider.capabilities, todoTool: false, reasons: { todoTool: "꺼져 있어 세션의 진행 단계가 보이지 않습니다." } };
  useAppStore.setState({ ...sessionState([session]), providers: [{ ...provider, protocol: "v2", capabilities }] });
  progressArrived(session.key, working());
  await render(line({ open: true }));
  expect(get("[data-progress-line]").textContent).toContain("할 일 도구가 꺼져 있어 진행 단계가 보이지 않습니다.");
  await click("Provider 관리에서 켜기");
  expect(openProviders.mock.calls).toEqual([[provider.id]]);
  // Not before the Daemon knows what the running process has.
  await act(async () => useAppStore.setState({ providers: [{ ...provider, protocol: "v2", capabilities: { ...capabilities, reasons: {} } }] }));
  expect(get("[data-progress-line]").textContent).not.toContain("할 일 도구");
});
