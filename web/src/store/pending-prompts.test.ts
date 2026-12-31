import { describe, expect, it } from "vitest";
import { ApiError, ApiTimeoutError } from "../lib/api";
import type { Message } from "../lib/types";
import { receiptOutcome } from "../lib/conversation-state";
import { createPendingStore, type PendingDeps } from "./pending-prompts";

type Call = { url: string; method: string; body?: Record<string, unknown> };
type Responder = (call: Call) => unknown;

function harness(responders: Responder[]) {
  const calls: Call[] = [];
  const sleeps: number[] = [];
  let ids = 0;
  let seq = 100;
  const control: { idError: Error | null } = { idError: null };
  const deps: PendingDeps = {
    async request<T>(url: string, options?: { method?: string; body?: unknown }) {
      const call = { url, method: options?.method ?? "GET", body: options?.body as Record<string, unknown> | undefined };
      calls.push(call);
      const next = responders.shift();
      if (!next) throw new Error(`unexpected request ${call.method} ${url}`);
      return next(call) as T;
    },
    async sleep(ms: number) {
      sleeps.push(ms);
    },
    newId: () => {
      if (control.idError) throw control.idError;
      return `req${++ids}`;
    },
    // The next ID in this harness's sequence; what it was derived from is kept.
    resendId: (previous: string) => {
      if (control.idError) throw control.idError;
      resentFrom.push(previous);
      return `req${++ids}`;
    },
    nextSeq: () => ++seq,
  };
  const resentFrom: string[] = [];
  const store = createPendingStore(deps);
  return { store, calls, sleeps, control, resentFrom, deps };
}

const target = { session: { key: "s1", project: "p", workspace: "w" }, epoch: "e", generation: "g" };
const payload = { text: "안녕", attachments: [], references: [] };

function begin(store: ReturnType<typeof createPendingStore>, extra: Partial<Parameters<ReturnType<typeof createPendingStore>["beginPrompt"]>[1]> = {}) {
  return store.beginPrompt("s1", { text: "안녕", payload, parts: [], steer: false, command: false, baselineUserIds: [], ...extra });
}

const entry = (store: ReturnType<typeof createPendingStore>, key: string) => store.read("s1").pending.find((p) => p.key === key);
const throwing = (err: unknown): Responder => () => { throw err; };

describe("pending prompt store", () => {
  it("records an accepted receipt", async () => {
    const { store, calls } = harness([() => ({ requestID: "req1", messageID: "msg_1", status: "accepted" })]);
    const key = begin(store);
    expect(entry(store, key)).toMatchObject({ state: "sending", requestId: "req1", seq: 101 });
    await store.submitPrompt(key, target);
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1" });
    expect(calls[0]).toMatchObject({ url: "/api/sessions/s1/prompt", method: "POST" });
    expect(calls[0].body).toMatchObject({ requestId: "req1", text: "안녕" });
  });

  it("marks a rejected receipt as a definite failure and mints a new ID on retry", async () => {
    const { store, calls } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "rejected" }),
      () => ({ requestID: "req2", messageID: "msg_2", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "definite" });
    await store.retryPrompt(key, target, false);
    expect(calls[1].body).toMatchObject({ requestId: "req2" });
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_2", requestId: "req2" });
  });

  it("asks the Daemon to clear the draft in the first body only, and returns the row it cleared", async () => {
    const { store, calls } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted", draftRevision: 42 }),
      () => ({ requestID: "req2", messageID: "msg_2", status: "rejected" }),
      () => ({ requestID: "req3", messageID: "msg_3", status: "accepted" }),
    ]);
    expect(await store.submitPrompt(begin(store), target, { clearDraft: true })).toBe(42);
    expect(calls[0].body).toMatchObject({ requestId: "req1", clearDraft: true });
    // Without the option the body is as before.
    const second = begin(store);
    await expect(store.submitPrompt(second, target)).rejects.toBeInstanceOf(ApiError);
    expect(calls[1].body).not.toHaveProperty("clearDraft");
    // A resend under a new ID never asks: the user may have typed the next draft.
    expect(await store.retryPrompt(second, target, false)).toBeUndefined();
    expect(calls[2].body).toMatchObject({ requestId: "req3" });
    expect(calls[2].body).not.toHaveProperty("clearDraft");
  });

  it("treats a 4xx answer as definite without a receipt lookup", async () => {
    const { store, calls } = harness([throwing(new ApiError(409, "Provider 상태가 변경되었습니다."))]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    expect(calls).toHaveLength(1);
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "definite", error: "Provider 상태가 변경되었습니다." });
  });

  const asks = (id: string) => throwing(new ApiError(409, "허락", undefined, "project-boundary", id));
  const withFile = { payload: { ...payload, references: [{ kind: "file" as const, value: "b.ts", workspace: "wB", label: "B · b.ts" }] } };

  it("keeps the question apart from a failure and sends the answer with this input, once", async () => {
    const { store, calls } = harness([
      asks("bt_1"), () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
      asks("bt_2"), () => ({ requestID: "req2", messageID: "msg_2", status: "accepted" }),
    ]);
    for (const [i, consent] of [[1, "once"], [2, "remember"]] as const) {
      const key = begin(store, withFile);
      await store.submitPrompt(key, target, { clearDraft: true });
      expect(entry(store, key)).toBeUndefined();
      expect(calls.at(-1)?.body?.native).not.toHaveProperty("grants");
      const id = "bt_" + i;
      expect(store.read("s1").waiting).toMatchObject([{ id }]);
      expect(await store.sendWaiting("wrong", target, consent)).toBe(false);
      const twice = await Promise.all([store.sendWaiting(id, target, consent), store.sendWaiting(id, target, consent)]);
      expect(twice).toEqual([true, false]);
      expect(calls).toHaveLength(2 * i);
      expect(calls.at(-1)?.body).toMatchObject({ requestId: "req" + i, native: { grants: [id], consent } });
      expect(calls.at(-1)?.body).not.toHaveProperty("clearDraft");
      expect(store.read("s1").waiting).toEqual([]);
      expect(entry(store, key)).toMatchObject({ state: "accepted" });
    }
  });

  it("asks again what has changed since, and keeps the question when the answer could not be kept", async () => {
    const { store, calls } = harness([
      asks("bt_1"), asks("bt_2"),
      throwing(new ApiError(409, "허락을 저장하지 못했습니다.", undefined, "access-unsaved")),
      asks("bt_3"), () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store, withFile);
    await store.submitPrompt(key, target);
    expect(await store.sendWaiting("bt_1", target, "once")).toBe(false);
    expect(store.read("s1").waiting).toMatchObject([{ id: "bt_2", again: true }]);
    await expect(store.sendWaiting("bt_2", target, "remember")).rejects.toMatchObject({ code: "access-unsaved" });
    expect(store.read("s1").waiting).toMatchObject([{ id: "bt_2", again: true }]);
    expect(entry(store, key)).toBeUndefined();
    // Without an answer it is another question about the same message.
    expect(await store.sendWaiting("bt_2", target)).toBe(false);
    expect(calls.at(-1)?.body?.native).toEqual({ references: [{ kind: "file", value: "b.ts", workspace: "wB" }] });
    expect(store.read("s1").waiting).toMatchObject([{ id: "bt_3", again: false }]);
    expect(await store.sendWaiting("bt_3", { ...target, epoch: "later" }, "once")).toBe(true);
    expect(calls.at(-1)?.body).toMatchObject({ requestId: "req1", epoch: "later", native: { grants: ["bt_3"], consent: "once" } });
  });

  it("adopts the stored receipt when the response was lost", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "서버와 연결할 수 없습니다.")),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    expect(calls[1]).toMatchObject({ url: "/api/sessions/s1/prompt-receipts/req1", method: "GET" });
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1" });
  });

  it("mints a new ID only after the fence answers abandoned", async () => {
    const { store, calls, resentFrom } = harness([
      throwing(new ApiError(502, "Bad Gateway")),
      () => ({ requestID: "req1", status: "unseen" }),
      () => ({ requestID: "req1", status: "abandoned" }),
      () => ({ requestID: "req2", messageID: "msg_2", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate" });
    await store.retryPrompt(key, { ...target, generation: "g2" }, false);
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "POST /api/sessions/s1/prompt",
      "GET /api/sessions/s1/prompt-receipts/req1",
      "POST /api/sessions/s1/prompt-receipts/req1/abandon",
      "POST /api/sessions/s1/prompt",
    ]);
    // A genuinely new request ID carries the current epoch/generation. It is
    // derived from the fenced one, as another tab holding it would derive it.
    expect(resentFrom).toEqual(["req1"]);
    expect(calls[3].body).toMatchObject({ requestId: "req2", generation: "g2" });
    expect(entry(store, key)).toMatchObject({ state: "accepted", requestId: "req2", seq: 102, chained: true });
  });

  it("does not take a refusal of the first POST under a derived ID as proof that nothing was stored", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(502, "Bad Gateway")),
      () => ({ requestID: "req1", status: "unseen" }),
      () => ({ requestID: "req1", status: "abandoned" }),
      // Another tab's prompt runs: this one is refused, and its receipt is read.
      throwing(new ApiError(409, "세션이 작업 중입니다.", undefined, "session-running")),
      () => ({ requestID: "req2", status: "unseen" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    await expect(store.retryPrompt(key, target, false)).rejects.toBeInstanceOf(ApiError);
    expect(calls.map((c) => `${c.method} ${c.url}`).slice(3)).toEqual(["POST /api/sessions/s1/prompt", "GET /api/sessions/s1/prompt-receipts/req2"]);
    // Left open: the next retry fences req2 before anything else goes out.
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate", requestId: "req2" });
  });

  it("a bubble put back after a reload asks the Daemon before anything is sent", async () => {
    // Stored before the reload: adopted, and no prompt is posted.
    const stored = harness([() => ({ requestID: "old1", messageID: "msg_1", status: "accepted" })]);
    const key = stored.store.restoreFailed("s1", "old1", "안녕");
    expect(entry(stored.store, key)).toMatchObject({ state: "failed", failure: "indeterminate", requestId: "old1", text: "안녕" });
    // The same request is not put back twice.
    expect(stored.store.restoreFailed("s1", "old1", "안녕")).toBe(key);
    expect(stored.store.read("s1").pending).toHaveLength(1);
    await stored.store.retryPrompt(key, target, false);
    expect(stored.calls.map((c) => `${c.method} ${c.url}`)).toEqual(["POST /api/sessions/s1/prompt-receipts/old1/abandon"]);
    expect(entry(stored.store, key)).toMatchObject({ state: "accepted", messageId: "msg_1", requestId: "old1" });

    // Never stored and now fenced: sent under a new ID.
    const absent = harness([
      () => ({ requestID: "old1", status: "abandoned" }),
      () => ({ requestID: "req1", messageID: "msg_2", status: "accepted" }),
    ]);
    const second = absent.store.restoreFailed("s1", "old1", "안녕");
    await absent.store.retryPrompt(second, target, false);
    expect(absent.calls[1].body).toMatchObject({ requestId: "req1", text: "안녕" });

    // Unreadable: the same ID goes out again, so the Daemon can tell.
    const unknown = harness([
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "old1", messageID: "msg_3", status: "accepted" }),
    ]);
    const third = unknown.store.restoreFailed("s1", "old1", "안녕");
    await unknown.store.retryPrompt(third, target, false);
    expect(unknown.calls[1].body).toMatchObject({ requestId: "old1", text: "안녕" });
    expect(entry(unknown.store, third)).toMatchObject({ state: "accepted", requestId: "old1" });
  });

  it("an answer to the resend of a put-back bubble proves nothing about the first send", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")), // fence unreadable
      throwing(new ApiError(409, "Provider 상태가 변경되었습니다.")),
      () => ({ requestID: "old1", status: "unseen" }),
    ]);
    const key = store.restoreFailed("s1", "old1", "안녕");
    await expect(store.retryPrompt(key, target, false)).rejects.toBeInstanceOf(ApiError);
    // The receipt was read, and the outcome stays open.
    expect(calls[2]).toMatchObject({ method: "GET", url: "/api/sessions/s1/prompt-receipts/old1" });
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate", requestId: "old1" });
  });

  it("does not treat a plain unseen read as grounds for a new ID", async () => {
    // The original POST may still be on its way to the receipt INSERT.
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "req1", status: "unseen" }),
      throwing(new ApiError(0, "offline")), // fence call fails: same ID
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    await store.retryPrompt(key, target, false);
    expect(calls[2]).toMatchObject({ method: "POST", url: "/api/sessions/s1/prompt-receipts/req1/abandon" });
    const posts = calls.filter((c) => c.url.endsWith("/prompt"));
    expect(posts.map((c) => c.body?.requestId)).toEqual(["req1", "req1"]);
    expect(posts[1].body).toEqual(posts[0].body);
    expect(entry(store, key)).toMatchObject({ state: "accepted", requestId: "req1" });
  });

  it("adopts the receipt the fence finds instead of sending again", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")),
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    await store.retryPrompt(key, target, false);
    expect(calls[2]).toMatchObject({ method: "POST", url: "/api/sessions/s1/prompt-receipts/req1/abandon" });
    expect(calls.filter((c) => c.url.endsWith("/prompt"))).toHaveLength(1);
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1", requestId: "req1" });
  });

  it("mints a new ID when the fence finds a rejected receipt", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")),
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "req1", messageID: "msg_1", status: "rejected" }),
      () => ({ requestID: "req2", messageID: "msg_2", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    await store.retryPrompt(key, target, false);
    expect(calls[2]).toMatchObject({ method: "POST", url: "/api/sessions/s1/prompt-receipts/req1/abandon" });
    expect(calls[3].body).toMatchObject({ requestId: "req2" });
    expect(entry(store, key)).toMatchObject({ state: "accepted", requestId: "req2" });
  });

  it("a prompt POST that timed out may have been delivered: the receipt decides, a retry keeps the ID", async () => {
    const { store, calls } = harness([
      throwing(new ApiTimeoutError()), // the POST stalled; the Daemon may have stored it
      throwing(new ApiTimeoutError()), // the receipt read stalled too
      throwing(new ApiTimeoutError()), // retry: the fence call stalls
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }), // same ID, same body: the Daemon replays the receipt
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiTimeoutError);
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate", requestId: "req1" });
    await store.retryPrompt(key, target, false);
    const posts = calls.filter((c) => c.url.endsWith("/prompt"));
    expect(posts.map((c) => c.body?.requestId)).toEqual(["req1", "req1"]);
    expect(posts[1].body).toEqual(posts[0].body);
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1", requestId: "req1" });
  });

  it("adopts the receipt of a prompt POST that timed out after the Daemon stored it", async () => {
    const { store, calls } = harness([
      throwing(new ApiTimeoutError()),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1" });
    expect(calls).toHaveLength(2);
  });

  it("sends once when 다시 시도 is clicked twice before the fence answers", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")),
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "req1", status: "abandoned" }),
      () => ({ requestID: "req2", messageID: "msg_2", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    const first = store.retryPrompt(key, target, false);
    // The bubble shows the retry at once, so the second click finds nothing to retry.
    expect(entry(store, key)).toMatchObject({ state: "sending" });
    const second = store.retryPrompt(key, target, false);
    await Promise.all([first, second]);
    const posts = calls.filter((c) => c.url.endsWith("/prompt"));
    expect(posts.map((c) => c.body?.requestId)).toEqual(["req1", "req2"]);
    expect(calls.filter((c) => c.url.endsWith("/abandon"))).toHaveLength(1);
    expect(entry(store, key)).toMatchObject({ state: "accepted", requestId: "req2" });
  });

  it("leaves the bubble failed, as it was, when the retry cannot be prepared", async () => {
    const { store, control } = harness([
      throwing(new ApiError(0, "offline")),
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "req1", status: "abandoned" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    control.idError = new Error("no entropy");
    await expect(store.retryPrompt(key, target, false)).rejects.toThrow("no entropy");
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate", error: "offline", requestId: "req1" });
  });

  it("falls back to the receipt read on a Daemon without the fence", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")),
      throwing(new ApiError(0, "offline")),
      throwing(new ApiError(404, "404 page not found")), // old Daemon: no abandon route
      () => ({ requestID: "req1", status: "unseen" }),
      () => ({ requestID: "req2", messageID: "msg_2", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    await store.retryPrompt(key, target, false);
    expect(calls.map((c) => `${c.method} ${c.url}`).slice(2)).toEqual([
      "POST /api/sessions/s1/prompt-receipts/req1/abandon",
      "GET /api/sessions/s1/prompt-receipts/req1",
      "POST /api/sessions/s1/prompt",
    ]);
    expect(calls[4].body).toMatchObject({ requestId: "req2" });
  });

  it("resends the identical first body with the same ID while the receipt cannot be read", async () => {
    const down = new ApiError(0, "서버와 연결할 수 없습니다.");
    const { store, calls } = harness([
      throwing(down), // first POST: stored on the Daemon, response lost
      throwing(down), // receipt lookup fails (Daemon restarting)
      throwing(down), // retry: fence call fails
      throwing(new ApiError(409, "Provider 상태가 변경되었습니다.")), // same-ID resend rejected by pre-checks
      throwing(down), // lookup after the failed resend fails too
      throwing(down), // retry: fence call fails again
      throwing(new ApiError(409, "Provider 상태가 변경되었습니다.")),
      throwing(down),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }), // retry: the fence finds the receipt
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    const restarted = { ...target, epoch: "e2", generation: "g2" };
    await expect(store.retryPrompt(key, restarted, false)).rejects.toBeInstanceOf(ApiError);
    expect(calls[2]).toMatchObject({ method: "POST", url: "/api/sessions/s1/prompt-receipts/req1/abandon" });
    // A 4xx on a repeated POST says nothing about the first attempt.
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate", requestId: "req1" });
    await expect(store.retryPrompt(key, restarted, false)).rejects.toBeInstanceOf(ApiError);
    expect(entry(store, key)).toMatchObject({ failure: "indeterminate", requestId: "req1" });
    await store.retryPrompt(key, restarted, false);
    const posts = calls.filter((c) => c.url.endsWith("/prompt"));
    expect(posts.map((c) => c.body?.requestId)).toEqual(["req1", "req1", "req1"]);
    expect(posts[1].body).toEqual(posts[0].body);
    expect(posts[2].body).toEqual(posts[0].body);
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1", requestId: "req1" });
  });

  it("fences a failed prompt before it may be queued", async () => {
    const down = new ApiError(0, "offline");
    const { store, calls } = harness([
      throwing(down),
      throwing(down), // submit: lookup fails → indeterminate
      throwing(down), // check: fence call fails → unknown, keep the bubble
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }), // check: the fence finds it → adopt
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    expect(await store.checkFailed("s1", key)).toBe("unknown");
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate" });
    expect(await store.checkFailed("s1", key)).toBe("stored");
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1" });
    expect(calls[2]).toMatchObject({ method: "POST", url: "/api/sessions/s1/prompt-receipts/req1/abandon" });

    // A plain unseen read is not enough; only the fence's answer is.
    const second = harness([throwing(down), () => ({ requestID: "req1", status: "unseen" }), () => ({ requestID: "req1", status: "abandoned" })]);
    const k2 = begin(second.store);
    await expect(second.store.submitPrompt(k2, target)).rejects.toBeInstanceOf(ApiError);
    expect(await second.store.checkFailed("s1", k2)).toBe("absent");
    expect(second.calls[2].url).toBe("/api/sessions/s1/prompt-receipts/req1/abandon");

    // Old Daemon without the fence: the receipt read decides.
    const old = harness([
      throwing(down),
      throwing(down),
      throwing(new ApiError(405, "Method Not Allowed")),
      () => ({ requestID: "req1", status: "unseen" }),
    ]);
    const k4 = begin(old.store);
    await expect(old.store.submitPrompt(k4, target)).rejects.toBeInstanceOf(ApiError);
    expect(await old.store.checkFailed("s1", k4)).toBe("absent");

    const definite = harness([throwing(new ApiError(409, "conflict"))]);
    const k3 = begin(definite.store);
    await expect(definite.store.submitPrompt(k3, target)).rejects.toBeInstanceOf(ApiError);
    expect(await definite.store.checkFailed("s1", k3)).toBe("absent");
    expect(definite.calls).toHaveLength(1);
  });

  it("does not POST again on retry when the lost request was stored after all", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")),
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate" });
    await store.retryPrompt(key, target, false);
    expect(calls.filter((c) => c.url.endsWith("/prompt"))).toHaveLength(1);
    await store.settled();
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1" });
  });

  it("drops an idle steer delivery only after the old ID is fenced", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "req1", status: "unseen" }),
      () => ({ requestID: "req1", status: "abandoned" }),
      () => ({ requestID: "req2", messageID: "msg_2", status: "accepted" }),
    ]);
    const key = begin(store, { steer: true, payload: { ...payload, delivery: "steer" } });
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    await store.retryPrompt(key, target, false);
    const native = (calls[3].body as { native?: unknown }).native;
    expect(calls[3].body).toMatchObject({ requestId: "req2" });
    expect(native).toBeUndefined();
    expect(entry(store, key)).toMatchObject({ state: "accepted", steer: false });
  });

  it("polls an uncertain receipt with backoff and stops after the budget", async () => {
    const { store, sleeps, calls } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      ...Array.from({ length: 5 }, () => () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" })),
    ]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    await store.settled();
    expect(sleeps).toEqual([800, 1600, 3200, 6400, 12800]);
    expect(calls).toHaveLength(6);
    expect(entry(store, key)).toMatchObject({ state: "uncertain" });
  });

  it("re-reads an uncertain receipt when the session changes, after polling has given up", async () => {
    const { store, calls } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      ...Array.from({ length: 5 }, () => () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" })),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    await store.settled();
    expect(entry(store, key)).toMatchObject({ state: "uncertain" });
    // The Daemon settled the receipt and its session event arrived.
    await store.recheckReceipts("s1");
    expect(calls).toHaveLength(7);
    expect(calls[6]).toMatchObject({ url: "/api/sessions/s1/prompt-receipts/req1", method: "GET" });
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1" });
  });

  it("shows a receipt the Daemon closed as rejected as a failure, with why, that may be retried", async () => {
    const { store } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      ...Array.from({ length: 5 }, () => () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" })),
      () => ({ requestID: "req1", messageID: "msg_1", status: "rejected" }),
    ]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    await store.settled();
    store.update("s1", key, { stale: true });
    await store.recheckReceipts("s1");
    const failed = entry(store, key);
    expect(failed).toMatchObject({ state: "failed", failure: "definite" });
    expect(failed?.error).toBe(receiptOutcome({ status: "rejected" }).error);
    expect(failed?.stale).toBeUndefined();
  });

  it("keeps an uncertain bubble while the receipt is unchanged or cannot be read", async () => {
    const { store } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      ...Array.from({ length: 5 }, () => () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" })),
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      throwing(new ApiError(0, "서버와 연결할 수 없습니다.")),
    ]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    await store.settled();
    await store.recheckReceipts("s1");
    await store.recheckReceipts("s1");
    expect(entry(store, key)).toMatchObject({ state: "uncertain" });
  });

  it("re-reads each uncertain receipt once at a time and nothing else", async () => {
    let answer: (v: unknown) => void = () => {};
    const { store, calls } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
      () => new Promise((r) => { answer = r; }),
    ]);
    const accepted = begin(store);
    await store.submitPrompt(accepted, target);
    const uncertain = begin(store, { text: "둘" });
    store.update("s1", uncertain, { state: "uncertain", messageId: "msg_2" });
    const first = store.recheckReceipts("s1");
    const second = store.recheckReceipts("s1");
    answer({ requestID: "req2", messageID: "msg_2", status: "accepted" });
    await Promise.all([first, second]);
    // One read, for the uncertain one only.
    expect(calls.map((c) => c.url)).toEqual(["/api/sessions/s1/prompt", "/api/sessions/s1/prompt-receipts/req2"]);
    expect(entry(store, uncertain)).toMatchObject({ state: "accepted" });
  });

  it("says so and stops asking once the Daemon no longer follows an uncertain receipt; a later read still settles it", async () => {
    const { store, sleeps, calls } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain", unresolved: true }),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store, { command: true });
    await store.submitPrompt(key, target);
    await store.settled();
    expect(sleeps).toEqual([800, 1600]);
    expect(entry(store, key)).toMatchObject({ state: "uncertain", unresolved: true, command: true });
    // Its session changed: the Daemon may have found the message after all.
    await store.recheckReceipts("s1");
    expect(calls).toHaveLength(4);
    expect(entry(store, key)).toMatchObject({ state: "accepted" });
    expect(entry(store, key)?.unresolved).toBeUndefined();
  });

  it("does not poll a replayed receipt the Daemon no longer follows", async () => {
    const { store, sleeps } = harness([() => ({ requestID: "req1", messageID: "msg_1", status: "uncertain", unresolved: true })]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    await store.settled();
    expect(sleeps).toEqual([]);
    expect(entry(store, key)).toMatchObject({ state: "uncertain", unresolved: true });
  });

  it("settles an uncertain receipt from polling", async () => {
    const { store, sleeps } = harness([
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      () => ({ requestID: "req1", messageID: "msg_1", status: "uncertain" }),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    await store.settled();
    expect(sleeps).toEqual([800, 1600]);
    expect(entry(store, key)).toMatchObject({ state: "accepted" });
  });

  it("reconciles against history, remembers aliases (bounded) and marks stale prompts", async () => {
    const { store } = harness([() => ({ requestID: "req1", messageID: "msg_1", status: "accepted" })]);
    const key = begin(store);
    await store.submitPrompt(key, target);
    const history: Message[] = [{ id: "msg_1", role: "user", text: "안녕" }];
    store.reconcileSessionPending("s1", history);
    expect(store.read("s1").pending).toEqual([]);
    expect(store.read("s1").aliases.get("msg_1")).toBe(key);
    expect(store.wasResolved("s1", key)).toBe(true);

    const steer = begin(store, { steer: true });
    store.update("s1", steer, { state: "accepted", messageId: "msg_9" });
    store.reconcileSessionPending("s1", history, { idleSeq: 1000 });
    expect(entry(store, steer)).toMatchObject({ stale: true });

    for (let i = 0; i < 600; i++) {
      const k = begin(store);
      store.update("s1", k, { state: "accepted", messageId: `msg_a${i}` });
      store.reconcileSessionPending("s1", [{ id: `msg_a${i}`, role: "user", text: "안녕" }]);
    }
    expect(store.read("s1").aliases.size).toBeLessThanOrEqual(500);
  });

  it("keeps a new session's failed first prompt, with its text and body, for retry", async () => {
    // DraftSessionPane registers the bubble before the session pane mounts;
    // a failed send must leave the prompt there, not drop it.
    const withFile = { text: "첫 요청", attachments: [{ name: "a.png", mime: "image/png", data: "AAAA" }], references: [] };
    const { store, calls } = harness([
      throwing(new ApiError(502, "Daemon에 연결할 수 없습니다.")),
      () => ({ requestID: "req1", status: "unseen" }),
    ]);
    const key = begin(store, { text: "첫 요청", payload: withFile });
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate", text: "첫 요청", payload: withFile });
    expect(calls[0].body).toMatchObject({ text: "첫 요청", requestId: "req1" });
  });

  it("lists the sessions it holds something for, and drops one when told", () => {
    const { store } = harness([]);
    begin(store);
    store.beginPrompt("s2", { text: "x", payload, parts: [], steer: false, command: false, baselineUserIds: [] });
    let notified = 0;
    const off = store.subscribe("s1", () => notified++);
    expect(store.heldSessions().sort()).toEqual(["s1", "s2"]);
    store.dropSession("s1");
    expect(store.heldSessions()).toEqual(["s2"]);
    expect(store.read("s1").pending).toEqual([]);
    expect(store.read("s2").pending).toHaveLength(1);
    expect(notified).toBe(1);
    off();
    store.dropSession("s2");
    expect(store.read("s2").pending).toEqual([]);
  });
});

it("notifies only for a confirmed partial result and leaves whole replies alone", async () => {
  const { store, deps } = harness([() => ({ status: "accepted", partialResults: 1 }), () => ({ status: "accepted" })]);
  const notices: [string, number][] = [];
  deps.partialResults = (key, count) => notices.push([key, count]);
  await store.submitPrompt(begin(store), target);
  await store.submitPrompt(begin(store), target);
  expect(notices).toEqual([["s1", 1]]);
});
