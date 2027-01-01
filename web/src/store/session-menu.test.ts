// @vitest-environment happy-dom
import { act } from "react";
import { expect, it, vi } from "vitest";
import { componentFixture, project, session } from "../../tests/component-fixture";
import { baseTask } from "../lib/wire-fixtures";
import type { TaskRow } from "../lib/work";
import { useAppStore } from "./app-store";
import { sessionMenuActions, sessionMenuState } from "./session-menu";
import { useToasts } from "./toast-store";
import { useUI } from "./ui-store";
import { reloadWork } from "./work";

const task = (id: string, over: Partial<TaskRow> = {}): TaskRow => ({ ...baseTask, id, number: Number(id.slice(1)), ...over });
const given = [{ kind: "session" as const, target: session.key, role: "assigned" as const, created: 1 }];
const shared = [
  task("t1", { status: "doing", links: given, updated: 9 }),
  task("t2", { status: "done", links: given }),
  task("t3", { updated: 3 }),
  task("t4", { status: "review", updated: 4 }),
  task("t5", { status: "proposed" }),
  task("t6", { status: "held" }),
];
// A second registration of the same repository, listed first.
const twin = { ...project, id: "twin" };
const { writes } = componentFixture(({ url, method }) => {
  if (url === "/api/work") return { projects: ["twin", "p"].map((id) => ({ project: id, tasks: shared, notes: [], closed: 1 })) };
  if (method === "POST") return { ...shared[2], links: given, revision: 2 };
});

it("shows what the session used", () => {
  sessionMenuActions(session.key, "tab").usage();
  expect(useUI.getState()).toMatchObject({ mainView: "usage", usageOf: { session: session.key, projects: [] } });
});

it("offers the session's open tasks, and those of its Project it could work on", async () => {
  useAppStore.setState({ authState: "authenticated", projects: [twin, project] });
  await act(async () => reloadWork());
  const tasks = sessionMenuState(session.key, "list", true)!.tasks!;
  expect(tasks.own.map((t) => t.id)).toEqual(["t1"]);
  expect(tasks.others.map((t) => t.id)).toEqual(["t4", "t3"]);

  const setWorkDialog = vi.fn();
  useUI.setState({ setWorkDialog });
  const actions = sessionMenuActions(session.key, "list").tasks!;
  actions.create();
  expect(setWorkDialog).toHaveBeenCalledWith({
    kind: "new",
    project: "p",
    draft: { title: session.title, links: [{ kind: "session", target: session.key, label: session.title, role: "assigned" }] },
  });
  await act(async () => actions.link(tasks.others[1]));
  expect(writes().map((c) => [c.url, c.body])).toEqual([
    ["/api/projects/p/tasks/t3/links", { kind: "session", target: session.key, label: session.title, role: "assigned" }],
  ]);
  expect(useToasts.getState().items.at(-1)!.title).toBe("#3 작업에 이 대화를 연결했습니다");
});
