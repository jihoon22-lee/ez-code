// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, project, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { keepWorkDraft, workDraft } from "../../store/work-drafts";
import { NewTaskDialog } from "./NewTaskDialog";
import { QuickAdd } from "./QuickAdd";
import { taskDraftKey } from "./TaskDraftImport";

const other = { ...project, id: "q", name: "두 번째" };
let respond: (req: Call) => unknown;
const { render, click, get, writes } = componentFixture((req) => respond(req));
const close = vi.fn();
const title = () => get<HTMLInputElement>('form input:not([type=date])');
const quick = () => get<HTMLInputElement>('[aria-label="추가할 작업의 제목"]');
const change = (to: string) => act(async () => {
  const select = get<HTMLSelectElement>("select");
  select.value = to;
  select.dispatchEvent(new Event("change", { bubbles: true }));
});
beforeEach(() => {
  respond = ({ body }) => ({ id: "created", number: 1, title: body.title, links: [] });
  useAppStore.setState({ projects: [project, other] });
  for (const base of ["task:new", "task:line"]) {
    keepWorkDraft(base, null);
    for (const target of ["p", "q"]) keepWorkDraft(taskDraftKey(base, target), null);
  }
});

it("keeps title, body and dates with their own Project even without unmounting the dialog", async () => {
  const show = (project = "") => render(<NewTaskDialog project={project} onClose={close} />);
  await show("p");
  await input(title(), "초안 A");
  await input(get("textarea"), "내용 A");
  await input(document.querySelectorAll<HTMLInputElement>('input[type="date"]')[1], "2027-01-31");
  await show("q");
  expect(title().value).toBe("");
  expect(get<HTMLTextAreaElement>("textarea").value).toBe("");
  await key(title(), "Enter", { ctrlKey: true });
  expect(writes()).toHaveLength(0);
  await input(title(), "초안 B");
  await show("p");
  expect(title().value).toBe("초안 A");
  expect(get<HTMLTextAreaElement>("textarea").value).toBe("내용 A");
  expect(document.querySelectorAll<HTMLInputElement>('input[type="date"]')[1].value).toBe("2027-01-31");
  await show();
  expect(get('[role="dialog"]').textContent).toContain("초안은 원래 프로젝트에 남습니다");
  await change("q");
  expect(title().value).toBe("초안 B");
  await key(title(), "Enter", { ctrlKey: true });
  expect(writes()[0]).toMatchObject({ url:"/api/projects/q/tasks", body: { title: "초안 B", body: "", due: "" } });
  expect(workDraft(taskDraftKey("task:new", "p"))?.fields.title).toBe("초안 A");
});

it("only copies a selected draft and never guesses the owner of old unscoped drafts", async () => {
  keepWorkDraft("task:new", { base: 0, fields: { title: "이전 문서", body: "설명" } });
  await render(<NewTaskDialog project="p" onClose={close} />);
  expect(title().value).toBe("");
  await click("이전 버전 · 프로젝트 미확인 초안 복사");
  expect(title().value).toBe("이전 문서");
  await input(title(), "첫 번째 내용");
  await render(<NewTaskDialog project="q" onClose={close} />);
  expect(title().value).toBe("");
  await click(project.name + " 초안 복사");
  expect(title().value).toBe("첫 번째 내용");
  await click("추가");
  expect(writes()[0]).toMatchObject({ url: "/api/projects/q/tasks", body: { title: "첫 번째 내용", body: "설명" } });
  expect(workDraft(taskDraftKey("task:new", "p"))?.fields.title).toBe("첫 번째 내용");
  expect(workDraft("task:new")?.fields.title).toBe("이전 문서");
});

it("keeps quick titles separate and sends Enter only to the active project", async () => {
  await render(<QuickAdd project="" onAdded={() => {}} />);
  await input(quick(), "빠른 A");
  await change("q");
  await key(quick(), "Enter");
  expect(writes()).toHaveLength(0);
  await input(quick(), "빠른 B");
  await change("p");
  expect(quick().value).toBe("빠른 A");
  await change("q");
  await key(quick(), "Enter");
  expect(writes()[0]).toMatchObject({ url: "/api/projects/q/tasks", body: { title: "빠른 B" } });
  await change("p");
  expect(quick().value).toBe("빠른 A");
});

it("returns a delayed refusal to its own project while the user types elsewhere", async () => {
  const wait = pending<Response>();
  respond = () => wait.promise;
  await render(<QuickAdd project="" onAdded={() => {}} />);
  await input(quick(), "실패한 A");
  await key(quick(), "Enter");
  await change("q");
  await input(quick(), "다음 B");
  await act(async () => wait.resolve(new Response("실패", { status: 409 })));
  expect(quick().value).toBe("다음 B");
  expect(document.querySelector("[role=alert]")).toBeNull();
  await change("p");
  expect(quick().value).toBe("실패한 A");
  expect(get("[role=alert]").textContent).toContain("실패");
});
