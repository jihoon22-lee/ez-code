// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, key, pending, project, type Call } from "../../../tests/component-fixture";
import type { ProjectWork, TaskRow, TaskStatus } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { reloadWork, useWorkStore } from "../../store/work";
import { TaskBoard } from "./TaskBoard";

const task = (id: string, status: TaskStatus = "todo", over: Partial<TaskRow> = {}): TaskRow => ({
  id, number: Number(id.slice(1)), title: `작업 ${id}`, status, priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], ...over,
});
let work: ProjectWork[];
let answer: (call: Call) => unknown;
const { render, get, click, writes } = componentFixture((call) => (call.url === "/api/work" ? { projects: work } : answer(call)));

const card = (id: string) => get(`[data-board-card=${id}] [data-board-open]`);
const column = (status: TaskStatus) => Array.from(document.querySelectorAll(`[data-board-column=${status}] [data-board-card]`), (c) => c.getAttribute("data-board-card")).join(" ");
const said = () => get("[aria-live=assertive]").textContent;
async function press(id: string, ...keys: string[]) {
  card(id).focus();
  for (const name of keys) await key(document.activeElement!, name);
}

beforeEach(async () => {
  answer = () => undefined;
  useWorkStore.setState({ projects: {}, tasks: [], notes: [], bySession: {}, loaded: false, error: "" });
  useAppStore.setState({ authState: "authenticated", projects: [project, { ...project, id: "q", name: "둘째" }] });
  work = [
    { project: "p", tasks: [task("a1"), task("a2"), task("a3", "doing"), task("a4", "proposed")], notes: [], closed: 0 },
    { project: "q", tasks: [task("b1"), task("b2"), task("b3", "doing")], notes: [], closed: 0 },
  ];
  await render(<TaskBoard project="" />);
  await act(async () => reloadWork());
});

it("moves a card with the keyboard among those of its Project, and keeps it there until the answer comes", async () => {
  const wait = pending<TaskRow>();
  answer = () => wait.promise;
  await press("b2", " ");
  expect(said()).toContain("#2 작업을 들었습니다");
  await press("b2", "ArrowRight", "ArrowUp");
  expect(said()).toBe("진행 중, 2곳 중 1번째");
  await press("b2", " ");
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ method: "PATCH", url: "/api/projects/q/tasks/b2", body: { revision: 1, move: { status: "doing", before: "b3" } } });
  expect([column("todo"), column("doing")]).toEqual(["a1 a2 b1", "a3 b2 b3"]);
  expect(document.activeElement).toBe(card("b2"));
  await act(async () => wait.resolve(task("b2", "doing", { revision: 2, updated: 2 })));
  expect([column("todo"), column("doing")]).toEqual(["a1 a2 b1", "a3 b2 b3"]);
  // Carrying a card is no way to open it.
  expect(useUI.getState().workItem).toBeNull();
});

it("puts a card back when the move is refused, and says why", async () => {
  answer = () => Response.json({ message: "그 자리에 있던 작업이 없어졌습니다." }, { status: 422 });
  await press("a2", " ", "ArrowUp", " ");
  expect(writes()[0].body).toEqual({ revision: 1, move: { status: "todo", before: "a1" } });
  expect(column("todo")).toBe("a1 a2 b1 b2");
  expect(useToasts.getState().items[0]).toMatchObject({ kind: "error", detail: "그 자리에 있던 작업이 없어졌습니다." });
});

it("sends nothing for a card that is put back or let go where it was", async () => {
  await press("a1", " ", "ArrowRight", "Escape");
  expect(said()).toBe("#1 작업을 제자리에 두었습니다.");
  await press("a1", " ", "ArrowDown", "ArrowUp", " ");
  expect(writes()).toHaveLength(0);
  expect(document.querySelector("[data-board-line]")).toBeNull();
});

it("takes a proposal to 할 일 but nothing to 제안", async () => {
  answer = () => task("a4", "todo", { revision: 2 });
  await press("a1", " ", "ArrowLeft");
  expect(document.querySelector("[data-board-column=proposed] [data-board-line]")).toBeNull();
  await press("a1", "Escape");
  await press("a4", " ", "ArrowRight", "ArrowDown", "ArrowDown", " ");
  expect(writes()[0].body).toEqual({ revision: 1, move: { status: "todo" } });
  expect(column("todo")).toBe("a1 a2 a4 b1 b2");
});

it("goes from card to card with the arrows, over what is empty", async () => {
  await press("a2", "ArrowRight");
  expect(document.activeElement).toBe(card("b3"));
  await press("b3", "ArrowUp", "ArrowLeft", "ArrowLeft");
  expect(document.activeElement).toBe(card("a4"));
});

it("has one menu, which is about the task it is asked for", async () => {
  answer = () => task("b1", "doing", { revision: 2 });
  await click("#1 메뉴");
  expect(get("[role=menu]").textContent).toContain("작업 a1");
  await key(get("[role=menu]"), "Escape");
  await click(document.querySelectorAll<HTMLElement>("[data-board-card=b1] button")[1]);
  expect(get("[role=menu]").textContent).toContain("작업 b1");
});
