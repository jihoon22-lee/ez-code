import { beforeEach, expect, it } from "vitest";
import type { TaskRow, TaskStatus } from "../lib/work";
import { useAppStore } from "./app-store";
import { taskArrived, useWorkStore } from "./work";

const task = (id: string, status: TaskStatus, over: Partial<TaskRow> = {}): TaskRow => ({
  id, number: 1, title: id, status, priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});
const ids = (status: TaskStatus) => useWorkStore.getState().tasks.filter((t) => t.status === status).map((t) => t.id).join(" ");

beforeEach(() => {
  useAppStore.setState({ projects: [{ id: "p" }] as never });
  const tasks = [task("a", "todo"), task("b", "todo"), task("c", "todo"), task("d", "done", { closed: 5 })];
  useWorkStore.setState({ projects: { p: { project: "p", tasks, notes: [], closed: 1 } }, tasks: [], notes: [], bySession: {} });
});

it("shows a changed task where the Daemon puts it", () => {
  taskArrived("p", task("b", "todo", { title: "새 제목", revision: 2 }));
  expect(ids("todo")).toBe("a b c");
  taskArrived("p", task("c", "todo"), { before: "a" });
  expect(ids("todo")).toBe("c a b");
  taskArrived("p", task("c", "todo"), {});
  expect(ids("todo")).toBe("a b c");
  taskArrived("p", task("a", "done", { closed: 9 }));
  expect([ids("todo"), ids("done")]).toEqual(["b c", "a d"]);
  expect(useWorkStore.getState().projects.p.closed).toBe(2);
  taskArrived("p", task("d", "todo"));
  expect([ids("todo"), ids("done")]).toEqual(["b c d", "a"]);
  expect(useWorkStore.getState().projects.p.closed).toBe(1);
});
