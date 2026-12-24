// @vitest-environment happy-dom
// The two dialogs that ask a session about a task: a review against its
// criteria, and the note another session goes on with.
import { beforeEach, expect, it } from "vitest";
import { componentFixture, provider, session, type Call } from "../../../tests/component-fixture";
import type { Task } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { getFocusedSessionKey, useUI } from "../../store/ui-store";
import { HandoffDialog } from "./HandoffDialog";
import { TaskReviewDialog } from "./TaskReviewDialog";

const task: Task = {
  id: "t1", number: 7, title: "만료 처리", project: "p", status: "review", priority: 0, author: "user", revision: 3, created: 1, updated: 1, total: 2, met: 1,
  links: [{ kind: "session", target: session.key, role: "assigned", created: 5 }], history: [],
} as unknown as Task;
const note = { id: "n1", title: "인계: 일정 점검", project: "p", revision: 1, created: 1, updated: 1 };
let answer: (call: Call) => unknown;
const { render, button, get, click, writes } = componentFixture((call) => {
  if (call.url === "/api/work") return { projects: [{ project: "p", tasks: [task], notes: [], closed: 0 }] };
  return answer(call);
});
const text = () => document.querySelector("[role=dialog]")?.textContent ?? "";
let closed = 0;
const onClose = () => void closed++;
const reviewable = { ...provider, capabilities: { ...provider.capabilities, readOnlyGitReview: true } };

beforeEach(() => {
  closed = 0;
  useAppStore.setState({ providers: [reviewable, { ...provider, id: "other", name: "리뷰 못 함" }] });
});

it("has a Provider that can only read hold the changes against the criteria", async () => {
  let lost = true;
  answer = () => {
    if (lost) return (lost = false), Promise.reject(new TypeError("Failed to fetch"));
    return { session: "fixture~ses_review", workspace: "w", task };
  };
  await render(<TaskReviewDialog task={{ ...task, project: "p" }} onClose={onClose} />);
  const selects = document.querySelectorAll<HTMLSelectElement>("[role=dialog] select");
  expect(Array.from(selects, (s) => s.options.length)).toEqual([1, 2, 3]);
  expect(text()).toContain("완료 조건 2개");
  await click("리뷰 맡기기");
  expect(get("[role=alert]").textContent).toContain("두 번 맡기지 않습니다");
  await click("리뷰 맡기기");
  const [first, again] = writes();
  expect(first.url).toBe("/api/projects/p/tasks/t1/review");
  expect(first.body).toEqual({ requestId: expect.stringMatching(/^[0-9a-f]{32}$/), provider: "fixture", model: "mock/one", variant: "" });
  expect(again.body).toEqual(first.body);
  expect(closed).toBe(1);
  useToasts.getState().items[0].action!.run();
  expect(getFocusedSessionKey(useUI.getState())).toBe("fixture~ses_review");
});

it("says that no Provider can review", async () => {
  useAppStore.setState({ providers: [provider] });
  await render(<TaskReviewDialog task={{ ...task, project: "p" }} onClose={onClose} />);
  expect(text()).toContain("읽기 전용 리뷰를 할 수 있는 Provider가 실행 중이 아닙니다.");
  expect(button("리뷰 맡기기").disabled).toBe(true);
});

it("makes the note once, and gives its task to a new session", async () => {
  useAppStore.setState({ authState: "authenticated" });
  let lost = true;
  answer = () => {
    if (lost) return (lost = false), Promise.reject(new TypeError("Failed to fetch"));
    return { note, task: "t1", asked: true };
  };
  await render(<HandoffDialog session={session.key} onClose={onClose} />);
  await click("인계 노트 만들기");
  expect(get("[role=alert]").textContent).toContain("두 번 만들지 않습니다");
  await click("인계 노트 만들기");
  const [first, again] = writes();
  expect(first.url).toBe(`/api/sessions/${encodeURIComponent(session.key)}/handoff`);
  expect(again.body).toEqual(first.body);
  expect(text()).toContain("‘인계: 일정 점검’ 메모를 만들었습니다.");
  expect(text()).toContain("세션에 설명을 덧붙여 달라고 했습니다.");
  await click("새 세션에 이어서");
  expect(useUI.getState().workDialog).toMatchObject({ kind: "assign", task: { id: "t1" }, fresh: true });
});

it("makes a task of work that is none, and says what a session without the tools cannot add", async () => {
  useAppStore.setState({ providers: [{ ...provider, pluginPolicy: "disabled" }] });
  answer = () => ({ note, asked: false });
  await render(<HandoffDialog session={session.key} onClose={onClose} />);
  expect(text()).toContain("세션의 설명은 덧붙지 않습니다");
  await click("인계 노트 만들기");
  expect(text()).toContain("ez-code가 확인한 사실만 적었습니다");
  await click("새 세션에 이어서");
  expect(useUI.getState().workDialog).toEqual({ kind: "new", project: "p", draft: { title: "일정 점검", links: [{ kind: "note", target: "n1", label: "인계: 일정 점검" }] } });
});
