// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, key, project, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import type { WorkDialog } from "../../store/ui/work";
import { useUI } from "../../store/ui-store";
import { draftKey, keepWorkDraft } from "../../store/work-drafts";
import { WorkDialogs } from "./WorkDialogs";

let answer: (call: Call) => unknown;
const { render, get, button, click, writes } = componentFixture((call) => (call.url === "/api/presets" ? [] : call.url.endsWith("/commands") ? { commands: [] } : answer(call)));
const open = (dialog: Partial<Extract<WorkDialog, { kind: "new" }>> = {}) => act(async () => useUI.getState().setWorkDialog({ kind: "new", ...dialog }));
const title = () => get<HTMLInputElement>("[role=dialog] input");
const made = ({ body }: Call) => ({ id: "t9", number: 9, status: "todo", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], history: [], ...body });

beforeEach(async () => {
  keepWorkDraft(draftKey("task", ""), null);
  answer = made;
  useAppStore.setState({ projects: [project, { ...project, id: "q", name: "둘째" }] });
  await render(<WorkDialogs />);
});

it("keeps what was typed when it is closed, until it is added", async () => {
  await open();
  await input(title(), "만료 처리");
  await key(title(), "Escape");
  expect(document.querySelector("[role=dialog]")).toBeNull();
  await open({ draft: { due: "2026-12-30" } });
  expect(title().value).toBe("만료 처리");
  await key(title(), "Enter", { ctrlKey: true, isComposing: true });
  expect(writes()).toHaveLength(0);
  await key(title(), "Enter", { ctrlKey: true });
  expect(writes()[0]).toMatchObject({ url: "/api/projects/p/tasks", body: { title: "만료 처리", due: "2026-12-30" } });
  expect(document.querySelector("[role=dialog]")).toBeNull();
  await open();
  expect(title().value).toBe("");
});

it("stays with the text when it is refused", async () => {
  await open({ project: "q" });
  await click("추가");
  expect(writes()).toHaveLength(0);
  expect(get("[role=alert]").textContent).toBe("제목을 입력하세요.");
  await input(title(), "만료 처리");
  answer = () => Response.json({ message: "마감일이 시작일보다 빠릅니다." }, { status: 422 });
  await click("추가");
  expect(writes()[0].url).toBe("/api/projects/q/tasks");
  expect(get("[role=alert]").textContent).toBe("마감일이 시작일보다 빠릅니다.");
  expect(title().value).toBe("만료 처리");
});

it("goes on to give the new task to a session", async () => {
  await open({ project: "p" });
  await input(title(), "만료 처리");
  await click("추가하고 맡기기");
  expect(useUI.getState().workDialog).toMatchObject({ kind: "assign", task: { id: "t9", project: "p" } });
});

it("takes criteria line by line", async () => {
  await open({ project: "p" });
  await input(title(), "만료 처리");
  await click("조건 추가");
  const lines = () => Array.from(document.querySelectorAll<HTMLInputElement>("[role=dialog] li input"));
  expect(document.activeElement).toBe(lines()[0]);
  await input(lines()[0], "하나");
  await key(lines()[0], "Enter", { isComposing: true });
  expect(lines()).toHaveLength(1);
  await key(lines()[0], "Enter");
  expect(document.activeElement).toBe(lines()[1]);
  await key(lines()[1], "Backspace");
  expect(lines().map((l) => l.value)).toEqual(["하나"]);
  expect(document.activeElement).toBe(lines()[0]);
  await click(button("추가"));
  expect(writes()[0].body.criteria).toEqual(["하나"]);
});

it("retries an unanswered creation after reopening, and gives the next task another ID", async () => {
  await open();
  await input(title(), "한 번");
  answer = () => new Response("", { status: 503 });
  await click("추가");
  await key(title(), "Escape");
  await open();
  answer = made;
  await click("추가");
  await open();
  await input(title(), "한 번");
  await click("추가");
  const [first, again, other] = writes().map((c) => c.body.requestId);
  expect(first).toMatch(/^[0-9a-f]{32}$/);
  expect(again).toBe(first);
  expect(other).not.toBe(first);
});
