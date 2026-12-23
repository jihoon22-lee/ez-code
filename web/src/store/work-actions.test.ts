import { beforeEach, expect, it, vi } from "vitest";
import { ApiError } from "../lib/api";
import type { Task, TaskChange, TaskStatus } from "../lib/work";
import { useAppStore } from "./app-store";
import { useToasts } from "./toast-store";
import { useWorkStore, type ListedTask } from "./work";
import { finishTask, giveSessionTask, moveTask, refusalText, removeTask, setTaskPriority, setTaskStatus } from "./work-actions";

const project = "p";
/** The task as the Daemon has it, and what it was asked to do. */
let kept: Task;
let asked: [method: string, url: string, body: unknown][];
let refusal: Response | undefined;

const row = (over: Partial<ListedTask> = {}): ListedTask => ({
  id: "t1", number: 7, title: "만료 처리", project, status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});
const listed = () => useWorkStore.getState().tasks.find((t) => t.id === "t1");
const toasts = () => useToasts.getState().items.map((t) => [t.title, t.detail]);

beforeEach(() => {
  useAppStore.setState({ projects: [{ id: project }] as never });
  useToasts.setState({ items: [] });
  const task = row();
  useWorkStore.setState({ projects: { p: { project, tasks: [task], notes: [], closed: 0 } }, tasks: [task], notes: [], bySession: {} });
  kept = { ...row(), body: "", criteria: [], history: [] };
  asked = [];
  refusal = undefined;
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    const body = init.body ? JSON.parse(String(init.body)) : undefined;
    asked.push([init.method ?? "GET", url, body]);
    if (refusal) return refusal;
    if (init.method === "DELETE") return new Response(null, { status: 204 });
    if (init.method === "PATCH") {
      const { revision, move, ...change } = body as TaskChange & { revision: number };
      if (revision !== kept.revision) return Response.json({ message: "그사이 바뀌었습니다." }, { status: 409, headers: { "Ez-Error": "task-changed" } });
      kept = { ...kept, ...change, ...(move ? { status: move.status as TaskStatus } : {}), revision: revision + 1 } as Task;
    }
    return Response.json(kept);
  });
});

it("makes a step on a task that something else of changed meanwhile", async () => {
  kept = { ...kept, title: "만료된 토큰 처리", revision: 4 };
  expect(await setTaskStatus(row(), "doing")).toBe(true);
  expect(asked.map(([method, , body]) => [method, body])).toEqual([
    ["PATCH", { revision: 1, status: "doing" }],
    ["GET", undefined],
    ["PATCH", { revision: 4, status: "doing" }],
  ]);
  expect(listed()).toMatchObject({ status: "doing", title: "만료된 토큰 처리", revision: 5 });
  expect(toasts()).toEqual([]);
});

it("lets another change of the same field stand, and shows it", async () => {
  kept = { ...kept, status: "done", revision: 4 };
  expect(await moveTask(row(), "doing", "t0")).toBe(false);
  expect(asked).toHaveLength(2);
  expect(listed()).toMatchObject({ status: "done", revision: 4 });
  expect(toasts()).toEqual([["#7 작업을 옮기지 못했습니다", "그사이 다른 곳에서 ‘완료’ 상태가 되었습니다."]]);
  // How urgent a task is says nothing of where it is.
  expect(await setTaskPriority(row(), 1)).toBe(true);
  expect(listed()?.priority).toBe(1);
});

it("asks nothing for the state a task has", async () => {
  expect(await setTaskStatus(row(), "todo")).toBe(false);
  expect(await setTaskStatus(row(), "proposed")).toBe(false);
  expect(asked).toEqual([]);
});

it("takes 완료 back from the toast, unless the task went on since", async () => {
  await finishTask(row({ status: "todo" }));
  expect(listed()?.status).toBe("done");
  const undo = useToasts.getState().items[0].action!;
  undo.run();
  await vi.waitFor(() => expect(listed()?.status).toBe("todo"));
  const before = asked.length;
  undo.run();
  expect(asked).toHaveLength(before);
});

it("makes a session that is there the one that works on a task", async () => {
  await giveSessionTask(row(), { key: "p1~s1", title: "토큰 조사" });
  expect(asked).toEqual([["POST", "/api/projects/p/tasks/t1/links", { kind: "session", target: "p1~s1", label: "토큰 조사", role: "assigned" }]]);
  expect(toasts()[0][0]).toBe("#7 작업에 이 대화를 연결했습니다");
});

it("keeps a task whose removal was refused", async () => {
  refusal = Response.json({ message: "작업 중에는 삭제할 수 없습니다." }, { status: 409 });
  expect(await removeTask(row())).toBe(false);
  expect(listed()).toBeDefined();
  expect(toasts()).toEqual([["#7 작업을 삭제하지 못했습니다", "작업 중에는 삭제할 수 없습니다."]]);
  refusal = undefined;
  expect(await removeTask(row())).toBe(true);
  expect(listed()).toBeUndefined();
});

it("tells a refusal from an answer that was lost", () => {
  expect(refusalText(new ApiError(422, "안 됩니다."), "모릅니다.")).toBe("안 됩니다.");
  expect(refusalText(new ApiError(0, "연결할 수 없습니다."), "모릅니다.")).toBe("모릅니다.");
  expect(refusalText(new ApiError(0, "연결할 수 없습니다."))).toBe("연결할 수 없습니다.");
  expect(refusalText(new Error("bug"))).toBe("연결 상태를 확인한 뒤 다시 시도하세요.");
});
