// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, key, pending, project, type Call } from "../../../tests/component-fixture";
import type { ProjectWork, TaskRow } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { reloadWork, useWorkStore } from "../../store/work";
import { keepWorkDraft } from "../../store/work-drafts";
import { TaskList } from "./TaskList";
import { useFold } from "./use-folds";
import { WorkDialogs } from "./WorkDialogs";

const task = (number: number, over: Partial<TaskRow> = {}): TaskRow => ({
  id: `t${number}`, number, title: `작업 ${number}`, status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});
let work: ProjectWork[];
let answer: (call: Call) => unknown;
const fixture = componentFixture((call) => (call.url === "/api/work" ? { projects: work } : answer(call)));
const { render, get, button, click, writes } = fixture;

let foldDone: (folded: boolean) => void;
function Folds() {
  [, foldDone] = useFold("list:done");
  return null;
}

async function show(tasks: TaskRow[], closed = 0) {
  work = [{ project: project.id, tasks, notes: [], closed }];
  useAppStore.setState({ authState: "authenticated" });
  await render(<><Folds /><TaskList project="" /><WorkDialogs /></>);
  await act(async () => reloadWork());
}
const titles = () => Array.from(document.querySelectorAll("[data-task-row]"), (row) => row.getAttribute("data-task-row"));
const line = () => get<HTMLInputElement>("[aria-label='추가할 작업의 제목']");
const refusal = () => Response.json({ message: "한 프로젝트에 작업은 2,000개까지 둘 수 있습니다." }, { status: 422 });

beforeEach(() => {
  answer = () => undefined;
  keepWorkDraft("task:line", null);
  keepWorkDraft("task:line:project:p", null);
  useWorkStore.setState({ projects: {}, tasks: [], notes: [], bySession: {}, loaded: false, error: "" });
});

it("adds what was typed and is ready for the next", async () => {
  answer = ({ body }) => task(7, { title: String(body.title) });
  await show([task(1)]);
  await input(line(), "문서 고치기");
  await key(line(), "Enter", { isComposing: true });
  expect(writes()).toHaveLength(0);
  await key(line(), "Enter");
  expect(writes().map((c) => [c.url, c.body])).toEqual([["/api/projects/p/tasks", { title: "문서 고치기", requestId: expect.stringMatching(/^[0-9a-f]{32}$/) }]]);
  expect(line().value).toBe("");
  expect(titles()).toEqual(["t1", "t7"]);
});

it("puts a refused title back and says why", async () => {
  answer = refusal;
  await show([]);
  await input(line(), "문서 고치기");
  await key(line(), "Enter");
  expect(line().value).toBe("문서 고치기");
  expect(get("[role=alert]").textContent).toContain("2,000개까지");
});

it("keeps a refused title and the next one that was typed meanwhile", async () => {
  const wait = pending<Response>();
  answer = () => wait.promise;
  await show([]);
  await input(line(), "첫째");
  await key(line(), "Enter");
  await input(line(), "둘째");
  await act(async () => wait.resolve(refusal()));
  expect(line().value).toBe("둘째");
  expect(get("[role=alert]").textContent).toContain("‘첫째’");
  answer = ({ body }) => task(8, { title: String(body.title) });
  await click("다시 시도");
  expect(writes()[1].body.requestId).toBe(writes()[0].body.requestId);
  expect(titles()).toEqual(["t8"]);
  expect(document.querySelector("[role=alert]")).toBeNull();
});

it("shows the groups in their order and goes through the rows with the arrows", async () => {
  await show([task(1), task(2, { status: "review" }), task(3, { status: "held" }), task(4)]);
  expect(Array.from(document.querySelectorAll("[data-task-group]"), (g) => g.getAttribute("data-task-group"))).toEqual(["review", "todo", "held"]);
  const stops = Array.from(document.querySelectorAll<HTMLElement>("[data-list-stop]"));
  stops[1].focus();
  await key(document.activeElement!, "ArrowDown");
  await key(document.activeElement!, "ArrowDown");
  expect(document.activeElement).toBe(stops[3]);
  await key(document.activeElement!, "ArrowUp");
  expect(document.activeElement).toBe(stops[2]);
  await click(stops[3]);
  expect(useUI.getState().workItem).toEqual({ kind: "task", project: "p", id: "t1" });
  expect(stops[3].getAttribute("aria-current")).toBe("true");
});

it("asks before a proposal is turned down, in words of its own, and accepts one at once", async () => {
  await show([task(5, { status: "proposed", author: "agent" }), task(6, { status: "proposed", author: "agent" })]);
  await click("#5 거절");
  const dialog = get("[role=dialog]");
  expect(dialog.textContent).toContain("제안 거절");
  answer = () => new Response(null, { status: 204 });
  await click(button("거절", dialog));
  expect(writes().at(-1)).toMatchObject({ method: "DELETE", url: "/api/projects/p/tasks/t5" });
  answer = () => task(6, { revision: 2 });
  await click("#6 받아들이기");
  expect(writes().at(-1)).toMatchObject({ method: "PATCH", body: { revision: 1, status: "todo" } });
  expect(titles()).toEqual(["t6"]);
  expect(document.querySelector("[data-task-group=proposed]")).toBeNull();
});

it("reads older done tasks behind the last one, and again after a failure", async () => {
  const done = (n: number, closed: number) => task(n, { status: "done", closed });
  await show([done(1, 90), done(2, 80)], 3);
  expect(titles()).toEqual([]);
  await act(async () => foldDone(false));
  answer = () => Response.json({ message: "읽지 못했습니다." }, { status: 500 });
  await click("더 보기");
  expect(get("[role=alert]").textContent).toContain("이전 작업을 불러오지 못했습니다");
  answer = ({ url }) => (url === "/api/projects/p/tasks?before=80" ? { tasks: [done(3, 70)] } : undefined);
  await click("다시 시도");
  expect(titles()).toEqual(["t1", "t2", "t3"]);
  expect(document.body.textContent).not.toContain("더 보기");
});
