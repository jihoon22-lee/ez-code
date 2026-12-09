import { describe, expect, it } from "vitest";
import { ApiError } from "../lib/api";
import type { Message } from "../lib/types";
import { createPendingStore, type PendingDeps } from "./pending-prompts";

type Call = { url: string; method: string; body?: Record<string, unknown> };
type Responder = (call: Call) => unknown;

function harness(responders: Responder[]) {
  const calls: Call[] = [];
  const sleeps: number[] = [];
  let ids = 0;
  let seq = 100;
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
    newId: () => `req${++ids}`,
    nextSeq: () => ++seq,
  };
  const store = createPendingStore(deps);
  return { store, calls, sleeps };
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

  it("treats a 4xx answer as definite without a receipt lookup", async () => {
    const { store, calls } = harness([throwing(new ApiError(409, "Provider 상태가 변경되었습니다."))]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    expect(calls).toHaveLength(1);
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "definite", error: "Provider 상태가 변경되었습니다." });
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

  it("fails retryably when the Daemon never saw the request, and retries with the same ID", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(502, "Bad Gateway")),
      () => ({ requestID: "req1", status: "unseen" }),
      () => ({ requestID: "req1", status: "unseen" }),
      () => ({ requestID: "req1", messageID: "msg_1", status: "accepted" }),
    ]);
    const key = begin(store);
    await expect(store.submitPrompt(key, target)).rejects.toBeInstanceOf(ApiError);
    expect(entry(store, key)).toMatchObject({ state: "failed", failure: "indeterminate" });
    await store.retryPrompt(key, target, false);
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "POST /api/sessions/s1/prompt",
      "GET /api/sessions/s1/prompt-receipts/req1",
      "GET /api/sessions/s1/prompt-receipts/req1",
      "POST /api/sessions/s1/prompt",
    ]);
    expect(calls[3].body).toEqual(calls[0].body);
    expect(entry(store, key)).toMatchObject({ state: "accepted", requestId: "req1", seq: 102 });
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
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);
    await store.settled();
    expect(entry(store, key)).toMatchObject({ state: "accepted", messageId: "msg_1" });
  });

  it("drops an idle steer delivery only when nothing was stored for the old ID", async () => {
    const { store, calls } = harness([
      throwing(new ApiError(0, "offline")),
      () => ({ requestID: "req1", status: "unseen" }),
      () => ({ requestID: "req1", status: "unseen" }),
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

  it("drops sessions that no longer exist", () => {
    const { store } = harness([]);
    begin(store);
    store.beginPrompt("s2", { text: "x", payload, parts: [], steer: false, command: false, baselineUserIds: [] });
    let notified = 0;
    const off = store.subscribe("s1", () => notified++);
    store.pruneSessions(["s2"]);
    expect(store.read("s1").pending).toEqual([]);
    expect(store.read("s2").pending).toHaveLength(1);
    expect(notified).toBe(1);
    off();
    store.dropSession("s2");
    expect(store.read("s2").pending).toEqual([]);
  });
});
