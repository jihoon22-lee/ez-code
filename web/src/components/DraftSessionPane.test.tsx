// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, expect, it } from "vitest";
import { componentFixture, input, key, pending, project, provider, session } from "../../tests/component-fixture";
import { newSessionDraftKey } from "../lib/new-session-draft";
import type { AgentPreset } from "../lib/presets";
import { useAppStore } from "../store/app-store";
import { forgetLaunches } from "../store/launches";
import { reloadPresets } from "../store/presets";
import { progressArrived } from "../store/progress";
import { startFrom } from "../store/start-from";
import { useUI } from "../store/ui-store";
import { useToasts } from "../store/toast-store";
import { DraftSessionPane } from "./DraftSessionPane";

const planner: AgentPreset = { id: "r1", name: "계획", provider: "fixture", model: "mock/two", agent: "plan", variant: "", instructions: "", revision: 1, updated: 1 };
/** What the Daemon answers to the next request for a session. */
let answer: () => unknown = () => undefined;
const { render, get, writes, button, click } = componentFixture((call) =>
  call.url === "/api/presets" ? [planner]
  : call.url.endsWith("/commands") ? { commands: [] }
  : call.url === "/api/sessions" ? answer()
  : undefined);

afterEach(forgetLaunches);
const asked = () => writes().filter((c) => c.url === "/api/sessions").map((c) => c.body);
const refused = (error: string) => new Response(JSON.stringify({ error }), { status: 409, headers: { "Content-Type": "application/json" } });
const own = () => get<HTMLInputElement>("input[type=checkbox]");
async function choose(label: string, value: string) {
  const list = get<HTMLSelectElement>(`[aria-label='${label}']`);
  await act(async () => {
    list.value = value;
    list.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

it("keeps the role and what was chosen while other Providers come and go", async () => {
  await render(<DraftSessionPane />);
  await act(reloadPresets);
  const role = () => get("[aria-label^='역할:']").getAttribute("aria-label");
  const model = () => [...document.querySelectorAll("select")].some((s) => s.value === "mock/two");
  await act(async () => void get("[aria-label^='역할:']").dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 })));
  await act(async () => [...document.querySelectorAll<HTMLElement>("[role^=menuitem]")].find((item) => item.textContent?.includes("계획"))!.click());
  expect([role(), model()]).toEqual(["역할: 계획, 바꾸기", true]);
  await act(async () => useAppStore.setState({ providers: [{ ...provider, id: "second", name: "Second" }, provider] }));
  expect([role(), model()]).toEqual(["역할: 계획, 바꾸기", true]);
  expect(get<HTMLSelectElement>("[aria-label='Provider 선택']").value).toBe("fixture");
});

it("says that the first message will not wait for approvals, unless it is one to plan", async () => {
  useAppStore.setState({ projects: [{ ...project, auto: true }], providers: [{ ...provider, askingAgents: ["plan"] }] });
  await render(<DraftSessionPane />);
  expect(document.body.textContent).toContain("묻지 않음");
  await choose("에이전트 모드 선택", "plan");
  expect(document.body.textContent).not.toContain("묻지 않음");
});

it("blocks an oversized first message before creating a session", async () => {
  await render(<DraftSessionPane />);
  const field = get<HTMLTextAreaElement>("textarea");
  await input(field, "한".repeat(88_000));
  expect(button("세션 시작 및 전송").disabled).toBe(true);
  expect(document.body.textContent).toContain("1,856바이트 초과");
  await key(field, "Enter");
  expect(writes().filter((c) => c.url.endsWith("/sessions"))).toHaveLength(0);
  expect(field.value.length).toBe(88_000);
  await input(field, "a".repeat(88_000));
  expect(button("세션 시작 및 전송").disabled).toBe(false);
  // In a Worktree it may have to wait for the preparation, and the queue takes less.
  await click(own());
  expect(button("세션 시작 및 전송").disabled).toBe(true);
  await key(field, "Enter");
  expect(asked()).toHaveLength(0);
});

it("starts in a Worktree of its own where the folder has a branch", async () => {
  const plain = { ...project, id: "q", name: "메모", workspaces: [{ id: "x", host: "h", directory: "/notes" }] };
  useAppStore.setState({ projects: [project, plain] });
  useUI.getState().openDraftSession();
  answer = () => refused("이미 있는 브랜치입니다.");
  await render(<DraftSessionPane />);
  await input(get<HTMLTextAreaElement>("textarea"), "고쳐 줘");
  await click(own());
  await input(get<HTMLInputElement>("input[placeholder='비우면 session-날짜-시각']"), " feat/x ");
  await key(get("textarea"), "Enter");
  await choose("프로젝트 선택", "q");
  expect(document.querySelector("input")).toBeNull();
  await key(get("textarea"), "Enter");
  // And back: what was chosen for the first one still is.
  await choose("프로젝트 선택", "p");
  await input(get<HTMLInputElement>("input[placeholder='비우면 session-날짜-시각']"), "");
  answer = () => ({ key: "fixture~ses_new", workspace: "w-new", queued: true, readOnlyReview: false });
  await key(get("textarea"), "Enter");
  expect(useUI.getState().mainView).toBe("session");
  expect(asked().map((body) => [body.project, body.workspace, body.worktree])).toEqual([["p", "w", { branch: "feat/x" }], ["q", "x", undefined], ["p", "w", {}]]);
});

it("tells Projects of one name apart by their folders", async () => {
  const other = { ...project, id: "q", directory: "/srv/clone/notes", workspaces: [{ id: "x", host: "h", directory: "/srv/clone/notes" }] };
  useAppStore.setState({ projects: [project, { ...project, id: "r", name: "메모" }, other] });
  await render(<DraftSessionPane />);
  const options = get<HTMLSelectElement>("[aria-label='프로젝트 선택']").options;
  expect([...options].map((option) => option.textContent)).toEqual(["팀 노트 · /fixture", "메모", "팀 노트 · …/notes"]);
});

it("says who works in the folder already, until it is to be a Worktree", async () => {
  await render(<DraftSessionPane />);
  expect(document.body.textContent).not.toContain("실행 중입니다");
  await act(async () => progressArrived(session.key, { state: "working", since: 1 } as Parameters<typeof progressArrived>[1]));
  expect(document.body.textContent).toContain("이 작업 경로에서 세션 1개가 실행 중입니다. 새 Worktree에서 시작하면 서로의 파일을 건드리지 않습니다.");
  await click(own());
  expect(document.body.textContent).not.toContain("실행 중입니다");
});

it("shows to one who comes back what is being started, and why it could not be", async () => {
  useUI.getState().openDraftSession("p");
  const first = pending<Response>();
  answer = () => first.promise;
  await render(<DraftSessionPane />);
  const field = () => get<HTMLTextAreaElement>("textarea");
  await input(field(), "고쳐 줘");
  await choose("모델 선택", "mock/two");
  await click(own());
  field().focus();
  await key(field(), "Enter");
  const going = () => document.querySelector("[role=status]")?.textContent;
  expect(going()).toContain("Worktree를 만들어 세션을 여는 중입니다.");
  // The focus stays for the case that it does not come about, and nothing starts twice.
  expect([document.activeElement === field(), field().readOnly]).toEqual([true, true]);
  await key(field(), "Enter");
  await click("세션 시작 및 전송");
  await click("빈 세션 열기");
  expect(asked()).toHaveLength(1);

  await render(null);
  await render(<DraftSessionPane />);
  expect([going()?.slice(0, 8), own().checked, get<HTMLSelectElement>("[aria-label='모델 선택']").value, field().value]).toEqual(["Worktree", true, "mock/two", "고쳐 줘"]);
  await act(async () => first.resolve(refused("이 작업 경로의 관리 Worktree 여덟 개를 정리한 뒤 추가하세요.")));
  expect(going()).toBeUndefined();
  const problem = () => document.querySelector("[role=alert]")?.textContent;
  expect(problem()).toContain("여덟 개를 정리한 뒤");
  await click("Worktree 목록 보기");
  expect(useUI.getState().flowDialog).toEqual({ kind: "worktrees", project: "p" });

  // Still there after another look at something else, but not where the screen is opened for another folder.
  await render(null);
  await render(<DraftSessionPane />);
  expect([problem()?.includes("여덟 개"), own().checked]).toEqual([true, true]);
  useAppStore.setState({ projects: [{ ...project, workspaces: [...project.workspaces, { id: "w2", host: "h", directory: "/fixture-2", branch: "two" }] }] });
  await act(async () => useUI.getState().openDraftSession("p", "w2"));
  expect([problem(), own().checked, get<HTMLSelectElement>("[aria-label='작업 경로 선택']").value]).toEqual([undefined, false, "w2"]);
  expect(field().value).toBe("고쳐 줘");
  expect(useUI.getState().drafts[newSessionDraftKey("p")]).toBe("고쳐 줘");
});

it("comes back from the notice to the Project that the start was for", async () => {
  const other = { ...project, id: "q", name: "메모", workspaces: [{ id: "x", host: "h", directory: "/notes", branch: "main" }] };
  useAppStore.setState({ projects: [project, other] });
  useUI.getState().openDraftSession("p");
  const first = pending<Response>();
  answer = () => first.promise;
  await render(<DraftSessionPane />);
  await input(get<HTMLTextAreaElement>("textarea"), "고쳐 줘");
  await choose("프로젝트 선택", "q");
  await key(get("textarea"), "Enter");
  await act(async () => useUI.getState().openOverview());
  await render(null);
  await act(async () => first.resolve(refused("저장소가 바쁩니다.")));

  // For a new session in the Project itself the screen begins anew, with the text.
  useUI.getState().openDraftSession("p");
  await render(<DraftSessionPane />);
  const shown = () => [get<HTMLSelectElement>("[aria-label='프로젝트 선택']").value, document.querySelector("[role=alert]")?.textContent, get<HTMLTextAreaElement>("textarea").value];
  expect(shown()).toEqual(["p", undefined, "고쳐 줘"]);
  await act(async () => useToasts.getState().items[0].action!.run());
  expect(shown()).toEqual(["q", "저장소가 바쁩니다.", "고쳐 줘"]);
});

it("takes a text from elsewhere with the caret before it, and leaves what was chosen", async () => {
  useAppStore.setState({ projects: [project, { ...project, id: "q", name: "메모", workspaces: [{ id: "x", host: "h", directory: "/notes" }] }] });
  useUI.getState().openDraftSession("p");
  await render(<DraftSessionPane />);
  const field = () => get<HTMLTextAreaElement>("textarea");
  const value = (label: string) => get<HTMLSelectElement>(`[aria-label='${label}']`).value;
  expect(document.activeElement).toBe(field());
  await input(field(), "먼저 읽어 줘");
  await choose("모델 선택", "mock/two");
  await choose("프로젝트 선택", "q");
  get<HTMLSelectElement>("[aria-label='프로젝트 선택']").focus();
  await act(async () => startFrom("p", "w", "이슈 #12"));
  await act(() => new Promise((done) => setTimeout(done, 30)));
  // It is an issue of the first one.
  expect([value("프로젝트 선택"), value("모델 선택"), field().value]).toEqual(["p", "mock/two", "먼저 읽어 줘\n\n이슈 #12"]);
  expect([document.activeElement === field(), field().selectionStart, field().selectionEnd]).toEqual([true, 9, 9]);

  // ‘새 세션’ of a Project is a new one, with the text.
  await act(async () => useUI.getState().openDraftSession("p"));
  expect([value("모델 선택"), field().value]).toEqual(["mock/one", "먼저 읽어 줘\n\n이슈 #12"]);
});
