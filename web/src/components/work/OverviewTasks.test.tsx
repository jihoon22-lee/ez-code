// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, project } from "../../../tests/component-fixture";
import { addDays, dayOf, type ProjectWork, type TaskRow } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { reloadWork, useWorkStore } from "../../store/work";
import { OverviewTasks, overviewTasks } from "./OverviewTasks";

const task = (number: number, over: Partial<TaskRow> = {}): TaskRow => ({
  id: `t${number}`, number, title: `작업 ${number}`, status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});
const given = (session: string) => ({ links: [{ kind: "session" as const, target: session, role: "assigned" as const, created: 1 }] });
const TODAY = "2026-12-24";

it("asks once about a task whose session is shown above, and lists nothing twice", () => {
  const tasks = [
    task(1, { status: "review", due: "2026-12-20", ...given("p~shown") }),
    task(2, { status: "review", due: "2026-12-20", ...given("p~seen") }),
    task(3, { status: "proposed", due: "2026-12-20" }),
    task(4, { due: "2026-12-24" }),
    task(5, { due: "2026-12-25" }),
  ];
  const { answer, due } = overviewTasks(tasks, new Set(["p~shown"]), TODAY);
  expect([answer, due].map((list) => list.map((t) => t.number))).toEqual([[2, 3], [4]]);
});

let work: ProjectWork[] = [];
const { render, get, click } = componentFixture((call) => (call.url === "/api/work" ? { projects: work } : undefined));
async function show(tasks: TaskRow[]) {
  work = [{ project: project.id, tasks, notes: [], closed: 0 }];
  useAppStore.setState({ authState: "authenticated" });
  await render(<OverviewTasks told={new Set()} />);
  await act(async () => reloadWork());
}
const rows = (part: string) => Array.from(get(`section[aria-label='${part}']`).querySelectorAll("[data-task-row]"), (row) => row.getAttribute("data-task-row"));

beforeEach(() => useWorkStore.setState({ projects: {}, tasks: [], notes: [], bySession: {}, loaded: false, error: "" }));

it("shows the first five, and the way to the rest", async () => {
  await show([1, 2, 3, 4, 5, 6, 7].map((n) => task(n, { status: "proposed" })));
  expect(rows("확인할 작업")).toEqual(["t1", "t2", "t3", "t4", "t5"]);
  expect(document.querySelector("section[aria-label='오늘과 지난 마감']")).toBeNull();
  await click("2개 더 보기");
  expect(useUI.getState()).toMatchObject({ mainView: "work", workTab: "list" });
});

it("leaves no trace when nothing asks for the user", async () => {
  await show([task(1), task(2, { due: addDays(dayOf(Date.now()), 5) })]);
  expect(document.querySelector("section")).toBeNull();
  await show([task(1, { due: addDays(dayOf(Date.now()), -1) })]);
  expect(rows("오늘과 지난 마감")).toEqual(["t1"]);
});
