// The editor against a Daemon that keeps one task by the rules of
// internal/tasks: a change needs the latest revision, an edited criterion gets
// another ID, and every change is in the history.
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Task, TaskChange, TaskCriterion } from "../../lib/work";
import { useToasts } from "../../store/toast-store";
import { createTaskEditor, type TaskEditor } from "./task-editor";

let task: Task;
let ids: number;
let editor: TaskEditor;
/** The changes the Daemon was sent, with the revision each was made on. */
let sent: ({ revision: number } & TaskChange)[];
/** Runs once before the Daemon looks at the next change. */
let meanwhile: (() => void) | undefined;
let offline: boolean;

/** Somebody else, or the Daemon itself, changes the task. */
function changed(what: Partial<Task>, collides = true) {
  const entry = { id: ++ids, at: ids, actor: "agent" as const, kind: "edited" as const };
  task = { ...task, ...what, revision: task.revision + (collides ? 1 : 0), updated: ids, history: [...task.history, entry] };
}

function criteriaAs(list: TaskCriterion[]): TaskCriterion[] {
  return list.map((c) => {
    const old = task.criteria.find((x) => x.id === c.id && x.text === c.text);
    return old ? { ...old, met: c.met } : { id: `c${++ids}`, text: c.text, met: c.met };
  });
}

function patch({ revision, marks, criteria, ...fields }: { revision: number } & TaskChange): Response {
  if (revision !== task.revision) return new Response("그사이 바뀌었습니다.", { status: 409, headers: { "Ez-Error": "task-changed" } });
  if (fields.title === "") return new Response("제목을 적어야 합니다.", { status: 400 });
  const { comment: _, move: __, ...edits } = fields;
  const list = criteria ? criteriaAs(criteria) : task.criteria;
  changed({ ...edits, criteria: list.map((c) => (marks?.[0].id === c.id ? { ...c, met: marks[0].met, by: "user", note: undefined, at: ids + 1 } : c)) });
  return Response.json(task);
}

beforeEach(async () => {
  ids = 10;
  sent = [];
  meanwhile = undefined;
  offline = false;
  task = {
    id: "t", number: 3, title: "가", status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], body: "처음",
    criteria: [{ id: "c1", text: "빌드된다", met: false }, { id: "c2", text: "테스트가 있다", met: false }],
    history: [{ id: 1, at: 1, actor: "user", kind: "created" }],
  };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    if (offline) throw new TypeError("offline");
    if (init.method === "PATCH") {
      meanwhile?.();
      meanwhile = undefined;
      const body = JSON.parse(String(init.body)) as { revision: number } & TaskChange;
      sent.push(body);
      return patch(body);
    }
    if (url.endsWith("/comments")) changed({}, false);
    return Response.json(task);
  });
  editor = createTaskEditor("p", "t");
  editor.look(undefined);
  await vi.waitFor(() => expect(editor.state.getState().task).toBeTruthy());
});
afterEach(() => {
  vi.unstubAllGlobals();
  useToasts.setState({ items: [] });
});

const shown = () => editor.state.getState().task!;

it("makes quick edits one after another, each on the revision the one before answered", async () => {
  const outcomes = await Promise.all([
    editor.set("title", "나", "가"),
    // The page still showed what was there before the first.
    editor.set("priority", 1, 0),
    editor.set("priority", -1, 0),
    editor.set("title", "다", "가"),
  ]);
  expect(outcomes).toEqual(Array(4).fill({ ok: true }));
  expect(sent.map((s) => s.revision)).toEqual([1, 2, 3, 4]);
  expect(shown()).toMatchObject({ title: "다", priority: -1, revision: 5 });
});

it("makes a change on the new revision when something else was changed", async () => {
  meanwhile = () => changed({ status: "doing" });
  expect(await editor.set("body", "내 글", "처음")).toEqual({ ok: true });
  expect(sent.map((s) => s.revision)).toEqual([1, 2]);
  expect(task).toMatchObject({ body: "내 글", status: "doing" });
});

it("gives back the other text when the same field was changed, and writes over it only when asked again", async () => {
  meanwhile = () => changed({ body: "남의 글" });
  expect(await editor.set("body", "내 글", "처음")).toEqual({ ok: false, theirs: "남의 글" });
  expect(task.body).toBe("남의 글");
  expect(await editor.set("body", "내 글", "남의 글")).toEqual({ ok: true });
  expect(task.body).toBe("내 글");
});

it("also when the panel has read the new revision before the user saves", async () => {
  changed({ body: "남의 글" });
  editor.reload();
  await vi.waitFor(() => expect(shown().revision).toBe(2));
  expect(await editor.set("body", "내 글", "처음")).toEqual({ ok: false, theirs: "남의 글" });
  expect(sent).toEqual([]);
});

it("does not take what it read long ago for the change of somebody else", async () => {
  // The lists knew the new priority first; the panel's own copy is still the old one.
  changed({ priority: 1 });
  expect(await editor.set("priority", 0, 1)).toEqual({ ok: true });
  expect(task.priority).toBe(0);
});

it("takes a change that arrived although its answer did not for made", async () => {
  meanwhile = () => changed({ body: "내 글" });
  expect(await editor.set("body", "내 글", "처음")).toEqual({ ok: true });
  expect(sent).toHaveLength(1);
});

it("tells why a change was refused, and the next one is made all the same", async () => {
  const [refused, next] = await Promise.all([editor.set("title", "", "가"), editor.set("due", "2026-12-30", "")]);
  expect(refused).toEqual({ ok: false, problem: "제목을 적어야 합니다." });
  expect(next).toEqual({ ok: true });
  expect(task).toMatchObject({ title: "가", due: "2026-12-30" });
});

it("changes the criteria as they are now, with the mark an agent made meanwhile", async () => {
  const [first, second] = task.criteria;
  const mark = () => changed({ criteria: task.criteria.map((c) => (c.id === "c1" ? { ...c, met: true, by: "agent", note: "CI 통과", at: 50 } : c)) });
  meanwhile = mark;
  expect(await editor.addCriterion("문서가 있다")).toEqual({ ok: true });
  expect(await editor.editCriterion(second, "테스트가 통과한다")).toEqual({ ok: true });
  expect(task.criteria.map((c) => c.text)).toEqual(["빌드된다", "테스트가 통과한다", "문서가 있다"]);
  expect(task.criteria[0]).toMatchObject({ met: true, by: "agent", note: "CI 통과" });
  // It has another ID now, and is still the one the user began with.
  expect(task.criteria[1].id).not.toBe("c2");
  expect(editor.origin(task.criteria[1].id)).toBe("c2");
  expect(await editor.editCriterion(second, "테스트가 모두 통과한다")).toEqual({ ok: true });
  expect(await editor.removeCriterion(first)).toEqual({ ok: true });
  expect(task.criteria.map((c) => c.text)).toEqual(["테스트가 모두 통과한다", "문서가 있다"]);
});

it("does not edit a criterion that has become another", async () => {
  const [first] = task.criteria;
  meanwhile = () => changed({ criteria: [{ id: "c9", text: "Windows에서도 빌드된다", met: false }] });
  expect(await editor.editCriterion(first, "빌드가 된다")).toEqual({ ok: false, theirs: null });
  expect(task.criteria.map((c) => c.text)).toEqual(["Windows에서도 빌드된다"]);
});

it("marks quickly back and forth, but not over a note the user has not seen", async () => {
  const [first] = task.criteria;
  expect(await Promise.all([editor.mark(first, true), editor.mark(first, false), editor.mark(first, true)])).toEqual(Array(3).fill({ ok: true }));
  expect(task.criteria[0].met).toBe(true);
  const [seen] = task.criteria;
  meanwhile = () => changed({ criteria: task.criteria.map((c) => ({ ...c, by: "agent", note: "Windows에서는 실패", at: 90 })) });
  expect(await editor.mark(seen, false)).toEqual({ ok: false, theirs: null });
  expect(task.criteria[0].note).toBe("Windows에서는 실패");
});

it("keeps the newer of two answers", async () => {
  const old = task;
  await editor.comment("확인했습니다");
  const now = shown();
  task = old;
  editor.reload();
  await new Promise((done) => setTimeout(done, 5));
  expect(shown()).toBe(now);
});

it("says in a toast what fails after the panel was closed", async () => {
  const detach = editor.attach();
  const saving = editor.set("title", "나", "가");
  offline = true;
  detach();
  expect(await saving).toMatchObject({ ok: false });
  expect(useToasts.getState().items.map((t) => t.title)).toEqual(["작업을 저장하지 못했습니다"]);
});
