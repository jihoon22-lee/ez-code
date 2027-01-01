// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { choose, componentFixture, input, key, openMenu, pending, project, provider, session, type Call } from "../../tests/component-fixture";
import type { HistoryResponse } from "../lib/conversation-state";
import type { AttentionItem, Message, Session } from "../lib/types";
import { connectEventStream, disconnectEventStream, getCachedSessionDetail, useAppStore } from "../store/app-store";
import { selectSessionStores } from "../store/session-storage";
import { useToasts } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { SessionWorkspace } from "./SessionWorkspace";
import { ChatPane } from "./ChatPane";
import * as editor from "./Composer";
import * as boundary from "./ProjectBoundary";

const question: Message = { id: "msg_q", role: "user", created: 10000, text: "검색 지연을 점검해 주세요" };
const tool: Message = {
  id: "msg_tool", role: "assistant", text: "", created: 10100, model: "mock/one",
  parts: [{ id: "part_1", kind: "tool", name: "bash", call: "call_shell", status: "completed", input: { command: "git status" }, output: "clean" }],
  timing: { source: "live", durationMs: 2000, ttftMs: 100, toolMs: 1880, genMs: 20 },
  usage: { reasoning: 2, total: 10 },
};
const answer: Message = {
  id: "msg_a", role: "assistant", text: "검색 범위를 확인했습니다.", model: "mock/one", created: 12100,
  timing: { source: "live", durationMs: 240, ttftMs: 200, ttfaMs: 200, genMs: 40 },
  usage: { output: 7, total: 12 },
};
let head: HistoryResponse;
let respond: (call: Call) => unknown;
const { get, button, click, render, writes, calls } = componentFixture((req) => {
  const override = respond(req);
  if (override !== undefined) return override;
  const { url, body } = req;
  if (url.includes("/messages?")) return head;
  if (url.endsWith("/surfaces")) return { surfaces: [] };
  if (url.endsWith("/checkpoints")) return { checkpoints: [] };
  if (url.endsWith("/insights/plan")) return { plan: { revision: 3, items: [{ text: "새 기록", done: false }] } };
  if (url.endsWith("/plan")) return { revision: Number(body.revision) + 1, items: body.items };
  if (url.endsWith("/git")) return { available: true, branch: "main", changes: [] };
  if (url.endsWith("/manage") || url.endsWith("/subscription")) return new Response(null, { status: 204 });
});

const show = (row: Session = session) =>
  render(<ChatPane key={row.storageScope ?? "default"} session={row} focused />);
const history = () => get("[data-conversation-history]");
const turns = () => Array.from(history().querySelectorAll("[data-message-id]"), (el) => el.getAttribute("data-message-id"));
const selected = () => Array.from(history().querySelectorAll('[data-selection-checkbox][aria-checked="true"]'),
  (el) => el.closest("[data-selectable-turn]")?.getAttribute("data-selectable-turn"));
/** Chooses from the session's menu in the line above the conversation. */
const fromMenu = (label: string) => choose(get("[data-session-menu]"), label);
const selecting = () => document.querySelector("[data-selection-bar]") !== null;
const cache = () => getCachedSessionDetail(session.key);
const draft = () => get<HTMLTextAreaElement>("textarea");
const paneButton = (label: string) => button(label, history());
const queries = () => calls.filter((c) => c.url.includes("/messages?"));
let socket: EventTarget;
class Stream extends EventTarget {
  static OPEN = 1;
  readyState = 1;
  constructor() { super(); socket = this; }
  close() { this.readyState = 2; }
}
function publish(name: string, payload: object) {
  socket.dispatchEvent(new MessageEvent(name, { data: JSON.stringify({ key: session.key, ...payload }) }));
}
beforeEach(() => {
  respond = () => undefined;
  head = { messages: [question, tool, answer] };
  vi.stubGlobal("EventSource", Stream);
  // Happy DOM has no layout. Supply just the geometry and exercise the
  // actual virtualizer, range extraction, grouping and React selection.
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(620);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(110);
});
afterEach(() => { disconnectEventStream(); });

const grant: AttentionItem = {
  kind: "permission", id: "permit-tool", version: "original", session: session.key, native: session.native,
  project: session.project, workspace: session.workspace, provider: session.provider, epoch: "ep",
  title: "명령 확인", status: "pending", since: 0, resources: ["git status"], saveResources: ["git status *", "git diff *", "git log *"],
  decisions: ["once", "always", "reject"], fields: [], message: tool.id, call: "call_shell",
};

it("keeps an active permission confirmation in place when its tool message arrives later", async () => {
  const late = pending<HistoryResponse>();
  respond = ({ url }) => url.includes("/messages?") ? late.promise : undefined;
  useAppStore.setState({ attention: [grant] });
  await show();
  const arm = get<HTMLButtonElement>("[data-always-arm]");
  await act(async () => arm.focus());
  await click(arm);
  const confirm = get<HTMLElement>('[role="group"][aria-label="계속 허용 확인"]');
  await act(async () => late.resolve(head));
  expect(turns()).toContain(tool.id);
  expect(confirm.isConnected).toBe(true);
  await click(button("취소", confirm));
  expect(writes()).toHaveLength(0);
  expect(document.activeElement).toBe(get("[data-always-arm]"));
  await click(get("[data-always-arm]"));
  await act(async () => useAppStore.setState({ attention: [{ ...grant, version: "changed", saveResources: ["*"] }] }));
  expect(history().querySelector('[aria-label="계속 허용 확인"]')).toBeNull();
  expect(get("[data-always-arm]").closest("[data-message-id]")?.getAttribute("data-message-id")).toBe(tool.id);
  expect(writes()).toHaveLength(0);
});

it.each(["pointercancel", "pointerup", "pointermove", "blur", "replace", "remove"])("ends a held permission press on %s without sending", async (end) => {
  const late = pending<HistoryResponse>();
  respond = ({ url }) => url.includes("/messages?") ? late.promise : undefined;
  useAppStore.setState({ attention: [grant] });
  await show();
  const allow = paneButton("이번만 허용");
  await act(async () => {
    allow.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0, buttons: 1, pointerId: 7, isPrimary: true }));
  });
  await act(async () => late.resolve(head));
  await act(async () => {
    window.dispatchEvent(new PointerEvent("pointerup", { pointerId: 8 }));
    window.dispatchEvent(new PointerEvent("pointermove", { pointerId: 7, buttons: 1 }));
  });
  expect(turns()).not.toContain(tool.id);
  expect(allow.isConnected).toBe(true);
  await act(async () => {
    if (end === "replace") useAppStore.setState({ attention: [{ ...grant, version: "next" }] });
    else if (end === "remove") useAppStore.setState({ attention: [] });
    else if (end === "blur") window.dispatchEvent(new Event("blur"));
    else window.dispatchEvent(new PointerEvent(end, { pointerId: 7 }));
  });
  expect(turns()).toContain(tool.id);
  if (end === "replace" || end === "remove") expect(allow.isConnected).toBe(false);
  expect(writes()).toHaveLength(0);
});

it("attaches an untouched request to its message as soon as history arrives", async () => {
  const late = pending<HistoryResponse>();
  respond = ({ url }) => url.includes("/messages?") ? late.promise : undefined;
  useAppStore.setState({ attention: [grant] });
  await show();
  expect(get("[data-always-arm]").closest("[data-message-id]")).toBeNull();
  await act(async () => late.resolve(head));
  expect(history().querySelectorAll("[data-always-arm]")).toHaveLength(1);
  expect(get("[data-always-arm]").closest("[data-message-id]")?.getAttribute("data-message-id")).toBe(tool.id);
});

it("separates live first-answer latency from estimated throughput for a tool and a short answer", async () => {
  await show();
  expect(turns()).toEqual(["msg_q", "msg_tool"]);
  expect(history().textContent).toContain(answer.text);
  const badge = get("[data-turn-perf]");
  expect(badge.dataset).toMatchObject({ rateSource: "estimated", ttftSource: "live", ttfaSource: "live" });
  expect(badge.textContent).toContain("~25.0 tok/s");
  await click(badge);
  const details = get("[data-turn-perf-detail]").textContent;
  expect(details).toContain("생성 속도 추정");
  expect(details).toContain("2.20s");
  expect(details).toContain("100ms");
  expect(details).toContain("2단계");
  expect(details).toContain("누적 대기 300ms");
  await click(badge);
  expect(document.querySelector("[data-turn-perf-detail]")).toBeNull();
  await input(draft(), "보존할 초안");
  for (const id of ["msg_tool", "msg_q"]) await click(get(`[data-message-id="${id}"] [title="질문을 입력창에 다시 불러오기"]`));
  expect(draft().value).toBe("보존할 초안\n" + question.text);
  expect(writes()).toHaveLength(0);
});

it("keeps the selected partial answer when the older page changes its render key and omits a duplicate", async () => {
  head = { messages: [answer, { ...question, id: "msg_tail" }], older: "more+&" };
  respond = ({ url }) => url.includes("cursor=") ? { messages: [question, tool, { ...answer, text: "stale duplicate" }] } : undefined;
  await show();
  await fromMenu("메시지 선택…");
  await click(get("[data-selection-checkbox]"));
  expect(selected()).toEqual(["msg_a"]);
  await click("이전 메시지 불러오기");
  expect(queries().at(-1)?.url).toContain("cursor=more%2B%26");
  expect(turns()).toEqual(["msg_q", "msg_tool", "msg_tail"]);
  expect(selected()).toEqual(["msg_tool"]);
  expect(cache()?.messages.map((m) => m.id)).toEqual(["msg_q", "msg_tool", "msg_a", "msg_tail"]);
  expect(history().textContent).not.toContain("stale duplicate");
  expect(history().textContent).not.toContain("이전 메시지 불러오기");
  await click(get('[data-selectable-turn="msg_tail"] [data-selection-checkbox]'));
  expect(selected()).toEqual(["msg_tool", "msg_tail"]);
  await fromMenu("메시지 선택 끝내기");
  expect(selected()).toEqual([]);
});

it.each([false, true])("keeps the composer idle during pagination and responsive to edits (voice catalog %s)", async (voice) => {
  const composed = vi.spyOn(editor, "Composer");
  const older = pending<HistoryResponse>();
  useAppStore.setState({ features: voice ? ["opencode-media-v2"] : [] });
  head = { messages: [answer], older: "before" };
  respond = ({ url }) => {
    if (url.includes("cursor=")) return older.promise;
    if (url.includes("/audio/models?")) return { speech: ["mock/say"], transcription: ["mock/listen"] };
  };
  await show();
  expect(composed).toHaveBeenCalled();
  expect(calls.filter((c) => c.url.includes("/audio/models?"))).toHaveLength(voice ? 1 : 0);
  const field = draft();
  await input(field, "초안");
  composed.mockClear();
  const more = paneButton("이전 메시지 불러오기");
  await click(more);
  expect(more.disabled).toBe(true);
  await click(more);
  expect(queries().filter((q) => q.url.includes("cursor="))).toHaveLength(1);
  await act(async () => older.resolve({ messages: [question] }));
  expect(history().textContent).toContain(question.text);
  expect(draft()).toBe(field);
  expect(draft().value).toBe("초안");
  expect(composed).not.toHaveBeenCalled();
  await input(field, "초안 편집");
  expect(composed).toHaveBeenCalled();
  expect(useUI.getState().drafts[session.key]).toBe("초안 편집");
});

it("does not draw the line above the conversation again for another page, but when a selection begins", async () => {
  const drawn = vi.spyOn(boundary, "useSessionGrants");
  head = { messages: [answer], older: "before" };
  respond = ({ url }) => url.includes("cursor=") ? { messages: [question] } : undefined;
  await show();
  expect(drawn).toHaveBeenCalled();
  drawn.mockClear();
  await click("이전 메시지 불러오기");
  expect(turns()).toEqual(["msg_q", "msg_a"]);
  expect(drawn).not.toHaveBeenCalled();
  await fromMenu("메시지 선택…");
  expect(selecting()).toBe(true);
  expect(drawn).toHaveBeenCalled();
  await fromMenu("메시지 선택 끝내기");
  expect(selecting()).toBe(false);
});

it.each(["title", "draft"])("leaves focus in the %s field when leaving selection mode and editing in the same frame", async (target) => {
  await show();
  await fromMenu("메시지 선택…");
  const checkbox = get("[data-selection-checkbox]");
  expect(document.activeElement).toBe(checkbox);
  const queued: FrameRequestCallback[] = [];
  vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => queued.push(callback));
  await key(checkbox, "Escape");
  expect(selecting()).toBe(false);
  if (target === "title") await act(async () => useUI.getState().startRename(session.key));
  const field = target === "title" ? get<HTMLInputElement>('input[aria-label="세션 이름"]') : draft();
  field.focus();
  expect(document.activeElement).toBe(field);
  expect(queued.length).toBeGreaterThan(0);
  await act(async () => {
    for (const callback of queued.splice(0)) callback(performance.now());
    await new Promise<void>((resolve) => window.setTimeout(resolve, 0));
  });
  expect(document.activeElement === field).toBe(true);
  expect(field.isConnected).toBe(true);
});

it("offers retry for failed or offline older pages without dropping the readable tail", async () => {
  head = { messages: [answer], older: "page" };
  let attempts = 0;
  respond = ({ url }) => {
    if (!url.includes("cursor=")) return;
    attempts++;
    if (attempts === 1) return new Response("잠시 후 다시 시도", { status: 502 });
    if (attempts === 2) return { offline: true };
    return { messages: [question] };
  };
  await show();
  await click("이전 메시지 불러오기");
  expect(history().textContent).toContain("이전 메시지를 불러오지 못했습니다");
  expect(turns()).toEqual(["msg_a"]);
  await click(paneButton("다시 시도"));
  expect(history().textContent).toContain("오프라인");
  expect(cache()?.olderCursor).toBe("page");
  await click(paneButton("다시 시도"));
  expect(turns()).toEqual(["msg_q", "msg_a"]);
  expect(attempts).toBe(3);
});

it("recovers from unavailable history and only presents starters for a confirmed empty conversation", async () => {
  respond = ({ url }) => url.includes("/messages?") ? new Response("읽기 실패", { status: 502 }) : undefined;
  await show();
  expect(get("[data-history-error]").textContent).toContain("불러오지 못했습니다");
  expect(history().textContent).not.toContain("요약해줘");
  respond = () => undefined;
  head = { offline: true };
  await click(paneButton("다시 시도"));
  expect(get("[data-history-error]").textContent).toContain("오프라인");
  await click("Provider 관리");
  expect(useUI.getState()).toMatchObject({ mainView: "providers", providerShown: { id: session.provider } });
  useUI.getState().openSession(session.key);
  head = { messages: [] };
  await click(paneButton("다시 시도"));
  await input(draft(), "요청");
  await click("이 프로젝트 구조를 요약해줘");
  expect(draft().value).toBe("요청\n이 프로젝트 구조를 요약해줘");
});

it("navigates matching turns with wrapping and handles selection and search Escape independently", async () => {
  await show();
  await fromMenu("메시지 선택…");
  expect((await key(window, "f", { ctrlKey: true })).defaultPrevented).toBe(true);
  const search = get<HTMLInputElement>('[placeholder="대화 내용 검색…"]');
  await input(search, "검색");
  expect(document.body.textContent).toContain("1/2");
  await click("이전 일치 항목");
  expect(document.body.textContent).toContain("2/2");
  await click("다음 일치 항목");
  await key(search, "Enter", { shiftKey: true });
  expect(document.body.textContent).toContain("2/2");
  await input(search, "일치하지 않는 문장");
  expect(button("다음 일치 항목").disabled).toBe(true);
  await key(search, "Escape");
  expect(search.isConnected).toBe(false);
  expect(selecting()).toBe(true);
  await key(window, "Escape");
  expect(selecting()).toBe(false);
});

it("gives the focus back to where the search was begun", async () => {
  await show();
  const menu = get("[data-session-menu]");
  const field = () => get<HTMLInputElement>('[placeholder="대화 내용 검색…"]');
  await fromMenu("대화 내 검색");
  expect(document.activeElement).toBe(field());
  await click("검색 닫기");
  expect(document.activeElement).toBe(menu);

  draft().focus();
  await key(draft(), "f", { ctrlKey: true });
  await act(async () => { await new Promise((done) => setTimeout(done, 5)); });
  expect(document.activeElement).toBe(field());
  // Once more goes back to the field, and does not take it for where it came from.
  await key(field(), "f", { ctrlKey: true });
  await key(field(), "Escape");
  expect(document.activeElement).toBe(draft());

  // Someone who went on writing with the search open keeps the focus there.
  await fromMenu("대화 내 검색");
  draft().focus();
  await key(draft(), "Escape");
  expect(document.querySelector('[placeholder="대화 내용 검색…"]')).toBeNull();
  expect(document.activeElement).toBe(draft());
});

it("has everything the line had buttons for in its menu", async () => {
  useAppStore.setState({ providers: [{ ...provider, protocol: "pi-rpc", capabilities: { ...provider.capabilities, manageSessions: true } }] });
  await show();
  const names = (await openMenu(get("[data-session-menu]"))).map((el) => el.textContent);
  for (const name of ["대화 내 검색", "계획 보기 (1개 남음)", "메시지 선택…", "세션 분기 트리", "이름 변경", "협업", "대화 복사·내보내기", "사이드바에서 보기"]) {
    expect(names.find((n) => n?.startsWith(name)), name).toBeTruthy();
  }
  // Why it is in the lists: what it is at and where it works stand in the menu's head.
  expect(get("[role=menu]").textContent).toContain("일정 점검쉬는 중팀 노트 / main · Local · one");
  await key(get("[role=menu]"), "Escape");
  await fromMenu("세션 분기 트리");
  expect(get("[role=dialog]").textContent).toContain("트리");
});

it("retains the title on a refused edit, saves with the session owner, and uses plan revisions", async () => {
  useAppStore.setState({ providers: [{ ...provider, capabilities: { ...provider.capabilities, manageSessions: true } }] });
  await show();
  await fromMenu("이름 변경");
  const title = get<HTMLInputElement>('input[aria-label="세션 이름"]');
  expect(document.activeElement).toBe(title);
  await input(title, "새 제목");
  respond = ({ url }) => url.endsWith("/manage") ? new Response(null, { status: 409 }) : undefined;
  await click("제목 저장");
  expect(title.isConnected).toBe(true);
  expect(useToasts.getState().items.at(-1)?.title).toContain("실패");
  respond = () => undefined;
  await click("제목 저장");
  expect(title.isConnected).toBe(false);
  expect(document.activeElement).toBe(get("[data-session-menu]"));
  expect(writes().at(-1)?.body).toMatchObject({ title: "새 제목", action: "rename", project: "p", workspace: "w", epoch: "ep", generation: "gen" });
  await fromMenu("계획 보기 (1개 남음)");
  const plan = get<HTMLInputElement>('[placeholder="할 일 항목 추가…"]');
  await input(plan, "  추가 확인  ");
  expect((await key(plan, "Enter", { isComposing: true })).defaultPrevented).toBe(true);
  await click("추가");
  expect(writes().at(-1)?.body).toEqual({ revision: 3, items: [{ text: "새 기록", done: false }, { text: "추가 확인", done: false }] });
  const row = Array.from(document.querySelectorAll("span")).find((s) => s.textContent === "추가 확인")!.parentElement!;
  await click(row.querySelector("button")!);
  expect(writes().at(-1)?.body.revision).toBe(4);
  expect(document.body.textContent).toContain("세션 작업 계획 (1/2)");
  await click(row.querySelectorAll("button")[1]);
  expect(writes().at(-1)?.body.revision).toBe(5);
  expect(document.body.textContent).toContain("세션 작업 계획 (0/1)");
});

it("does not allow a previous store's pending pages or plan to replace the current cache", async () => {
  const older = pending<HistoryResponse>();
  const plan = pending<object>();
  head = { messages: [question], older: "private" };
  respond = ({ url }) => url.includes("cursor=") ? older.promise : url.endsWith("/insights/plan") ? plan.promise : undefined;
  await show();
  await click("이전 메시지 불러오기");
  const storageScope = "b".repeat(64);
  const other = { ...session, storageScope };
  respond = () => undefined;
  head = { messages: [{ ...question, text: "다른 대화" }] };
  await act(async () => {
    const providers = [{ ...provider, storageScope }];
    selectSessionStores(providers);
    useAppStore.setState({ providers, sessions: [other], sessionsByKey: { [session.key]: other } });
  });
  await show(other);
  expect(queries().at(-1)?.headers.get("X-Ez-Session-Store")).toBe("v1:" + storageScope);
  await act(async () => {
    older.resolve({ messages: [tool, answer] });
    plan.resolve({ plan: { revision: 91, items: [] } });
  });
  expect(cache()?.messages.map((m) => m.text)).toEqual(["다른 대화"]);
  expect(cache()?.plan?.revision).toBe(3);
  expect(history().textContent).not.toContain(question.text);
});

it("remounts the real pane for a reused session key and brings back the correct history and draft", async () => {
  const switchStore = async (storageScope: string, text: string) => {
    head = { messages: [{ ...question, text }] };
    await act(async () => useAppStore.getState().applySnapshot({
      generation: "new", projects: [project], providers: [{ ...provider, storageScope }], sessions: [{ ...session, storageScope }],
    }));
  };
  await render(<SessionWorkspace />);
  expect(document.body.textContent).toContain("열려 있는 세션이 없습니다");
  await act(async () => useUI.getState().openSession(session.key));
  await input(draft(), "원래 초안");
  await fromMenu("메시지 선택…");
  await click(get("[data-selection-checkbox]"));
  expect(selected()).toEqual([question.id]);
  await switchStore("a".repeat(64), "새 저장소 기록");
  expect(history().textContent).toContain("새 저장소 기록");
  expect(history().textContent).not.toContain(answer.text);
  expect(selected()).toEqual([]);
  expect(draft().value).toBe("");
  await input(draft(), "별도 초안");
  await switchStore("", "기존 저장소 기록");
  expect(draft().value).toBe("원래 초안");
  expect(history().textContent).not.toContain("새 저장소 기록");
  expect(history().textContent).toContain("기존 저장소 기록");
  await switchStore("a".repeat(64), "바뀐 기록");
  expect(draft().value).toBe("별도 초안");
  expect(history().textContent).toContain("바뀐 기록");
});

it("applies stream frames only to the open session and reconciles a gap from a new snapshot and history", async () => {
  vi.useFakeTimers();
  head = { messages: [question] };
  const active = { ...session, status: "running" };
  await show(active);
  connectEventStream([session.key]);
  const id = answer.id;
  await act(async () => {
    publish("text-delta", { key: "other", id: "elsewhere", offset: 0, delta: "다른 메시지" });
    publish("text-delta", { id, offset: 0, delta: "Hi" });
    publish("text-delta", { id, offset: 2, delta: " there" });
    publish("reasoning-delta", { id, offset: 0, delta: "검토 중" });
    await vi.advanceTimersByTimeAsync(55);
  });
  expect(history().textContent).toContain("Hi there");
  expect(history().textContent).not.toContain("다른 메시지");
  await act(async () => {
    publish("tool-update", { messageID: id, name: "bash", call: "call_live", status: "running", output: "ready" });
    publish("text-delta", { id, offset: 100, delta: "gap" });
    publish("text-delta", { id, offset: 104, delta: "gap" });
  });
  expect(history().textContent).not.toContain("gap");
  expect(writes().filter(({ url }) => url.endsWith("/subscription"))).toHaveLength(1);
  await act(async () => {
    publish("text", { id, text: "Hi there again" });
    publish("tool-update", { messageID: id, name: "bash", call: "call_live", status: "completed", output: "done" });
  });
  expect(history().textContent).toContain("Hi there again");
  // A head without the streamed reasoning or tool is still partial.
  const complete: Message = {
    ...answer, text: "Hi there again. " + answer.text, parts: [
      { id: "reason", kind: "reasoning", detail: "검토 중" },
      { id: "run", kind: "tool", name: "bash", call: "call_live", status: "completed", output: "done" },
      { id: "text", kind: "text", start: 0 },
    ],
  };
  head = { messages: [question, complete] };
  const before = queries().length;
  await act(async () => {
    publish("detail", {});
    publish("detail", {});
    publish("surface", { session: session.key, id: "one" });
    await vi.advanceTimersByTimeAsync(365);
  });
  expect(queries()).toHaveLength(before + 1);
  expect(cache()?.messages).toEqual(head.messages);
  await show();
  expect(history().dataset.live).toBe("idle");
  expect(history().textContent).toContain(complete.text);
  expect(turns()).toEqual([question.id, answer.id]);
});

it("reports the actual search range, highlights a tool and searches one more page on request", async () => {
  head = { messages: [tool, answer], older: "page" };
  respond = ({ url }) => url.includes("cursor=page") ? { messages: [question] } : undefined;
  await show();
  await fromMenu("대화 내 검색");
  const search = get<HTMLInputElement>('[placeholder="대화 내용 검색…"]');
  await input(search, "git status");
  expect(document.body.textContent).toContain("읽은 범위 0건");
  expect(document.body.textContent).toContain("이전 기록 남음");
  await click(get("input[type=checkbox]"));
  expect(document.body.textContent).toContain("1/1");
  await input(search, "clean");
  expect(document.body.textContent).toContain("1/1");
  await input(search, question.text);
  expect(document.body.textContent).toContain("읽은 범위 0건");
  await click("이전 페이지도 검색");
  expect(document.body.textContent).toContain("처음까지 확인");
  expect(document.body.textContent).toContain("1/1");
});

const jump = (id: string) => act(async () => {
  useUI.getState().jumpToMessage(session.key, id, "오래된 항목", { query: "오래된 항목", project: project.id, period: "7d" });
});

it.each([20, 21])("reaches page %d only after explicit continuation past page 20", async (depth) => {
  head = { messages: [answer], older: "1" };
  respond = ({ url }) => {
    if (!url.includes("cursor=")) return;
    const n = Number(url.split("cursor=")[1]);
    return { messages: [{ ...question, id: "msg_" + n }], older: String(n + 1) };
  };
  await show();
  await jump("msg_" + depth);
  const fetched = () => queries().filter((r) => r.url.includes("cursor=")).length;
  expect(fetched()).toBe(20);
  if (depth === 21) {
    expect(get("[data-history-target]").textContent).toContain("20페이지");
    await click("이전 기록 더 찾기");
    expect(fetched()).toBe(21);
  }
  expect(useUI.getState().messageTarget).toBeNull();
  expect(cache()?.messages[0].id).toBe("msg_" + depth);
});

it("stops a failed jump, distinguishes a missing result and returns with the original filters", async () => {
  head = { messages: [answer], older: "1" };
  respond = ({ url }) => url.includes("cursor=") ? new Response("조회 거절", { status: 403 }) : undefined;
  await show();
  await jump("gone");
  expect(get("[data-history-target]").textContent).toContain("조회 거절");
  expect(queries().filter((r) => r.url.includes("cursor="))).toHaveLength(1);
  respond = ({ url }) => url.includes("cursor=") ? { messages: [question] } : undefined;
  await click("이동 다시 시도");
  expect(get("[data-history-target]").textContent).toContain("처음까지 확인");
  await click("검색 결과로 돌아가기");
  expect(useUI.getState()).toMatchObject({ commandPaletteOpen: true, paletteQuery: { query: "오래된 항목", project: project.id, period: "7d" }, messageTarget: null });
});

it("ignores the old response after changing sessions and never clears a newer target", async () => {
  const delayed = pending<HistoryResponse>();
  head = { messages: [answer], older: "old" };
  respond = ({ url }) => url.includes("cursor=") ? delayed.promise : undefined;
  useUI.getState().openSession(session.key);
  await show();
  await jump("old");
  expect(get("[data-history-target]").textContent).toContain("찾고 있습니다");
  const next = session.key + "2";
  await act(async () => useUI.getState().openSession(next));
  expect(useUI.getState().messageTarget).toBeNull();
  await act(async () => useUI.getState().jumpToMessage(next, "later"));
  await act(async () => delayed.resolve({ messages: [{ ...question, id: "old" }], older: "another" }));
  expect(useUI.getState().messageTarget?.messageId).toBe("later");
  expect(cache()?.messages.map((m) => m.id)).toEqual([answer.id]);
  expect(queries().filter((r) => r.url.includes("cursor="))).toHaveLength(1);
});
