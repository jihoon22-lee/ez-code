// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending, project, provider, type Call } from "../../../tests/component-fixture";
import type { AgentPreset } from "../../lib/presets";
import { PROJECT_TRUST_FEATURE } from "../../lib/project-trust";
import { rememberedChoice } from "../../lib/session-choice";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { getFocusedSessionKey, useUI } from "../../store/ui-store";
import { projectCommands } from "../../store/flow";
import { reloadPresets } from "../../store/presets";
import type { ListedTask } from "../../store/work";
import { AssignDialog } from "./AssignDialog";

const task: ListedTask = { id: "t1", number: 7, title: "만료 처리", project: "p", status: "todo", priority: 0, author: "user", revision: 3, created: 1, updated: 1, links: [] };
const given: ListedTask = { ...task, status: "doing", links: [{ kind: "session", target: "fixture~ses_1", role: "assigned", created: 5 }] };
const assigned = (session = "fixture~ses_new") => ({ session, workspace: "w", task: { ...given, history: [] } });
const lost = () => Promise.reject(new TypeError("Failed to fetch"));

let answer: (call: Call) => unknown;
let checks: string[];
let presets: AgentPreset[];
const commands = () => ({ commands: checks.map((name) => ({ id: name, kind: "check", name, script: "make", timeout: 60 })) });
const { render, get, button, click, writes, calls } = componentFixture((call) => (call.url.endsWith("/commands") ? commands() : call.url === "/api/presets" ? presets : answer(call)));
const onClose = vi.fn();
const show = (over: ListedTask = task) => render(<AssignDialog task={over} onClose={onClose} />);
const select = async (field: HTMLSelectElement, value: string) =>
  act(async () => {
    field.value = value;
    field.dispatchEvent(new Event("change", { bubbles: true }));
  });
const open = (trigger: HTMLElement) => act(async () => void trigger.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 })));
const alert = () => get("[role=alert]").textContent;

beforeEach(() => {
  onClose.mockReset();
  answer = () => assigned();
  checks = [];
  presets = [];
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

it("takes the trust that is missing where the task is given, for every agent at once", async () => {
  const claude = { ...provider, id: "cc", name: "Claude Code", protocol: "claude-code" };
  useAppStore.setState({
    features: [PROJECT_TRUST_FEATURE],
    projects: [{ ...project, configTrusted: false }],
    providers: [{ ...provider, storageScope: "store" }, claude],
  });
  answer = ({ method }) => (method === "PATCH" ? { ...project, configTrusted: true, configTrustClaude: true } : assigned());
  await show();
  expect(get("[data-project-trust=notice]").dataset.trustQuestion).toBe("both");
  expect(button("맡기기").disabled).toBe(true);
  await click("저장소 설정 신뢰");
  expect(writes()).toMatchObject([{ method: "PATCH", url: "/api/projects/p", body: { configTrusted: true, configTrustClaude: true } }]);
  expect(document.querySelector("[data-project-trust=notice]")).toBeNull();
  await click("맡기기");
  expect(writes().at(-1)?.url).toContain("/tasks/t1/assign");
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
  const read = () => calls.filter(({ url }) => url.includes("/prompt"));
  expect(read()).toHaveLength(0);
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

it("opens the session with the role that is picked, whose choice stays the user's to change", async () => {
  presets = [
    { id: "r1", name: "검토자", provider: "fixture", model: "mock/two", agent: "plan", instructions: "고치지 말고 찾기", revision: 1, updated: 1 },
    { id: "r2", name: "없는 모델", provider: "fixture", model: "mock/gone", agent: "", instructions: "", revision: 1, updated: 1 },
  ];
  await show();
  await act(reloadPresets);
  const menu = () => get("[aria-label^=역할]");
  await open(menu());
  const [none, reviewer, gone] = document.querySelectorAll<HTMLElement>("[role^=menuitem]");
  expect([none.textContent, reviewer.textContent]).toEqual(["역할 없음", "검토자Local, mock/two, plan"]);
  expect(gone.getAttribute("aria-disabled")).toBe("true");
  expect(gone.textContent).toContain("mock/gone 모델이 목록에 없습니다");
  await click(reviewer);
  expect(menu().getAttribute("aria-label")).toBe("역할: 검토자, 바꾸기");
  const [, model] = document.querySelectorAll<HTMLSelectElement>("[role=dialog] select");
  expect(model.value).toBe("mock/two");
  await select(model, "mock/one");
  await click("맡기기");
  expect(writes()[0].body).toMatchObject({ preset: "r1", provider: "fixture", model: "mock/one", agent: "plan" });
});

it("has failed checks go back to the session when that is asked for, before the task is given", async () => {
  checks = ["시험"];
  answer = ({ method, body }) => (method === "PATCH" ? { ...task, ...body, revision: 4, history: [] } : assigned());
  await show();
  await act(() => projectCommands.reload("p"));
  const box = Array.from(document.querySelectorAll("[role=dialog] label")).find((l) => l.textContent?.includes("돌려보내기"))!;
  expect(box.textContent).toBe("일을 마치면 검사하고, 실패하면 3번까지 돌려보내기");
  await click(box.querySelector("input")!);
  await click("맡기기");
  expect(writes().map(({ url, method, body }) => [method, url, body.retry])).toEqual([
    ["PATCH", "/api/projects/p/tasks/t1", true],
    ["POST", "/api/projects/p/tasks/t1/assign", undefined],
  ]);
});
