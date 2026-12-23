import { describe, expect, it } from "vitest";
import { addDays, assignedSession, dayText, daysBetween, dueNow, dueState, dueText, groupTasks, statusChoices, weekdayOf, workExportUrl, type TaskRow } from "./work";

const task = (id: string, over: Partial<TaskRow> = {}): TaskRow => ({
  id, number: 1, title: id, status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});
const TODAY = "2026-12-30";

describe("days", () => {
  it("counts over the end of a month, a year and a leap day", () => {
    expect(daysBetween("2026-12-30", "2027-01-02")).toBe(3);
    expect(daysBetween("2027-01-02", "2026-12-30")).toBe(-3);
    expect(addDays("2028-02-28", 1)).toBe("2028-02-29");
    expect(addDays("2027-03-01", -1)).toBe("2027-02-28");
    expect(weekdayOf("2026-12-30")).toBe(3);
  });

  it("says a day with its year only when that is another one", () => {
    expect(dayText("2026-12-31", TODAY)).toBe("12월 31일 (목)");
    expect(dayText("2027-01-01", TODAY)).toBe("2027년 1월 1일 (금)");
  });
});

describe("due days", () => {
  it("says near ones in words", () => {
    expect(["2026-12-27", "2026-12-30", "2026-12-31", "2027-01-01"].map((due) => dueText(due, TODAY))).toEqual(["3일 지남", "오늘", "내일", "2027년 1월 1일 (금)"]);
  });

  it("tells how near they are, and nothing of a task that is done", () => {
    const state = (due: string, status: TaskRow["status"] = "todo") => dueState({ due, status }, TODAY);
    expect(["2026-12-29", "2026-12-30", "2027-01-02", "2027-01-03"].map((due) => state(due))).toEqual(["late", "today", "soon", "later"]);
    expect(state("2026-12-01", "done")).toBeUndefined();
    expect(dueState({ status: "todo" }, TODAY)).toBeUndefined();
  });

  it("lists what is due now: the longest late first, then the more urgent", () => {
    const tasks = [
      task("today", { due: "2026-12-30" }),
      task("urgent", { due: "2026-12-30", priority: 1 }),
      task("late", { due: "2026-12-20", status: "doing" }),
      task("tomorrow", { due: "2026-12-31" }),
      task("proposed", { due: "2026-12-20", status: "proposed" }),
      task("held", { due: "2026-12-20", status: "held" }),
      task("done", { due: "2026-12-20", status: "done" }),
    ];
    expect(dueNow(tasks, TODAY).map((t) => t.id)).toEqual(["late", "urgent", "today"]);
  });
});

it("shows the states in the order to look at them, without empty ones", () => {
  const groups = groupTasks([task("a"), task("b", { status: "done" }), task("c", { status: "review" }), task("d")]);
  expect(groups.map((g) => [g.status, g.tasks.map((t) => t.id).join(" ")])).toEqual([["review", "c"], ["todo", "a d"], ["done", "b"]]);
});

it("offers no way back to a proposal", () => {
  expect(statusChoices("proposed")).toEqual(["todo", "doing", "review", "done", "held"]);
  expect(statusChoices("review")).toEqual(["todo", "doing", "done", "held"]);
});

it("knows the session a task was given to last", () => {
  const link = (target: string, created: number, role?: string) => ({ kind: "session" as const, target, created, role: role as "assigned" | undefined });
  expect(assignedSession(task("a", { links: [link("late", 9, "assigned"), link("first", 5, "assigned"), link("talk", 20)] }))?.target).toBe("late");
  expect(assignedSession(task("a", { links: [link("talk", 20)] }))).toBeUndefined();
});

it("keeps an ID in one part of an address", () => {
  expect(workExportUrl("a/b c", "json")).toBe("/api/projects/a%2Fb%20c/work/export?format=json");
});
