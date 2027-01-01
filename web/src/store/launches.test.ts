// @vitest-environment happy-dom
import { afterEach, expect, it } from "vitest";
import { componentFixture, pending, project, provider } from "../../tests/component-fixture";
import { newSessionDraftKey } from "../lib/new-session-draft";
import { rememberedChoice } from "../lib/session-choice";
import { forgetLaunches, launchOf, startSession, type Start } from "./launches";
import { useToasts } from "./toast-store";
import { useUI } from "./ui-store";

const KEY = "fixture~ses_new";
const start: Start = {
  project: project.id,
  workspace: "w",
  provider: { id: provider.id, epoch: provider.epoch, storageScope: "" },
  model: "mock/one",
  agent: "build",
  variant: "high",
  prompt: "고쳐 줘",
};

/** What the Daemon answers to the next requests for a session. */
let answers: (() => unknown)[] = [];
const { calls } = componentFixture((call) => {
  if (call.url === "/api/sessions" && call.method === "POST") return answers.shift()!();
  if (call.url.endsWith("/prompt")) return { ok: true };
  return undefined;
});
afterEach(forgetLaunches);
const asked = () => calls.filter((c) => c.url === "/api/sessions").map((c) => c.body);
const created = (more = {}) => ({ key: KEY, workspace: "w", queued: false, readOnlyReview: false, ...more });
const refused = (status: number, error: string) => new Response(JSON.stringify({ error }), { status, headers: { "Content-Type": "application/json" } });
const draft = (opened = "") => useUI.getState().drafts[newSessionDraftKey(opened)] ?? "";
const typed = (opened: string, text: string) => useUI.getState().setDraft(newSessionDraftKey(opened), text);
const toasts = () => useToasts.getState().items;

it("asks the same start again under the same ID while nobody told what came of it", async () => {
  useUI.getState().openDraftSession("p");
  typed("p", "고쳐 줘");
  answers = [
    () => { throw new TypeError("Failed to fetch"); },
    () => refused(502, "Provider가 응답하지 않습니다."),
    () => refused(409, "이미 있는 브랜치입니다."),
    () => created({ queued: true }),
  ];
  await startSession("p", start);
  expect(launchOf(newSessionDraftKey("p"))).toMatchObject({ busy: false, start, problem: { worktrees: false } });
  expect(launchOf(newSessionDraftKey("p")).problem!.text).toContain("응답을 받지 못했습니다.");
  // The Provider may have started again by then.
  await startSession("p", { ...start, provider: { ...start.provider, epoch: "ep2" } });
  expect(launchOf(newSessionDraftKey("p")).problem!.text).toBe("Provider가 응답하지 않습니다.");
  await startSession("p", start);
  // Told no, and then asked again: that is another start.
  await startSession("p", start);
  const ids = asked().map((body) => body.requestId);
  expect(ids[0]).toMatch(/^[0-9a-f]{32}$/);
  expect([ids[1], ids[2]]).toEqual([ids[0], ids[0]]);
  expect(ids[3]).toMatch(/^[0-9a-f]{32}$/);
  expect(ids[3]).not.toBe(ids[0]);
  expect(launchOf(newSessionDraftKey("p"))).toEqual({ busy: false });
  expect(draft("p")).toBe("");
});

it("takes what was changed after a lost answer for another start", async () => {
  useUI.getState().openDraftSession("p");
  answers = [() => { throw new TypeError("Failed to fetch"); }, () => created({ queued: true }), () => created({ queued: true })];
  await startSession("p", start);
  await startSession("p", { ...start, prompt: "다른 일" });
  // One that came about is over: the same again makes a second session.
  await startSession("p", { ...start, prompt: "다른 일" });
  expect(new Set(asked().map((body) => body.requestId)).size).toBe(3);
});

it("does not start twice, and says when the Worktrees may be why it cannot", async () => {
  useUI.getState().openDraftSession("p");
  const answer = pending<Response>();
  answers = [() => answer.promise];
  const first = startSession("p", { ...start, worktree: {} });
  expect(launchOf(newSessionDraftKey("p")).busy).toBe(true);
  await startSession("p", start);
  expect(asked()).toHaveLength(1);
  answer.resolve(refused(409, "이 작업 경로의 관리 Worktree 여덟 개를 정리한 뒤 추가하세요."));
  await first;
  expect(launchOf(newSessionDraftKey("p")).problem).toEqual({ text: "이 작업 경로의 관리 Worktree 여덟 개를 정리한 뒤 추가하세요.", worktrees: true });
  expect(toasts()).toEqual([]);
});

it("opens the session where the user waits for it", async () => {
  useUI.getState().openDraftSession("p");
  typed("p", "고쳐 줘");
  answers = [() => created()];
  await startSession("p", start);
  expect(useUI.getState().mainView).toBe("session");
  expect(asked()[0]).toMatchObject({ workspace: "w", variant: "high", text: "고쳐 줘" });
  expect(calls.filter((c) => c.url.endsWith("/prompt"))).toHaveLength(1);
  expect(draft("p")).toBe("");
  expect(toasts()).toEqual([]);
});

it("leaves the user where they went meanwhile, and tells them", async () => {
  useUI.getState().openDraftSession("p");
  typed("p", "고쳐 줘");
  const answer = pending<unknown>();
  answers = [() => answer.promise, () => refused(409, "저장소가 바쁩니다.")];
  const made = startSession("p", { ...start, worktree: { branch: "feat/x" } });
  useUI.getState().openSession("fixture~ses_1");
  const layout = useUI.getState().layout;
  answer.resolve(created({ workspace: "w-new" }));
  await made;
  // The first message went out all the same.
  expect(calls.filter((c) => c.url.endsWith("/prompt")).map((c) => c.url)).toEqual([`/api/sessions/${encodeURIComponent(KEY)}/prompt`]);
  expect(useUI.getState().layout).toBe(layout);
  expect(toasts().map((t) => [t.title, t.action?.label])).toEqual([["새 세션을 만들었습니다", "세션 열기"]]);
  toasts()[0].action!.run();
  expect(useUI.getState().layout).not.toBe(layout);
  // The next one starts from the folder that was chosen, not from the Worktree that was made.
  expect(rememberedChoice("p").workspace).toBe("w");

  useToasts.setState({ items: [] });
  typed("p", "또 고쳐 줘");
  await startSession("p", { ...start, prompt: "또 고쳐 줘" });
  expect(toasts().map((t) => [t.title, t.detail, t.action?.label])).toEqual([["세션을 시작하지 못했습니다", "저장소가 바쁩니다.", "새 세션 화면 열기"]]);
  expect(draft("p")).toBe("또 고쳐 줘");
  toasts()[0].action!.run();
  const { mainView, draftProjectId, draftWorkspaceId } = useUI.getState();
  expect([mainView, draftProjectId, draftWorkspaceId]).toEqual(["draft", "p", "w"]);
  expect(launchOf(newSessionDraftKey("p")).problem!.text).toBe("저장소가 바쁩니다.");
});

it("keeps what was added to the text while the session was made", async () => {
  useUI.getState().openDraftSession("p");
  typed("p", "고쳐 줘");
  const answer = pending<unknown>();
  answers = [() => answer.promise];
  const made = startSession("p", { ...start, worktree: {} });
  typed("p", "고쳐 줘\n이슈 #12");
  answer.resolve(created({ queued: true }));
  await made;
  expect(draft("p")).toBe("이슈 #12");
});
