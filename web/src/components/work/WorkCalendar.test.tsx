// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, key, project } from "../../../tests/component-fixture";
import type { ScheduleCalendar, TaskRow } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { reloadWork } from "../../store/work";
import { WorkCalendar } from "./WorkCalendar";

const NOW = new Date(2026, 11, 24, 12).getTime();
const task = (id: string, over: Partial<TaskRow>): TaskRow => ({
  id, number: 1, title: id, status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});
const schedule = (id: string, where: string, title: string) => ({ id, project: where, title, text: "", repeat: "daily", days: 0, minute: 540, at: 0 });
let extra: TaskRow[] = [];
let calendar: (from: string) => ScheduleCalendar | Response;

const { calls, get, button, render, click } = componentFixture(({ url }) => {
  if (url.startsWith("/api/work")) {
    return {
      projects: [
        { project: "p", tasks: [...extra, task("마감 작업", { due: "2026-12-24" }), task("시작 작업", { starts: "2026-12-25", due: "2027-01-05" })], notes: [], closed: 0 },
        { project: "q", tasks: [task("다른 작업", { due: "2026-12-24" })], notes: [], closed: 0 },
      ],
    };
  }
  if (url.startsWith("/api/calendar")) return calendar(new URL(url, "http://x").searchParams.get("from")!);
  if (url === "/api/schedules") return { timezone: "", offset: 0, now: NOW, schedules: [schedule("s1", "p", "아침 검토"), schedule("s2", "q", "다른 예약")] };
});
const shown = () => Array.from(document.querySelectorAll<HTMLElement>("[data-calendar-item]"), (n) => n.dataset.calendarItem);
const chosen = () => get('[role="gridcell"][aria-selected="true"]');

beforeEach(async () => {
  extra = [];
  vi.useFakeTimers({ now: NOW });
  // The Daemon's clock is a day's part away from any browser's.
  const offset = -new Date(NOW).getTimezoneOffset() + 90;
  calendar = () => ({
    timezone: "", offset, now: NOW,
    days: [{ schedule: "s1", date: "2026-12-24", at: NOW, count: 4 }, { schedule: "s2", date: "2026-12-24", at: NOW, count: 1 }],
  });
  useAppStore.setState({ authState: "authenticated", projects: [project, { ...project, id: "q", name: "참고" }] });
  await act(async () => reloadWork());
});

it("lists all of the chosen day, of one Project or of all", async () => {
  await render(<WorkCalendar project="" />);
  expect(shown()).toEqual(["due-마감 작업", "due-다른 작업", "run-s1", "run-s2"]);
  await render(<WorkCalendar project="p" />);
  expect(shown()).toEqual(["due-마감 작업", "run-s1"]);
  expect(get('[data-calendar-item="run-s1"]').textContent).toMatch(/13:30.*아침 검토.*이날 4회/);
  expect(document.body.textContent).toContain("시간대(UTC");
  expect(chosen().getAttribute("aria-label")).toBe("12월 24일 (목), 오늘, 마감 1개, 예약 1개");
});

it("goes from day to day and to other months with the keys, and takes the focus along", async () => {
  await render(<WorkCalendar project="p" />);
  chosen().focus();
  await key(chosen(), "ArrowRight");
  expect(document.activeElement).toBe(chosen());
  expect(shown()).toEqual(["start-시작 작업"]);
  await key(chosen(), "PageDown");
  expect(get("#calendar-month").textContent).toBe("2027년 1월");
  expect(document.activeElement).toBe(chosen());
  expect(chosen().dataset.day).toBe("2027-01-25");
  expect(calls.filter((c) => c.url.startsWith("/api/calendar")).at(-1)!.url).toBe("/api/calendar?from=2026-12-28&to=2027-01-31");
});

it("still shows the tasks when the runs cannot be read, says so and tries again", async () => {
  const good = calendar;
  calendar = () => new Response("예약을 읽지 못했습니다.", { status: 500 });
  await render(<WorkCalendar project="p" />);
  expect(shown()).toEqual(["due-마감 작업"]);
  expect(get('[role="alert"]').textContent).toContain("예약을 읽지 못했습니다.");
  calendar = good;
  await click("다시 시도");
  expect(shown()).toEqual(["due-마감 작업", "run-s1"]);
  expect(document.querySelector('[role="alert"]')).toBeNull();
});

it("adds a task that is due on the chosen day", async () => {
  await render(<WorkCalendar project="p" />);
  await click(get('[data-day="2026-12-30"]'));
  await click(button("마감일이 12월 30일 (수)인 작업 추가"));
  expect(useUI.getState().workDialog).toEqual({ kind: "new", project: "p", draft: { due: "2026-12-30" } });
});

it("draws a busy day a page at a time and continues the keyboard on the next row", async () => {
  extra = Array.from({ length: 649 }, (_, i) => task("t" + i, { number: i + 3, due: "2026-12-24" }));
  await act(async () => reloadWork());
  await render(<WorkCalendar project="p" />);
  expect(shown()).toHaveLength(24);
  await click("더 보기 · 627개 남음");
  expect(shown()).toHaveLength(48);
  expect((document.activeElement as HTMLElement).dataset.calendarItem).toBe(shown()[24]);
  chosen().focus();
  await key(chosen(), "ArrowRight");
  expect(shown()).toEqual(["start-시작 작업"]);
  await key(chosen(), "ArrowLeft");
  expect(shown()).toHaveLength(24);
});
