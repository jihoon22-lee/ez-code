// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, type Call } from "../../../tests/component-fixture";
import { answer, checkOf, flowOf, forgetFlows, pullOf, runOf } from "../../../tests/flow-fixture";
import type { PullUpdate, WorkspaceFlow } from "../../lib/flow";
import { workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { useWorkStore, type ListedTask } from "../../store/work";
import { keepWorkDraft } from "../../store/work-drafts";
import { PullDialog } from "./PullDialog";

let create: (call: Call) => unknown;
/** What GitHub has for the branch when it is asked. */
let there: PullUpdate;
let flow: WorkspaceFlow;
let before: () => Promise<void> | undefined;
const { render, get, button, click, writes } = componentFixture(async (call) => {
  if (call.method === "POST") return create(call);
  if (call.url === "/api/pulls") return [];
  if (call.url.endsWith("/flow")) return flow;
  if (call.url.includes("/pull")) return there;
  if (call.url !== "/api/projects/p/tasks/t1") return;
  await before();
  return { ...task, body: "로그아웃하면 무효로 만듭니다.", criteria: [{ id: "c1", text: "만료를 판정한다", met: true }] };
});
const task = { id: "t1", number: 7, title: "만료 처리", project: "p", status: "doing", revision: 1, updated: 1, links: [] } as unknown as ListedTask;
const field = (label: string) => {
  const found = Array.from(document.querySelectorAll("label")).find((l) => l.textContent?.startsWith(label))?.querySelector<HTMLInputElement | HTMLTextAreaElement>("input, textarea");
  expect(found, label).toBeTruthy();
  return found!;
};
const onClose = vi.fn();
const show = async () => {
  await workspaceFlow.reload("w"); // or it would begin with what the test before has read
  await render(<PullDialog workspace="w" task="t1" card="t1" onClose={onClose} />);
};
const made = () => get("[role=dialog] [role=status]");

beforeEach(() => {
  forgetFlows();
  onClose.mockClear();
  keepWorkDraft("pull:w", null);
  useWorkStore.setState({ tasks: [task] });
  flow = flowOf({ ahead: 1, unpushed: 1, open: { files: 2 }, commits: [{ hash: "a1", subject: "feat: 시작" }] });
  there = answer();
  create = () => answer(pullOf());
  before = () => undefined;
});

it("begins with the task, and commits what is open with it", async () => {
  flow.checks = [checkOf("시험", { run: runOf("failed") })];
  await show();
  await vi.waitFor(() => expect(field("설명").value).toBe("로그아웃하면 무효로 만듭니다.\n\n## 완료 조건\n\n- [x] 만료를 판정한다"));
  // A check that failed is said, and keeps nobody from it.
  expect(document.body.textContent).toContain("‘시험’ 검사가 통과하지 못했습니다.");
  await input(field("제목"), "fix: 만료 처리");
  expect(field("커밋 메시지").value).toBe("fix: 만료 처리");
  await click("PR 만들기");
  expect(writes()).toMatchObject([
    { url: "/api/workspaces/w/pull", body: { title: "fix: 만료 처리", body: expect.stringContaining("- [x] 만료를 판정한다"), base: "main", commit: "fix: 만료 처리" } },
  ]);
});

it("says in the same place what came of it, and leads to the CI of the card it was opened from", async () => {
  await show();
  await key(field("제목"), "Enter", { ctrlKey: true });
  expect(onClose).not.toHaveBeenCalled();
  expect(made().textContent).toBe("PR을 만들었습니다.#12만료 처리");
  expect(get<HTMLAnchorElement>("[role=dialog] a").href).toBe("https://github.com/o/r/pull/12");
  // The field it was sent from is gone.
  expect(document.activeElement).toBe(made());
  await click("CI 보기");
  expect(onClose).toHaveBeenCalledOnce();
  expect(useUI.getState().flowTarget).toMatchObject({ workspace: "w", row: "CI", card: "t1" });
  // What was typed is used: the next one begins anew.
  expect(field).toThrow();
});

it("says that it is a draft, also while GitHub does not have it on its list", async () => {
  create = () => answer();
  await show();
  await act(async () => document.querySelector<HTMLInputElement>("input[type=checkbox]")!.click());
  await click("PR 만들기");
  expect(writes()[0].body).toMatchObject({ draft: true });
  expect(made().textContent).toBe("초안 PR을 만들었습니다.");
  button("CI 보기");
});

it("waits for what the task says", async () => {
  const slow = pending<void>();
  before = () => slow.promise;
  await show();
  expect(button("PR 만들기").hasAttribute("disabled")).toBe(true);
  await act(async () => slow.resolve());
  await vi.waitFor(() => expect(button("PR 만들기").hasAttribute("disabled")).toBe(false));
});

it("leaves here what the user does not want to commit", async () => {
  await show();
  await act(async () => document.querySelectorAll<HTMLInputElement>("input[type=checkbox]")[1].click());
  await click("PR 만들기");
  expect(writes()[0].body).not.toHaveProperty("commit");
});

it("keeps what was typed when it is refused, closed and opened again", async () => {
  create = () => Response.json({ error: "기준 브랜치에 없는 커밋이 없습니다." }, { status: 409 });
  await show();
  await input(field("설명"), "내가 쓴 설명");
  await click("PR 만들기");
  await vi.waitFor(() => expect(get("[role=alert]").textContent).toContain("기준 브랜치에 없는 커밋이 없습니다."));
  expect(onClose).not.toHaveBeenCalled();
  await render(null);
  await show();
  expect(field("설명").value).toBe("내가 쓴 설명");
  await click("버리기");
  await vi.waitFor(() => expect(field("설명").value).toContain("로그아웃하면"));
});

it("takes a pull request whose answer got lost for made, and offers no second one", async () => {
  create = () => {
    there = answer(pullOf());
    throw new TypeError("connection lost");
  };
  await show();
  await click("PR 만들기");
  await vi.waitFor(() => expect(made().textContent).toContain("PR을 만들었습니다.#12"));
  expect(document.querySelector("form")).toBeNull();
  expect(writes()).toHaveLength(1);
});

it("is sent by Ctrl+Enter, but not by the Enter that ends a composition", async () => {
  await show();
  await key(field("제목"), "Enter", { ctrlKey: true, isComposing: true });
  await key(field("제목"), "Enter");
  expect(writes()).toEqual([]);
  await key(field("제목"), "Enter", { ctrlKey: true });
  expect(writes()).toHaveLength(1);
});

it("offers no form where there can be no pull request", async () => {
  flow = flowOf({ branch: "main", ahead: 1 });
  await show();
  expect(document.body.textContent).toContain("main 브랜치에서는 PR을 만들 수 없습니다.");
  expect(button("닫기")).toBeTruthy();
  expect(document.querySelector("form")).toBeNull();
});
