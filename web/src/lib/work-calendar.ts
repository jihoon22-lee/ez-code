// The month view of tasks and schedules: which days it shows and what stands
// on each. Days are text (yyyy-mm-dd), as in lib/work.ts, so nothing here
// depends on a time zone.
import { addDays, isOpen, weekdayOf, type ScheduledDay, type TaskRow } from "./work";

/** What stands on a day. */
export type CalendarItem<T extends TaskRow = TaskRow> =
  | { kind: "due" | "start"; id: string; task: T }
  /** The runs of one schedule on that day: when the first is and how many. */
  | { kind: "run"; id: string; schedule: string; name: string; at: number; count: number };

/** "2026-12" */
export const monthOf = (day: string) => day.slice(0, 7);

/** The weeks that show a month, Monday first, with the days of its neighbours that fill them. */
export function weeksOf(month: string): string[][] {
  const first = `${month}-01`;
  const weeks: string[][] = [];
  for (let monday = addDays(first, -((weekdayOf(first) + 6) % 7)); !weeks.length || monthOf(monday) === month; monday = addDays(monday, 7)) {
    weeks.push(Array.from({ length: 7 }, (_, i) => addDays(monday, i)));
  }
  return weeks;
}

/** The same day of another month, or its last one where it has no such day. */
export function addMonths(day: string, months: number): string {
  const [y, m, d] = day.split("-").map(Number);
  const last = new Date(Date.UTC(y, m + months, 0)).getUTCDate();
  return new Date(Date.UTC(y, m - 1 + months, Math.min(d, last))).toISOString().slice(0, 10);
}

/** The day an arrow or a page key leads to, `undefined` for other keys. */
export function dayAfterKey(day: string, key: string): string | undefined {
  const weekday = (weekdayOf(day) + 6) % 7;
  switch (key) {
    case "ArrowLeft":
      return addDays(day, -1);
    case "ArrowRight":
      return addDays(day, 1);
    case "ArrowUp":
      return addDays(day, -7);
    case "ArrowDown":
      return addDays(day, 7);
    case "Home":
      return addDays(day, -weekday);
    case "End":
      return addDays(day, 6 - weekday);
    case "PageUp":
      return addMonths(day, -1);
    case "PageDown":
      return addMonths(day, 1);
  }
  return undefined;
}

/**
 * What stands on each day: tasks that are due (open ones first, the urgent
 * before the others), tasks that start, then runs by their time. A task that
 * starts and is due on one day stands there once. `names` has the schedules
 * to show; a run of another one is left out.
 */
export function itemsByDay<T extends TaskRow>(tasks: readonly T[], runs: readonly ScheduledDay[], names: ReadonlyMap<string, string>): Map<string, CalendarItem<T>[]> {
  const days = new Map<string, CalendarItem<T>[]>();
  const put = (day: string, item: CalendarItem<T>) => {
    const items = days.get(day);
    if (items) items.push(item);
    else days.set(day, [item]);
  };
  const ordered = [...tasks].sort((a, b) => Number(isOpen(b)) - Number(isOpen(a)) || b.priority - a.priority);
  for (const task of ordered) if (task.due) put(task.due, { kind: "due", id: `due-${task.id}`, task });
  for (const task of ordered) if (task.starts && task.starts !== task.due) put(task.starts, { kind: "start", id: `start-${task.id}`, task });
  for (const run of [...runs].sort((a, b) => a.at - b.at)) {
    const name = names.get(run.schedule);
    if (name !== undefined) put(run.date, { kind: "run", id: `run-${run.schedule}`, schedule: run.schedule, name, at: run.at, count: run.count });
  }
  return days;
}

/** "마감 2개, 시작 1개, 예약 3개": a day in words, for who cannot see its marks. */
export function itemsText(items: readonly CalendarItem[]): string {
  const count = (kind: CalendarItem["kind"]) => items.filter((i) => i.kind === kind).length;
  return ([["마감", count("due")], ["시작", count("start")], ["예약", count("run")]] as const)
    .filter(([, n]) => n > 0)
    .map(([name, n]) => `${name} ${n}개`)
    .join(", ");
}
