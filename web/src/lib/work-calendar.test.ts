import { expect, it } from "vitest";
import type { TaskRow } from "./work";
import { addMonths, dayAfterKey, itemsByDay, itemsText, weeksOf } from "./work-calendar";

const task = (id: string, over: Partial<TaskRow> = {}): TaskRow => ({
  id, number: 1, title: id, status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});

it("shows a month in whole weeks from Monday to Sunday", () => {
  const december = weeksOf("2026-12");
  expect(december).toHaveLength(5);
  expect(december[0]).toEqual(["2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05", "2026-12-06"]);
  expect(december[4][6]).toBe("2027-01-03");
  // Begins on a Monday and has 28 days; begins on a Sunday.
  expect(weeksOf("2027-02").map((w) => w[0])).toEqual(["2027-02-01", "2027-02-08", "2027-02-15", "2027-02-22"]);
  expect(weeksOf("2026-11")).toHaveLength(6);
});

it("goes to the same day of another month, or to its last", () => {
  expect(addMonths("2026-12-24", 1)).toBe("2027-01-24");
  expect(addMonths("2027-01-31", 1)).toBe("2027-02-28");
  expect(addMonths("2028-03-31", -1)).toBe("2028-02-29");
  expect(addMonths("2026-01-15", -1)).toBe("2025-12-15");
});

it("moves by day, week and month with the keys of a calendar", () => {
  const from = (key: string) => dayAfterKey("2026-12-31", key);
  expect(from("ArrowRight")).toBe("2027-01-01");
  expect(from("ArrowUp")).toBe("2026-12-24");
  expect(from("Home")).toBe("2026-12-28");
  expect(from("End")).toBe("2027-01-03");
  expect(from("PageUp")).toBe("2026-11-30");
  expect(from("a")).toBeUndefined();
});

it("puts due tasks before starting ones and runs, and leaves out schedules that are not shown", () => {
  const days = itemsByDay(
    [
      task("done", { due: "2026-12-24", status: "done", priority: 1 }),
      task("low", { due: "2026-12-24", priority: -1 }),
      task("high", { due: "2026-12-24", priority: 1, starts: "2026-12-24" }),
      task("begins", { starts: "2026-12-24", due: "2026-12-26" }),
      task("no day"),
    ],
    [
      { schedule: "late", date: "2026-12-24", at: 200, count: 6 },
      { schedule: "early", date: "2026-12-24", at: 100, count: 1 },
      { schedule: "other", date: "2026-12-24", at: 50, count: 1 },
    ],
    new Map([["late", "속도 측정"], ["early", "아침 검토"]]),
  );
  expect(days.get("2026-12-24")!.map((i) => i.id)).toEqual(["due-high", "due-low", "due-done", "start-begins", "run-early", "run-late"]);
  expect(days.get("2026-12-26")!.map((i) => i.id)).toEqual(["due-begins"]);
  expect(days.size).toBe(2);
  expect(itemsText(days.get("2026-12-24")!)).toBe("마감 3개, 시작 1개, 예약 2개");
});
