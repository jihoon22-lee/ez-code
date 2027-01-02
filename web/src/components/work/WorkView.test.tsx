// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, project } from "../../../tests/component-fixture";
import type { TaskRow } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { reloadWork } from "../../store/work";
import { WorkView } from "./WorkView";

const task: TaskRow = { id: "t1", number: 1, title: "로그인 만료 고치기", status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [] };
const { render, get, click } = componentFixture(({ url }) => {
  if (url === "/api/work") return { projects: [{ project: project.id, tasks: [task], notes: [], closed: 0 }] };
  if (url === "/api/projects/p/tasks/t1") return { ...task, body: "", criteria: [], history: [] };
});

/** The screen is this wide, and its observer says so. */
let width = 0;
let told: () => void = () => {};
const becomes = (next: number) =>
  act(async () => {
    width = next;
    told();
  });
const lists = () => get("[data-work-scroll]").parentElement!;
/** The title of the screen, for whom it is read out to. */
const titles = () => [...document.querySelectorAll("h1")].filter((h) => !h.closest("[inert]")).map((h) => h.textContent);

beforeEach(async () => {
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => width);
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(private tell: (entries: unknown[]) => void) {}
      observe(el: Element) {
        if (el.matches("[data-work-view]")) told = () => this.tell([{ contentRect: { width } }]);
      }
      unobserve() {}
      disconnect() {}
    },
  );
  useAppStore.setState({ authState: "authenticated" });
  useUI.setState({ workTab: "list", workItem: null });
  await act(async () => reloadWork());
});

it("keeps the lists out of reach only while an open task covers them", async () => {
  width = 390;
  await render(<WorkView />);
  expect(lists().hasAttribute("inert")).toBe(false);
  const row = get('[data-task-row="t1"] [data-list-stop]');
  row.focus();
  await click(row);
  expect(lists().hasAttribute("inert")).toBe(true);
  expect(titles()).toEqual(["작업과 메모"]);
  expect(get("aside").contains(document.activeElement)).toBe(true);
  await becomes(1200);
  expect(lists().hasAttribute("inert")).toBe(false);
  expect(titles()).toEqual(["작업과 메모"]);
  await becomes(783);
  expect(lists().hasAttribute("inert")).toBe(true);
  // Closed, the keyboard is back on the row that opened it.
  await act(async () => useUI.getState().showWorkItem(null));
  expect(lists().hasAttribute("inert")).toBe(false);
  expect(document.activeElement).toBe(row);
});
