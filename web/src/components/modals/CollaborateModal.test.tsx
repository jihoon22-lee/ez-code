// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending, provider, session, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { selectSessionStores } from "../../store/session-storage";
import { useToasts } from "../../store/toast-store";
import { useUI, type CollabAction } from "../../store/ui-store";
import { CollaborateModal } from "./CollaborateModal";

const peer = { ...provider, id: "peer", name: "Peer", epoch: "other", storageScope: "a".repeat(64),
  capabilities: { ...provider.capabilities, readOnlyGitReview: true } };
const created = { key: "peer~ses_2", storageScope: peer.storageScope };
const source = "/api/sessions/" + session.key;
const prompt = "/api/sessions/" + created.key + "/prompt";
let reply: (r: Call) => unknown;
const { render, click, button, get, writes, calls } = componentFixture((req) => {
  const overridden = reply(req);
  if (overridden !== undefined) return overridden;
  if (req.url === "/api/sessions") return { ...created, readOnlyReview: !!req.body.reviewSource };
  if (req.url.endsWith("/managed-worktrees")) return { workspace: "worktree" };
  if (req.url === source) return { messages: [
    { role: "user", text: "이전 요청" }, { role: "user", text: "최종 질문" }, { role: "tool", text: "제외" },
    { role: "assistant", text: "답" + "가".repeat(500) },
  ] };
  return {};
});
const openSession = vi.fn();
beforeEach(() => {
  reply = () => undefined;
  openSession.mockClear();
  useUI.setState({ openSession });
  useAppStore.setState({ providers: [provider, peer], features: ["session-store-requests-v1"] });
  selectSessionStores([provider, peer]);
});
afterEach(() => { selectSessionStores([{ id: peer.id }]); });
async function show(action: CollabAction) {
  useUI.getState().setCollaborateSessionKey(session.key, action);
  await render(<CollaborateModal />);
}
const field = () => get<HTMLTextAreaElement>("textarea");
const launch = () => click("협업 시작");
const error = () => useToasts.getState().items.at(-1)?.kind;

it("binds a read-only review to the selected model and both session stores", async () => {
  await show("review");
  const [target, model] = document.querySelectorAll<HTMLSelectElement>("form select");
  expect([...target.options].map((o) => o.value)).toEqual(["peer"]);
  await act(async () => {
    model.value = "mock/two";
    model.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await input(field(), " 경로 확인 ");
  await act(async () => useAppStore.setState({ providers: [peer, { ...provider }] }));
  expect(field().value).toBe(" 경로 확인 ");
  await launch();
  expect(writes()).toHaveLength(2);
  expect(writes()[0].body).toMatchObject({ project: "p", workspace: "w", provider: "peer", model: "mock/two",
    agent: "plan", reviewSource: session.key, reviewSourceStore: "" });
  for (const req of writes()) expect(req.headers.get("X-Ez-Session-Store")).toBe("v1:" + peer.storageScope);
  expect(writes()[1]).toMatchObject({ url: prompt, body: { text: "경로 확인", epoch: "other", generation: "gen" } });
  expect(openSession).toHaveBeenCalledWith(created.key, "other");
  expect(useUI.getState().collaborateSessionKey).toBeNull();
  expect(useAppStore.getState().sessionsByKey[created.key]).toMatchObject({ workspace: "w", storageScope: peer.storageScope });
});

it("compares only the last user question and prepares handoffs as editable drafts", async () => {
  await show("compare");
  await launch();
  expect(writes()[1]).toMatchObject({ url: prompt, body: { text: "최종 질문" } });
  expect(calls.find((r) => r.url === source)?.headers.get("X-Ez-Session-Store")).toBe("v1:");
  expect(openSession).toHaveBeenCalledWith(created.key, "other");
  expect(writes()[0].body).not.toHaveProperty("reviewSource");
});

it("limits the handoff context and opens a draft without an automatic send", async () => {
  await show("handoff");
  await launch();
  const draft = useUI.getState().drafts[created.key];
  expect(draft).toContain("사용자: 최종 질문");
  expect(draft).toContain("에이전트: 답");
  expect(draft).not.toContain("제외");
  expect(draft).not.toContain("가".repeat(350));
  expect(openSession).toHaveBeenCalledWith(created.key);
  expect(writes()).toHaveLength(1);
});

it("leaves a comparison in the composer if the source has no readable question", async () => {
  reply = ({ url }) => url === source ? new Response("not available", { status: 404 }) : undefined;
  await show("compare");
  await launch();
  expect(writes()).toHaveLength(1);
  expect(useUI.getState().drafts[created.key]).toContain("대안적 해법");
});

it("queues a worktree prompt exactly once while the newly registered workspace is preparing", async () => {
  reply = ({ url }) => url === prompt ? new Response("wait", { status: 409, headers: { "Ez-Error": "workspace-preparing" } }) : undefined;
  await show("review");
  await click(get("form button:nth-child(4) span"));
  await input(get<HTMLInputElement>("form input"), " feat/separate ");
  await input(field(), "검증해 주세요");
  await launch();
  expect(writes()).toHaveLength(4);
  expect(writes()[0]).toMatchObject({ url: "/api/workspaces/w/managed-worktrees",
    body: { branch: "feat/separate", requestId: expect.any(String) } });
  expect(writes()[1].body).toMatchObject({ project: "p", workspace: "worktree", agent: "build" });
  expect(writes()[3]).toMatchObject({ url: "/api/sessions/" + created.key + "/queue",
    body: { workspace: "worktree", action: "add", text: "검증해 주세요" } });
  expect(openSession).toHaveBeenCalledWith(created.key);
});

it("stops when the worktree response identifies the original workspace", async () => {
  reply = () => ({ workspace: session.workspace });
  await show("worktree");
  await launch();
  expect(writes()).toHaveLength(1);
  expect(openSession).not.toHaveBeenCalled();
  expect(error()).toBe("error");
});

it("does not transmit the instruction if a review was not confirmed read-only", async () => {
  reply = () => ({ ...created, readOnlyReview: false });
  await show("review");
  await launch();
  expect(writes()).toHaveLength(1);
  expect(openSession).not.toHaveBeenCalled();
  expect(error()).toBe("error");
});

it("does not create a worktree if the source store has already switched", async () => {
  selectSessionStores([{ id: provider.id, storageScope: "b".repeat(64) }]);
  await show("worktree");
  await launch();
  expect(writes()).toHaveLength(0);
  expect(openSession).not.toHaveBeenCalled();
});

it("stops follow-up requests when the target store changes while creating a session", async () => {
  const result = pending<unknown>();
  reply = () => result.promise;
  await show("compare");
  await launch();
  expect(button("실행 중…").disabled).toBe(true);
  await act(async () => {
    selectSessionStores([{ id: peer.id, storageScope: "c".repeat(64) }]);
    result.resolve(created);
  });
  expect(writes()).toHaveLength(1);
  expect(calls.some((r) => r.url === source)).toBe(false);
  expect(openSession).not.toHaveBeenCalled();
});

it("cannot submit a review if the only able provider has no confirmed models or modes", async () => {
  useAppStore.setState({ providers: [provider, { ...peer, models: [], agents: [] }] });
  await show("review");
  expect(button("협업 시작").disabled).toBe(true);
  await click("취소");
  expect(writes()).toHaveLength(0);
});

it("does not send a delayed comparison or take over navigation after the dialog closes", async () => {
  const question = pending<unknown>();
  reply = ({ url }) => url === source ? question.promise : undefined;
  await show("compare");
  await launch();
  await click("취소");
  await render(null);
  await act(async () => { question.resolve({ messages: [{ role: "user", text: "이전 질문" }] }); });
  expect(writes()).toHaveLength(1);
  expect(openSession).not.toHaveBeenCalled();
});

it("reuses the same worktree request after a lost response, until the branch changes", async () => {
  reply = () => new Response("try again", { status: 503 });
  await show("worktree");
  await launch();
  await launch();
  expect(writes()[1].body.requestId).toBe(writes()[0].body.requestId);
  await input(get<HTMLInputElement>("form input"), "feat/another");
  await launch();
  expect(writes()[2].body.requestId).not.toBe(writes()[0].body.requestId);
});

it("uses a supported model even when an older provider default is unavailable", async () => {
  useAppStore.setState({ providers: [provider, { ...peer, defaultModel: "mock/removed" }] });
  await show("review");
  await launch();
  expect(writes()[0].body.model).toBe(peer.models[0]);
  expect(writes()[1].body.text).toContain("읽기 전용");
});
