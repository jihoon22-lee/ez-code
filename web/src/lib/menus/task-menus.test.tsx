import { expect, it, vi } from "vitest";
import { findEntry, flattenEntries, isSubmenu } from "../../ui/menu-model";
import type { TaskRow } from "../work";
import { buildTaskMenu, type TaskMenuActions } from "./task-menus";

const noop = () => {};
const actions = (over: Partial<TaskMenuActions> = {}): TaskMenuActions => ({
  open: noop, assign: noop, schedule: noop, openSession: noop, setStatus: noop, setPriority: noop, remove: noop, ...over,
});
const task = (over: Partial<TaskRow> = {}): Pick<TaskRow, "status" | "priority" | "links"> => ({ status: "todo", priority: 0, links: [], ...over });
const labels = (nodes: ReturnType<typeof buildTaskMenu>, id: string) => {
  const entry = nodes.find((node) => typeof node === "object" && "id" in node && node.id === id);
  return entry && typeof entry === "object" && isSubmenu(entry) ? flattenEntries(entry.items).map((item) => item.label) : [];
};

it("gives a task, and gives one again that has a session", () => {
  expect(findEntry(buildTaskMenu(task(), actions()), "assign")).toMatchObject({ label: "맡기기…", disabled: false });
  const openSession = vi.fn();
  const menu = buildTaskMenu(task({ links: [{ kind: "session", target: "p~s", role: "assigned" }] }), actions({ openSession }));
  expect(findEntry(menu, "assign")).toMatchObject({ label: "다시 맡기기…" });
  findEntry(menu, "session")?.onSelect?.();
  expect(openSession).toHaveBeenCalledWith("p~s");
});

it("neither gives nor schedules a task that is done, and says why", () => {
  const menu = buildTaskMenu(task({ status: "done" }), actions());
  for (const id of ["assign", "schedule"]) expect(findEntry(menu, id)).toMatchObject({ disabled: true, reason: "완료한 작업입니다. 상태를 먼저 바꾸세요" });
  expect(labels(menu, "status")).toEqual(["할 일", "진행 중", "확인 필요", "보류"]);
});

it("leaves out what leads to where the user is", () => {
  expect(findEntry(buildTaskMenu(task(), actions({ open: undefined })), "open")).toBeUndefined();
  expect(findEntry(buildTaskMenu(task(), actions()), "session")).toBeUndefined();
});
