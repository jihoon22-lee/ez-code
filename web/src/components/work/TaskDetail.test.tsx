// @vitest-environment happy-dom
// What a user would lose by a mistake in the panel of an open task: text that
// is typed and not saved, and what others changed meanwhile.
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, project, session } from "../../../tests/component-fixture";
import { flowOf } from "../../../tests/flow-fixture";
import { hookRunOf, hooksOf } from "../../../tests/hooks-fixture";
import type { Task, TaskChange } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { reloadWork } from "../../store/work";
import { keepWorkDraft } from "../../store/work-drafts";
import { TaskDetail } from "./TaskDetail";
import { textKey } from "./use-text-draft";

let task: Task | undefined;
let ids = 100;
/** The Daemon answers a change only then. */
let held: Promise<unknown> | undefined;
/** It fails with the next change. */
let refuse = false;
/** Of the Workspace the task is worked on in. */
let flow: unknown;

const { render, get, button, click, writes } = componentFixture(async ({ url, method, body }) => {
  if (url.startsWith("/api/schedules")) return { timezone: "Asia/Seoul", offset: 540, now: Date.now(), schedules: [] };
  if (url.includes("/git/hook-runs/")) return new Promise(() => {});
  if (url.endsWith("/git/hooks")) return hooksOf({ enabled: true, run: hookRunOf("running") });
  if (url.startsWith("/api/workspaces/")) return flow;
  if (url.startsWith("/api/work")) return { projects: [{ project: "p", tasks: task ? [task] : [], notes: [], closed: 0 }] };
  if (!url.startsWith("/api/projects/p/tasks/t")) return undefined;
  if (!task) return new Response("찾을 수 없습니다.", { status: 404 });
  if (method === "PATCH") {
    await held;
    if (refuse) {
      refuse = false;
      return new Response("잠시 뒤 다시 시도하세요.", { status: 503 });
    }
    const { revision, marks, criteria, comment: _, move: __, ...fields } = body as unknown as { revision: number } & TaskChange;
    if (revision !== task.revision) return new Response("그사이 바뀌었습니다.", { status: 409, headers: { "Ez-Error": "task-changed" } });
    if (fields.due && task.starts && fields.due < task.starts) return new Response("시작일은 마감일보다 늦을 수 없습니다.", { status: 400 });
    changed({ ...fields, criteria: (criteria ?? task.criteria).map((c) => (marks?.[0].id === c.id ? { ...c, met: marks[0].met, by: "user", at: ++ids } : c)) });
  }
  return task;
});

function changed(what: Partial<Task>) {
  task = { ...task!, ...what, revision: task!.revision + 1, updated: ++ids, history: [...task!.history, { id: ids, at: ids, actor: "user", kind: "edited", text: "title" }] };
}
/** Somebody else changes the task, and the lists hear of it. */
async function elsewhere(what: Partial<Task>) {
  changed(what);
  await act(async () => reloadWork());
  await settled();
}
const settled = () => act(async () => void (await new Promise((done) => setTimeout(done, 20))));
const show = async () => {
  await render(<TaskDetail project={project.id} id="t" onClose={() => {}} />);
  await settled();
};
const field = (label: string) => get<HTMLTextAreaElement>(`textarea[aria-label="${label}"]`);
const text = () => document.body.textContent ?? "";

beforeEach(async () => {
  for (const name of ["title", "body", "criterion-c1", "new-criterion"]) keepWorkDraft(textKey("t", name), null);
  task = {
    id: "t", number: 3, title: "로그인 고치기", status: "review", priority: 0, starts: "2026-12-20", author: "user", revision: 1, created: 1, updated: 1, body: "처음 글",
    links: [{ kind: "session", target: session.key, label: "일정 점검", role: "assigned", created: 5 }],
    criteria: [
      { id: "c1", text: "빌드된다", met: true, by: "agent", note: "CI 통과", at: 5 },
      { id: "c2", text: "테스트가 있다", met: true, by: "user", at: 6 },
    ],
    history: [{ id: 1, at: 1, actor: "user", kind: "created" }],
  };
  flow = { git: false, changed: {}, open: {}, checks: [] };
  useAppStore.setState({ authState: "authenticated" });
  await act(async () => reloadWork());
});

it("leads from a check in the history to what it printed", async () => {
  task!.history.push({ id: 2, at: 2, actor: "app", kind: "check", from: "run_1", to: "failed", text: "단위 시험" });
  await show();
  expect(text()).toContain("‘단위 시험’ 검사가 실패했습니다");
  await click("출력 보기");
  expect(useUI.getState().flowDialog).toEqual({ kind: "output", run: "run_1" });
});

it("shows both versions of a text that was changed elsewhere, and saves the user's only when told to", async () => {
  await show();
  await click("편집");
  await input(field("내용"), "내 글");
  await elsewhere({ body: "남의 글" });
  // What the user types stays while the panel reads the task again.
  expect(field("내용").value).toBe("내 글");
  await click("저장");
  await settled();
  expect(text()).toContain("남의 글");
  expect(task!.body).toBe("남의 글");
  await click("내 글로 저장");
  await settled();
  expect(task!.body).toBe("내 글");
  expect(document.querySelector('textarea[aria-label="내용"]')).toBeNull();
});

it("opens again with the text that was not saved, and knows what it began from", async () => {
  await show();
  await click("편집");
  await input(field("내용"), "내 글");
  await render(null);
  await elsewhere({ body: "남의 글" });
  await show();
  expect(field("내용").value).toBe("내 글");
  await click("저장");
  await settled();
  expect(task!.body).toBe("남의 글");
  expect(button("바뀐 글 쓰기")).toBeTruthy();
});

it("asks before it throws a written text away", async () => {
  await show();
  await click("편집");
  await input(field("내용"), "내 글");
  await click("취소");
  expect(field("내용").value).toBe("내 글");
  await click("버리기");
  await settled();
  expect(document.querySelector('textarea[aria-label="내용"]')).toBeNull();
  expect(writes()).toEqual([]);
});

it("saves the title with Enter, not with the Enter of an input method, and puts it back with Escape", async () => {
  await show();
  await input(field("제목"), "로그인 고치");
  await key(field("제목"), "Enter", { isComposing: true });
  expect(writes()).toEqual([]);
  await key(field("제목"), "Escape");
  expect(field("제목").value).toBe("로그인 고치기");
  await input(field("제목"), "로그인 다시 만들기");
  await key(field("제목"), "Enter");
  await settled();
  expect(task!.title).toBe("로그인 다시 만들기");
});

/** Saves a title and types while the answer is out, which `daemon` decides. */
async function typeWhileSaving(texts: string[], daemon?: () => void) {
  const answer = pending<void>();
  held = answer.promise;
  await input(field("제목"), "로그인 다시 만들기");
  await key(field("제목"), "Enter");
  for (const text of texts) await input(field("제목"), text);
  held = undefined;
  daemon?.();
  await act(async () => answer.resolve());
  await settled();
}

it("keeps what is typed while the line is being saved, also when it is the old text again", async () => {
  await show();
  await typeWhileSaving(["로그인 고치기"]);
  expect(field("제목").value).toBe("로그인 고치기");
  await key(field("제목"), "Enter");
  await settled();
  expect(task!.title).toBe("로그인 고치기");
  expect(writes()).toHaveLength(2);
});

it("still has the text when its save fails after the user typed and took it back", async () => {
  await show();
  await typeWhileSaving(["로그인 다시 만들기!", "로그인 다시 만들기"], () => { refuse = true; });
  expect(field("제목").value).toBe("로그인 다시 만들기");
  await click("다시 시도");
  await settled();
  expect(task!.title).toBe("로그인 다시 만들기");
});

it("takes no failed save for the change of somebody else", async () => {
  await show();
  await typeWhileSaving(["로그인 다시 만들기 2"], () => { refuse = true; });
  await click("다시 시도");
  await settled();
  expect(task!.title).toBe("로그인 다시 만들기 2");
  expect(text()).not.toContain("바뀌었습니다");
});

it("shows why a day was refused and the day that is saved", async () => {
  await show();
  const due = Array.from(document.querySelectorAll<HTMLInputElement>('input[type="date"]'))[1];
  await input(due, "2026-12-01");
  await settled();
  expect(text()).toContain("시작일은 마감일보다 늦을 수 없습니다.");
  expect(due.value).toBe("");
});

it("tells the marks of an agent from those of the user", async () => {
  await show();
  expect(Array.from(document.querySelectorAll<HTMLElement>("[data-criterion]"), (c) => c.dataset.criterion)).toEqual(["agent", "user"]);
  expect(text()).toContain("에이전트가 확인: CI 통과");
  await click(get('[role="checkbox"]'));
  await settled();
  expect(writes()[0].body).toEqual({ revision: 1, marks: [{ id: "c1", met: false }] });
});

it("keeps what was written for a criterion that somebody replaced", async () => {
  await show();
  await input(field("완료 조건의 내용"), "빌드가 경고 없이 된다");
  await elsewhere({ criteria: [{ id: "c9", text: "다른 조건", met: false }] });
  expect(text()).toContain("빌드가 경고 없이 된다");
  // Also when the panel is opened anew, where nothing tells what was there before.
  await render(null);
  await show();
  expect(text()).toContain("빌드가 경고 없이 된다");
  refuse = true;
  await click("새 조건으로 추가");
  await settled();
  expect(text()).toContain("잠시 뒤 다시 시도하세요.");
  expect(text()).toContain("빌드가 경고 없이 된다");
  await click("버리기");
  expect(text()).not.toContain("빌드가 경고 없이 된다");
});

it("leaves nothing of a criterion the user removed", async () => {
  await show();
  await input(field("완료 조건의 내용"), "빌드가 경고 없이 된다");
  await click(get('[aria-label="‘빌드된다’ 조건 삭제"]'));
  await settled();
  expect(task!.criteria.map((c) => c.id)).toEqual(["c2"]);
  expect(text()).not.toContain("빌드가 경고 없이 된다");
});

it("takes the next step and says when somebody was faster", async () => {
  await show();
  changed({ status: "done" });
  await click("완료");
  await settled();
  // It was what the user wanted.
  expect(button("다시 열기")).toBeTruthy();
  changed({ status: "held" });
  await click("다시 열기");
  await settled();
  expect(task!.status).toBe("held");
  expect(text()).toContain("그사이 다른 곳에서 ‘보류’ 상태가 되었습니다.");
});

it("shows the hooks that run on the work, once it is known to have a Git", async () => {
  await show();
  expect(text()).toContain("변경과 PR");
  expect(document.querySelector("[data-hook-run]")).toBeNull();
  flow = flowOf();
  await act(async () => void (await workspaceFlow.reload("w")));
  await settled();
  expect(get("[data-hook-run=running]").textContent).toContain("커밋하면서 Hook을 실행하는 중");
});

it("leads to the session that has the task, and says so when the page does not know it", async () => {
  task = { ...task!, status: "doing" };
  await show();
  const open = vi.fn();
  useUI.setState({ openSession: open });
  await click("열기");
  expect(open).toHaveBeenCalledWith(session.key);
  expect(button("세션 열기")).toBeTruthy();
  await elsewhere({ links: [{ kind: "session", target: "fixture~gone", label: "옛 세션", role: "assigned", created: 5 }] });
  expect(text()).toContain("이 세션은 목록에 없습니다.");
  expect(button("다시 맡기기")).toBeTruthy();
});

it("says that the task was deleted and still shows what was not saved", async () => {
  await show();
  await click("편집");
  await input(field("내용"), "내 글");
  await input(field("완료 조건의 내용"), "빌드가 경고 없이 된다");
  task = undefined;
  await act(async () => reloadWork());
  await settled();
  expect(text()).toContain("삭제된 작업입니다");
  expect(text()).toContain("내 글");
  expect(text()).toContain("빌드가 경고 없이 된다");
});
