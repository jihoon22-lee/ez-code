import { describe, expect, it } from "vitest";
import type { TaskStatus } from "../../lib/work";
import type { ListedTask } from "../../store/work";
import { columnOf, joinDone, landingAt, landingsIn, lineAt, ownLanding, sameTask, withMoves, type Landing } from "./task-order";

const task = (id: string, status: TaskStatus = "todo", project = id[0], over: Partial<ListedTask> = {}): ListedTask => ({
  id, project, status, number: 1, title: id, priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});
const ids = (tasks: readonly ListedTask[]) => tasks.map((t) => t.id).join(" ");

// Two Projects, one after the other, as the store lists them.
const column = [task("a1"), task("a2"), task("a3"), task("b1"), task("b2")];
const [a1, a2, a3, b1, b2] = column;

describe("where a carried task lands", () => {
  it("is in front of the next task of its own Project below the pointer", () => {
    expect(landingAt(column, b2, "todo", 0)).toEqual({ status: "todo", before: "b1" });
    expect(landingAt(column, a1, "todo", 2)).toEqual({ status: "todo", before: "a3" });
    expect(landingAt(column, a1, "todo", 4)).toEqual({ status: "todo", before: undefined });
  });

  it("never names the task itself", () => {
    expect(landingAt(column, a2, "todo", 1)).toEqual({ status: "todo", before: "a3" });
    expect(landingsIn(column, a2, "todo").map((l) => l.before)).toEqual(["a1", "a3", undefined]);
  });

  it("is one place in 완료 and none in 제안", () => {
    expect(landingAt([task("a9", "done")], a1, "done", 1)).toEqual({ status: "done" });
    expect(landingAt([], a1, "proposed", 0)).toBeNull();
    expect(landingsIn([], task("a5", "proposed"), "proposed")).toEqual([{ status: "proposed" }]);
  });

  it("is told apart from where the task stands", () => {
    expect(ownLanding(column, a2)).toEqual({ status: "todo", before: "a3" });
    expect(ownLanding(column, a3)).toEqual({ status: "todo", before: undefined });
    expect(ownLanding([], task("a9", "done"))).toEqual({ status: "done" });
  });

  it.each<[string, ListedTask, Landing, number]>([
    ["before a card", a1, { status: "todo", before: "a3" }, 2],
    ["behind the last of its Project, not of the column", a1, { status: "todo" }, 3],
    ["at the end", b1, { status: "todo" }, 5],
    ["between two Projects, for the first task of one", task("ab1", "doing", "ab"), { status: "todo" }, 3],
    ["behind all, for the last Project", task("c1", "doing"), { status: "todo" }, 5],
    ["on top of 완료", a1, { status: "done" }, 0],
  ])("is shown %s", (_, carried, landing, at) => {
    expect(lineAt(column, carried, landing, ["a", "ab", "b", "c"])).toBe(at);
  });

  it("is where the task then stands", () => {
    for (const carried of [a1, a2, b1, b2]) {
      for (const landing of landingsIn(column, carried, "todo")) {
        const line = lineAt(column, carried, landing, ["a", "b"]);
        const shown = [...column.slice(0, line), { ...carried, id: "x" }, ...column.slice(line)].filter((t) => t.id !== carried.id);
        expect(ids(withMoves(column, new Map([[carried.id, landing]]))).replace(carried.id, "x")).toBe(ids(shown));
      }
    }
  });
});

describe("the tasks with the moves on their way", () => {
  it("has them in their new state, 완료 with the newest on top", () => {
    const all = [...column, task("a8", "done", "a", { closed: 5 }), task("a9", "done", "a", { closed: 9 })];
    const moved = withMoves(all, new Map([["a2", { status: "done" }], ["b2", { status: "doing" }]]));
    expect(ids(columnOf(moved, "done"))).toBe("a2 a9 a8");
    expect(ids(columnOf(moved, "doing"))).toBe("b2");
    expect(ids(columnOf(moved, "todo"))).toBe("a1 a3 b1");
  });

  it("puts one behind the others when the task it was put before is gone", () => {
    expect(ids(withMoves(column, new Map([["a1", { status: "todo", before: "gone" }]])))).toBe("a2 a3 a1 b1 b2");
  });
});

describe("the done tasks", () => {
  const done = (id: string, closed: number) => task(id, "done", id[0], { closed });
  const counts = (of: Record<string, number>) => (project: string) => of[project] ?? 0;

  it("ends where one Project has more that was not read", () => {
    const joined = joinDone([done("a1", 90), done("a2", 50), done("b1", 70), done("b2", 10)], {}, counts({ a: 3, b: 2 }));
    expect(ids(joined.tasks)).toBe("a1 b1 a2");
    expect(joined).toMatchObject({ more: ["a"], total: 5 });
  });

  it("goes on with what was read since", () => {
    const joined = joinDone([done("a1", 90), done("a2", 50), done("b1", 10)], { a: [done("a3", 20)] }, counts({ a: 3, b: 1 }));
    expect(ids(joined.tasks)).toBe("a1 a2 a3 b1");
    expect(joined.more).toEqual([]);
  });

  it("does not tell a task twice that the store has in another state by now", () => {
    const joined = joinDone([done("a1", 90), task("a2")], { a: [done("a2", 50)] }, counts({ a: 1 }));
    expect(ids(joined.tasks)).toBe("a1");
  });
});

it("tells a task that changed from one that was only listed again", () => {
  expect(sameTask(a1, { ...a1 })).toBe(true);
  expect(sameTask(a1, { ...a1, updated: 2 })).toBe(false);
  expect(sameTask(a1, { ...a1, status: "doing" })).toBe(false);
});
