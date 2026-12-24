// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, type Call } from "../../../tests/component-fixture";
import type { Schedule } from "../../lib/schedules";
import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { TaskScheduleDialog } from "./TaskScheduleDialog";

const task: ListedTask = { id: "t1", number: 7, title: "만료 처리", project: "p", status: "todo", priority: 0, author: "user", revision: 3, created: 1, updated: 1, links: [] };
const NOW = Date.UTC(2026, 11, 24, 1, 0);
const nightly = { id: "s1", project: "p", task: "t1", repeat: "daily", minute: 120, enabled: true, next: NOW + 1000, at: 0, days: 0 } as Schedule;

let schedules: Schedule[];
let answer: (call: Call) => unknown;
const { render, click, writes } = componentFixture((call) =>
  call.url === "/api/presets" ? [] : call.method === "GET" && call.url === "/api/schedules" ? { timezone: "Asia/Seoul", offset: 540, now: NOW, schedules } : answer(call),
);
const onClose = vi.fn();
const shown = () => document.querySelector("[role=dialog]")?.textContent ?? "";

beforeEach(() => {
  onClose.mockReset();
  schedules = [];
  answer = ({ body }) => ({ ...nightly, ...body, id: "s2" });
});

it("schedules the task itself, with a new session as the Project was last used", async () => {
  await render(<TaskScheduleDialog task={task} onClose={onClose} />);
  expect(shown()).not.toContain("이미 예약되어 있습니다");
  await click("예약 만들기");
  const [{ url, method, body }] = writes();
  expect([method, url]).toEqual(["POST", "/api/schedules"]);
  expect(body).toMatchObject({ task: "t1", project: "p", repeat: "once", provider: "fixture", model: "mock/one", agent: "build", workspace: "w" });
  expect(body.at).toBeGreaterThan(NOW);
  expect(onClose).toHaveBeenCalled();
});

it("tells of a schedule that gives the task already, and leads there", async () => {
  schedules = [nightly, { ...nightly, id: "s0", enabled: false }, { ...nightly, id: "s9", task: "t2" }];
  await render(<TaskScheduleDialog task={task} onClose={onClose} />);
  expect(shown()).toContain("이 작업은 이미 예약되어 있습니다: 매일 02:00");
  await click("기존 예약 편집");
  expect(onClose).toHaveBeenCalled();
  expect(useUI.getState()).toMatchObject({ mainView: "schedules", scheduleEdit: "s1" });
});
