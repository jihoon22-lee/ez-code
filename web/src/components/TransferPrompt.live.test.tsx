// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, project, session, type Call } from "../../tests/component-fixture";
import { ALWAYS_CONFIRM_DELAY_MS } from "../lib/permission-hotkeys";
import type { TransferApproval } from "../lib/project-boundary";
import { connectEventStream, disconnectEventStream } from "../store/app-store";
import type { SendConsent, WaitingTransfer } from "../store/boundary-transfers";
import { beginPrompt, getPendingPrompts, sendWaiting, submitPrompt } from "../store/pending-prompts";
import { useToasts } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { SessionTransfers } from "./TransferPrompt";

const target = { session, epoch: "ep", generation: "gen" };
const file = { kind: "file" as const, value: "guide/api.md", sourceWorkspace: "old", target: "docs", targetName: "문서 포털", bytes: 12 * 1024 };
const result = { kind: "session" as const, value: "fixture~ses_9", sourceName: "응답 설계", sourceWorkspace: "lib", target: "lib", targetName: "공통 라이브러리" };
const question = (id: string, more: Partial<TransferApproval> = {}): TransferApproval =>
  ({ id, session: session.key, status: "pending", ...file, ...more }) as TransferApproval;
const accepted = { state: "accepted", messageID: "msg_1" };

/** What the Daemon keeps, and what it says to a message. */
let kept: Map<string, TransferApproval>;
let prompted: (r: Call) => unknown;
let other: (r: Call) => unknown;
const { get, button, click, writes, calls, render } = componentFixture((r) => {
  const special = other(r);
  if (special !== undefined) return special;
  if (r.url.endsWith("/prompt")) return prompted(r);
  const id = decodeURIComponent(r.url.split("/boundary/")[1] ?? "");
  if (!id) return { transfers: [...kept.values()].filter((item) => item.status === "pending"), settled: {} };
  const item = kept.get(id);
  if (!item) return new Response("없음", { status: 404 });
  return r.method === "GET" ? item : { status: r.body.action };
});
const asks = (item: TransferApproval) => {
  kept.set(item.id, item);
  return new Response("확인", { status: 409, headers: { "Ez-Error": "project-boundary", "Ez-Approval": item.id } });
};
beforeEach(() => {
  kept = new Map();
  prompted = () => asks(question("bt_1"));
  other = () => undefined;
  vi.useFakeTimers();
});

const cancelled = vi.fn<(held: WaitingTransfer) => void>();
const send = (id: string, consent?: SendConsent) => sendWaiting(id, target, consent).catch(() => false);
const show = (onSend: typeof send | undefined = send) =>
  render(<SessionTransfers session={session} onSend={onSend} onCancel={cancelled} />);
const settle = () => act(async () => { await vi.advanceTimersByTimeAsync(ALWAYS_CONFIRM_DELAY_MS + 10); });
/** Writes a message that takes something along, up to the question about it. */
async function write(text = "이 문서대로 고쳐 주세요") {
  const references = [{ kind: "file" as const, value: file.value, workspace: "old" }];
  await act(async () => {
    const key = beginPrompt(session.key, { text, payload: { text, attachments: [], references }, parts: [], steer: false, command: false, baselineUserIds: [] });
    await submitPrompt(key, target);
  });
}
const card = () => get("[data-transfer-prompt]");
const labels = (parent: ParentNode = card()) => Array.from(parent.querySelectorAll("button"), (b) => b.textContent);
const messages = () => writes().filter((r) => r.url.endsWith("/prompt"));
const answers = () => writes().filter((r) => r.url.includes("/boundary/"));
const said = () => useToasts.getState().items.at(-1);

it("asks above the composer what goes along, from where and how much of it", async () => {
  prompted = () => asks(question("bt_1", { items: [
    file, { ...file, value: "guide/errors.md", bytes: 3 * 1024 },
    { ...result, bytes: 400 * 1024, included: 256 * 1024, partial: true },
  ] }));
  await show();
  expect(document.querySelector("[role=group]")).toBeNull();
  await write();
  expect(get(`#${CSS.escape(card().getAttribute("aria-labelledby")!)}`).textContent)
    .toBe("문서 포털, 공통 라이브러리의 파일 2개와 세션 결과 1개를 이 세션에 보냅니다");
  expect(Array.from(card().querySelectorAll("li"), (li) => li.textContent)).toEqual([
    "문서 포털 guide/api.md 12KB", "문서 포털 guide/errors.md 3KB", "공통 라이브러리 응답 설계 400KB 가운데 앞 256KB만",
  ]);
  expect(card().textContent).toContain("이 문서대로 고쳐 주세요");
  expect(card().textContent).toContain("허용하면 다음부터 문서 포털, 공통 라이브러리의 내용을 붙여도 묻지 않습니다.");
  expect(labels()).toEqual(["허용하고 보내기", "이번만 보내기", "취소"]);
  // It is off the conversation until it is sent.
  expect(getPendingPrompts(session.key).pending).toHaveLength(0);
});

it("allows and sends with one press, and leads to where it is taken back", async () => {
  await show();
  await write();
  await settle();
  prompted = () => accepted;
  await click("허용하고 보내기");
  expect(messages()).toHaveLength(2);
  const [asked, sent] = messages().map((r) => r.body);
  expect(sent).toMatchObject({ requestId: asked.requestId, text: asked.text, native: { ...asked.native as object, grants: ["bt_1"], consent: "remember" } });
  expect(document.querySelector("[data-transfer-prompt]")).toBeNull();
  expect(said()).toMatchObject({ kind: "success", title: "앞으로 문서 포털의 내용은 묻지 않고 보냅니다" });
  said()!.action!.run();
  expect(useUI.getState()).toMatchObject({ mainView: "project", projectShown: { id: project.id, part: "access" } });
  expect(answers()).toEqual([]);
});

it("sends once without a word about the next time", async () => {
  await show();
  await write();
  await settle();
  prompted = () => accepted;
  await click("이번만 보내기");
  expect(messages().at(-1)!.body.native).toMatchObject({ grants: ["bt_1"], consent: "once" });
  expect(useToasts.getState().items).toEqual([]);
});

it("takes the second click of a double click for no answer", async () => {
  await show();
  await write();
  expect(button("허용하고 보내기").getAttribute("aria-disabled")).toBe("true");
  await click("허용하고 보내기");
  expect(messages()).toHaveLength(1);
});

it("asks again, and says why, when something has changed since the question", async () => {
  await show();
  await write();
  await settle();
  prompted = () => asks(question("bt_2", { bytes: 20 * 1024 }));
  await click("허용하고 보내기");
  expect(card().dataset.transferPrompt).toBe("bt_2");
  expect(card().textContent).toContain("그사이 자료나 세션이 바뀌어 다시 묻습니다.");
  expect(card().textContent).toContain("20KB");
  expect(useToasts.getState().items).toEqual([]);
  // This is a new question, so the click that is still under way is no answer to it.
  await click("허용하고 보내기");
  expect(messages()).toHaveLength(2);
});

it("keeps the question open when the Daemon could not store the answer", async () => {
  await show();
  await write();
  await settle();
  prompted = () => new Response("허락을 저장하지 못했습니다.", { status: 409, headers: { "Ez-Error": "access-unsaved" } });
  await click("허용하고 보내기");
  expect(card().dataset.transferPrompt).toBe("bt_1");
  expect(labels()).toEqual(["허용하고 보내기", "이번만 보내기", "취소"]);
  expect(useToasts.getState().items).toEqual([]);
});

it.each([
  ["approved", "다른 기기에서 허용했습니다.", "보내기", { grants: ["bt_1"], consent: "once" }],
  ["rejected", "다른 기기에서 거절했습니다. 다시 보내면 한 번 더 묻습니다.", "다시 보내기", {}],
  ["changed", "자료가 바뀌었습니다. 다시 보내면 바뀐 자료로 묻습니다.", "다시 보내기", {}],
  ["used", "시간이 지나 요청이 끝났습니다. 다시 보내면 한 번 더 묻습니다.", "다시 보내기", {}],
  ["", "시간이 지나 요청이 끝났습니다. 다시 보내면 한 번 더 묻습니다.", "다시 보내기", {}],
])("tells what became of a question that is %j by now", async (status, note, label, native) => {
  await show();
  await write();
  await settle();
  if (status) kept.set("bt_1", question("bt_1", { status } as Partial<TransferApproval>));
  else kept.delete("bt_1");
  await publish({ session: session.key });
  expect(card().textContent).toContain(note);
  expect(card().textContent).not.toContain("허용하면 다음부터");
  expect(labels()).toEqual([label, "취소"]);
  await click(label);
  const { references, ...rest } = messages()[1].body.native as Record<string, unknown>;
  expect(rest).toEqual(native);
  expect(references).toEqual((messages()[0].body.native as Record<string, unknown>).references);
});

it("offers to read again, and no answer, when it does not know the question", async () => {
  let down = true;
  other = ({ url, method }) => down && method === "GET" && url.endsWith("/bt_1") ? new Response("다시", { status: 503 }) : undefined;
  await show();
  await write();
  await settle();
  expect(card().textContent).toContain("보낼 자료를 확인하지 못했습니다.");
  expect(labels()).toEqual(["다시 확인", "취소"]);
  down = false;
  await click("다시 확인");
  expect(labels()).toEqual(["허용하고 보내기", "이번만 보내기", "취소"]);
  // A later failure does not take the question away.
  down = true;
  await publish({ session: session.key });
  expect(labels()).toEqual(["허용하고 보내기", "이번만 보내기", "취소"]);
});

it("does not send while the session cannot take a message", async () => {
  await show(undefined);
  await render(<SessionTransfers session={session} onCancel={cancelled} />);
  await write();
  await settle();
  expect([button("허용하고 보내기").disabled, button("이번만 보내기").disabled, button("취소").disabled]).toEqual([true, true, false]);
});

it.each([204, 404, 409])("hands the message back on cancel, whatever became of the question (%i)", async (status) => {
  await show();
  await write("두 줄\n글");
  other = ({ method, url }) => method === "POST" && url.endsWith("/boundary/bt_1") ? new Response(status === 204 ? null : "끝남", { status }) : undefined;
  await click("취소");
  expect(answers().map((r) => r.body)).toEqual([{ action: "reject" }]);
  expect(cancelled).toHaveBeenCalledOnce();
  expect(cancelled.mock.calls[0][0]).toMatchObject({ id: "bt_1", entry: { text: "두 줄\n글", payload: { references: [{ value: file.value }] } } });
  expect(messages()).toHaveLength(1);
  cancelled.mockClear();
});

it("keeps the message when the refusal did not arrive", async () => {
  await show();
  await write();
  other = ({ method, url }) => method === "POST" && url.includes("/boundary/") ? new Response("저장소가 바쁩니다.", { status: 503 }) : undefined;
  await click("취소");
  expect(cancelled).not.toHaveBeenCalled();
  expect(said()).toMatchObject({ kind: "error", title: "응답 전송 실패", detail: "저장소가 바쁩니다." });
  expect(button("취소").disabled).toBe(false);
});

it("lets another device allow a message or refuse it, but not send it", async () => {
  kept.set("bt_7", question("bt_7", { preview: "휴대폰에서 쓴 글", items: [file, { ...file, value: "guide/errors.md" }] }));
  await show();
  const there = get('[data-boundary="transfer"]');
  expect(there.textContent).toContain("문서 포털의 파일 2개를 이 세션에 보냅니다");
  expect(there.textContent).toContain("휴대폰에서 쓴 글");
  expect(labels(there)).toEqual(["이번만 허용", "거절"]);
  // Another answer can have been faster.
  other = ({ method }) => method === "POST" ? new Response("이미 처리했습니다.", { status: 409 }) : undefined;
  await click("이번만 허용");
  expect(said()).toMatchObject({ kind: "error", detail: "이미 처리했습니다." });
  other = ({ method }) => method === "POST" && kept.delete("bt_7") ? { status: "approved" } : undefined;
  await click("이번만 허용");
  expect(answers().map((r) => r.body)).toEqual([{ action: "once", count: 2 }, { action: "once", count: 2 }]);
  expect(said()).toMatchObject({ title: "허용했습니다. 메시지를 쓴 기기에서 보내세요." });
  expect(document.querySelector("[data-boundary]")).toBeNull();

  other = ({ method }) => method === "POST" && kept.delete("bt_8") ? { status: "rejected" } : undefined;
  kept.set("bt_8", question("bt_8"));
  await publish({ session: session.key });
  await click("거절");
  expect(answers().at(-1)).toMatchObject({ url: expect.stringContaining("/bt_8"), body: { action: "reject" } });
  expect(answers().at(-1)!.body.count).toBeUndefined();
  expect(document.querySelector("[data-boundary]")).toBeNull();
  expect(messages()).toEqual([]);
});

it("says that it does not know what waits, and looks again", async () => {
  kept.set("bt_7", question("bt_7", { preview: "휴대폰에서 쓴 글" }));
  other = () => new Response("", { status: 503 });
  await show();
  expect(get("[role=alert]").textContent).toBe("보내기를 기다리는 메시지가 있는지 확인하지 못했습니다.다시 확인");
  other = () => undefined;
  await click("다시 확인");
  expect(get('[data-boundary="transfer"]').textContent).toContain("휴대폰에서 쓴 글");
  expect(document.querySelectorAll("[role=alert]")).toHaveLength(1);
});

it("shows a question of this page once, also when an older list still has it", async () => {
  await show();
  await write();
  await settle();
  expect(document.querySelectorAll("[role=group]")).toHaveLength(1);
  prompted = () => accepted;
  await click("이번만 보내기");
  await publish({ session: session.key }); // the list still says that bt_1 waits
  expect(document.querySelectorAll("[role=group]")).toHaveLength(0);
});

it("leaves out what a slow answer says of the session shown before", async () => {
  const slow = pending<unknown>();
  other = ({ url }) => url.includes(encodeURIComponent(session.key)) && url.endsWith("/boundary") ? slow.promise : undefined;
  await show();
  await render(<SessionTransfers session={{ key: "fixture~ses_2", project: project.id }} onSend={send} onCancel={cancelled} />);
  await act(async () => { slow.resolve({ transfers: [question("bt_1")] }); });
  expect(document.querySelectorAll("[role=group]")).toHaveLength(0);
  expect(writes()).toEqual([]);
});

it("reads again only for its own session", async () => {
  await show();
  const before = calls.length;
  await publish({ session: "fixture~ses_2" });
  expect(calls).toHaveLength(before);
  await publish({ session: session.key });
  expect(calls).toHaveLength(before + 1);
});

/** Has the Daemon tell the page that something about a boundary changed. */
async function publish(info: object) {
  let stream!: EventTarget;
  vi.stubGlobal("EventSource", class extends EventTarget {
    static OPEN = 1;
    readyState = 1;
    constructor() { super(); stream = this; }
    close() { this.readyState = 2; }
  });
  connectEventStream([session.key]);
  try {
    await act(async () => { stream.dispatchEvent(new MessageEvent("boundary", { data: JSON.stringify(info) })); });
  } finally {
    disconnectEventStream();
  }
}
