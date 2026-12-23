// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending, provider, type Call } from "../../../tests/component-fixture";
import { rememberedChoice } from "../../lib/session-choice";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { getFocusedSessionKey, useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { AssignDialog } from "./AssignDialog";

const task: ListedTask = { id: "t1", number: 7, title: "만료 처리", project: "p", status: "todo", priority: 0, author: "user", revision: 3, created: 1, updated: 1, links: [] };
const given: ListedTask = { ...task, status: "doing", links: [{ kind: "session", target: "fixture~ses_1", role: "assigned", created: 5 }] };
const assigned = (session = "fixture~ses_new") => ({ session, workspace: "w", task: { ...given, history: [] } });
const lost = () => Promise.reject(new TypeError("Failed to fetch"));

let answer: (call: Call) => unknown;
const { render, get, button, click, writes, calls } = componentFixture((call) => answer(call));
const onClose = vi.fn();
const show = (over: ListedTask = task) => render(<AssignDialog task={over} onClose={onClose} />);
const select = async (field: HTMLSelectElement, value: string) =>
  act(async () => {
    field.value = value;
    field.dispatchEvent(new Event("change", { bubbles: true }));
  });
const alert = () => get("[role=alert]").textContent;

beforeEach(() => {
  onClose.mockReset();
  answer = () => assigned();
  useAppStore.setState({ providers: [{ ...provider, storageScope: "store" }] });
});

it("opens a new session in a Worktree of its own", async () => {
  await show();
  const [, , , variant] = document.querySelectorAll<HTMLSelectElement>("[role=dialog] select");
  await select(variant, "high");
  await click(get("[role=dialog] input[type=checkbox]"));
  const branch = get<HTMLInputElement>("[role=dialog] input:not([type=checkbox])");
  expect(branch.placeholder).toBe("task-7");
  await input(branch, " fix/expiry ");
  await input(get<HTMLTextAreaElement>("[role=dialog] textarea"), "원인부터 알려 주세요");
  await click("맡기기");
  const [{ url, body, headers }] = writes();
  expect(url).toBe("/api/projects/p/tasks/t1/assign");
  expect(body).toEqual({
    requestId: expect.stringMatching(/^[0-9a-f]{32}$/),
    workspace: "w", provider: "fixture", model: "mock/one", agent: "build", variant: "high", worktree: { branch: "fix/expiry" }, text: "원인부터 알려 주세요",
  });
  expect(headers.get("X-Ez-Session-Store")).toBe("v1:store");
  expect(onClose).toHaveBeenCalledOnce();
  // The next session of the Project starts from the same choice.
  expect(rememberedChoice("p")).toMatchObject({ provider: "fixture", variant: "high" });
  const { title, action } = useToasts.getState().items[0];
  expect(title).toBe("#7 작업을 맡겼습니다");
  action!.run();
  expect(getFocusedSessionKey(useUI.getState())).toBe("fixture~ses_new");
});

it("goes on with the first try after a lost answer, and begins a new one after a change", async () => {
  answer = lost;
  await show();
  await click("맡기기");
  expect(alert()).toContain("두 번 맡기지 않습니다");
  await click("맡기기");
  await input(get<HTMLTextAreaElement>("[role=dialog] textarea"), "다르게");
  await click("맡기기");
  const [first, again, other] = writes().map((c) => c.body.requestId);
  expect(again).toBe(first);
  expect(other).not.toBe(first);
  expect(onClose).not.toHaveBeenCalled();
});

it("begins with the session that has the task", async () => {
  await show(given);
  expect(get("[role=radio][aria-checked=true]").textContent).toBe("기존 세션");
  expect(get<HTMLSelectElement>("[aria-label=세션]").selectedOptions[0].textContent).toBe("일정 점검 (Local), 이 작업을 맡은 세션");
  await click("맡기기");
  expect(writes()[0].body).toEqual({ requestId: expect.any(String), session: "fixture~ses_1", text: "" });
});

it("says why it was refused and stays", async () => {
  answer = () => Response.json({ message: "완료한 작업은 맡길 수 없습니다." }, { status: 422 });
  await show();
  await click("맡기기");
  expect(alert()).toBe("완료한 작업은 맡길 수 없습니다.");
  expect(onClose).not.toHaveBeenCalled();
  expect(button("맡기기").disabled).toBe(false);
});

it("sends one request however often it is asked, and is not closed meanwhile", async () => {
  const wait = pending<unknown>();
  answer = () => wait.promise;
  await show();
  await click("맡기기");
  expect(button("맡기는 중…").disabled).toBe(true);
  await act(async () => get("[role=dialog] form").dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })));
  await act(async () => document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
  expect(writes()).toHaveLength(1);
  expect(onClose).not.toHaveBeenCalled();
  await act(async () => wait.resolve(assigned()));
  expect(onClose).toHaveBeenCalledOnce();
});

it("says that no Provider is running, for a new session and for one that is there", async () => {
  useAppStore.setState({ providers: [{ ...provider, lifecycle: "stopped" }] });
  await show();
  expect(document.body.textContent).toContain("실행 중인 Provider가 없어 새 세션을 열 수 없습니다.");
  expect(button("맡기기").disabled).toBe(true);
  await click("기존 세션");
  expect(document.body.textContent).toContain("Local Provider가 실행 중이 아니어서 지금은 맡길 수 없습니다.");
  expect(button("맡기기").disabled).toBe(true);
});

it("shows what the chosen session will read", async () => {
  answer = ({ url }) => ({ text: `글 ${url.split("?")[1]}` });
  await show();
  expect(calls).toHaveLength(0);
  await click("보낼 내용 보기");
  expect(get("[role=dialog] pre").textContent).toBe("글 provider=fixture");
  await click("기존 세션");
  expect(get("[role=dialog] pre").textContent).toBe("글 session=fixture%7Eses_1");
});

it("leads to the Worktrees of the Project when a new one is refused, and to nothing when another step is", async () => {
  answer = () => Response.json({ error: "이 작업 경로의 관리 Worktree 여덟 개를 정리한 뒤 추가하세요." }, { status: 409 });
  await show();
  await click("맡기기");
  expect(alert()).toContain("여덟 개를 정리한 뒤");
  expect(document.body.textContent).not.toContain("Worktree 목록 보기");
  await click(get("[role=dialog] input[type=checkbox]"));
  await click("맡기기");
  await click("Worktree 목록 보기");
  expect(useUI.getState().flowDialog).toEqual({ kind: "worktrees", project: "p" });
  // What was chosen here stays while the user puts one away.
  expect(onClose).not.toHaveBeenCalled();
});
