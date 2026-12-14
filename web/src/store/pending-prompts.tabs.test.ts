// Two tabs of one browser that both hold a first prompt whose answer was lost
// (store/held-requests.ts puts the failed bubble back in each) and both send
// it again. Each tab is a store of its own; they share one Daemon that keeps
// a receipt per request ID, fences an abandoned ID, delivers each ID once and
// counts what reached Native.
import { describe, expect, it } from "vitest";
import { ApiError } from "../lib/api";
import { resendRequestID } from "../request-id";
import { createPendingStore, type PendingDeps } from "./pending-prompts";

type Receipt = { text: string; status: "accepted" | "abandoned"; messageID: string };

function fakeDaemon() {
  const receipts = new Map<string, Receipt>();
  const queue = new Map<string, string>();
  const delivered: string[] = [];
  // Request IDs whose POST is lost on the way, before the Daemon stores anything.
  const drop = new Set<string>();
  let messages = 0;
  function deliver(id: string, text: string): Receipt {
    const rec = { text, status: "accepted" as const, messageID: `msg${String(++messages).padStart(4, "0")}` };
    receipts.set(id, rec);
    delivered.push(id);
    return rec;
  }
  async function request<T>(url: string, options?: { method?: string; body?: unknown }): Promise<T> {
    await Promise.resolve();
    const method = options?.method ?? "GET";
    const body = (options?.body ?? {}) as Record<string, unknown>;
    let m: RegExpExecArray | null;
    if (method === "POST" && url === "/api/sessions/s1/prompt") {
      const id = String(body.requestId);
      const text = String(body.text);
      if (drop.has(id)) throw new ApiError(0, "서버와 연결할 수 없습니다.");
      const rec = receipts.get(id);
      if (rec) {
        // A repeat of a stored request answers from its receipt; a fenced ID or another body is refused.
        if (rec.status === "abandoned" || rec.text !== text) throw new ApiError(409, "같은 전송 ID로 보낸 다른 요청이 있습니다.");
        return { requestID: id, messageID: rec.messageID, status: rec.status } as T;
      }
      const stored = deliver(id, text);
      return { requestID: id, messageID: stored.messageID, status: "accepted" } as T;
    }
    if (method === "POST" && (m = /^\/api\/sessions\/s1\/prompt-receipts\/([^/]+)\/abandon$/.exec(url))) {
      if (!receipts.has(m[1])) receipts.set(m[1], { text: "", status: "abandoned", messageID: "" });
      const rec = receipts.get(m[1])!;
      return { requestID: m[1], status: rec.status, ...(rec.messageID ? { messageID: rec.messageID } : {}) } as T;
    }
    if (method === "GET" && (m = /^\/api\/sessions\/s1\/prompt-receipts\/([^/]+)$/.exec(url))) {
      const rec = receipts.get(m[1]);
      if (!rec) return { requestID: m[1], status: "unseen" } as T;
      return { requestID: m[1], status: rec.status, ...(rec.messageID ? { messageID: rec.messageID } : {}) } as T;
    }
    if (method === "POST" && url === "/api/sessions/s1/queue") {
      // As the Daemon's queue add: an ID with a receipt was delivered already.
      const id = String(body.id);
      const rec = receipts.get(id);
      if (rec) {
        if (rec.status === "abandoned" || rec.text !== body.text) throw new ApiError(409, "전송 ID 충돌");
        return undefined as T;
      }
      queue.set(id, String(body.text));
      return { id } as T;
    }
    throw new Error(`unexpected ${method} ${url}`);
  }
  /** The queue sends its rows as prompts under their own IDs, once the run is over. */
  function drain() {
    for (const [id, text] of queue) {
      queue.delete(id);
      const rec = receipts.get(id);
      if (!rec) deliver(id, text);
    }
  }
  return { request, delivered, drop, drain };
}

function tab(daemon: ReturnType<typeof fakeDaemon>, name: string) {
  let ids = 0;
  let seq = 0;
  const deps: PendingDeps = {
    request: daemon.request,
    sleep: async () => {},
    // Each tab's own new IDs: random in the page, distinct here.
    newId: () => `${name}${String(++ids).padStart(31, "0")}`.slice(0, 32),
    resendId: resendRequestID,
    nextSeq: () => ++seq,
  };
  return createPendingStore(deps);
}

const target = { session: { key: "s1", project: "p", workspace: "w" }, epoch: "e", generation: "g" };
const TEXT = "결제 모듈의 반올림 오류를 고쳐 줘";
const FIRST = "0123456789abcdef0123456789abcdef";

function bothTabs() {
  const daemon = fakeDaemon();
  const a = tab(daemon, "a");
  const b = tab(daemon, "b");
  // The first send's answer was lost before the Daemon stored it; each tab put its bubble back.
  const keyA = a.restoreFailed("s1", FIRST, TEXT);
  const keyB = b.restoreFailed("s1", FIRST, TEXT);
  const entry = (store: typeof a, key: string) => store.read("s1").pending.find((p) => p.key === key)!;
  return { daemon, a, b, keyA, keyB, entry };
}

describe("a first prompt whose answer was lost, sent again from two tabs", () => {
  it("is delivered once when both resend at the same time", async () => {
    const { daemon, a, b, keyA, keyB, entry } = bothTabs();
    await Promise.allSettled([a.retryPrompt(keyA, target, false), b.retryPrompt(keyB, target, false)]);
    expect(daemon.delivered).toHaveLength(1);
    expect(entry(a, keyA)).toMatchObject({ state: "accepted" });
    expect(entry(b, keyB)).toMatchObject({ state: "accepted", messageId: entry(a, keyA).messageId });
  });

  it("is delivered once when one tab resends after the other's resend was delivered", async () => {
    const { daemon, a, b, keyA, keyB, entry } = bothTabs();
    await a.retryPrompt(keyA, target, false);
    await b.retryPrompt(keyB, target, false);
    expect(daemon.delivered).toHaveLength(1);
    expect(entry(b, keyB)).toMatchObject({ state: "accepted", messageId: entry(a, keyA).messageId });
  });

  it("is delivered once when one tab is a resend behind the other", async () => {
    const { daemon, a, b, keyA, keyB, entry } = bothTabs();
    // A's first resend is lost on the way too; A fences it and resends once more.
    const lost = resendRequestID(FIRST);
    daemon.drop.add(lost);
    await expect(a.retryPrompt(keyA, target, false)).rejects.toBeInstanceOf(ApiError);
    expect(entry(a, keyA)).toMatchObject({ state: "failed", failure: "indeterminate", requestId: lost });
    daemon.drop.clear();
    await a.retryPrompt(keyA, target, false);
    expect(daemon.delivered).toHaveLength(1);
    // B is still at the first ID. Its resend meets A's fence: refused, and nothing is delivered.
    await expect(b.retryPrompt(keyB, target, false)).rejects.toBeInstanceOf(ApiError);
    expect(daemon.delivered).toHaveLength(1);
    // Sent once more, it arrives where A's went.
    await b.retryPrompt(keyB, target, false);
    expect(daemon.delivered).toHaveLength(1);
    expect(entry(b, keyB)).toMatchObject({ state: "accepted", messageId: entry(a, keyA).messageId });
  });

  it("is delivered once when the other tab, seeing the session run, puts it into the queue", async () => {
    const { daemon, a, b, keyA, keyB } = bothTabs();
    await a.retryPrompt(keyA, target, false);
    // B's composer in queue mode (Composer.tsx): the receipt is checked first, then the text is queued under the request's next ID.
    expect(await b.checkFailed("s1", keyB)).toBe("absent");
    const id = b.nextRequestId("s1", keyB);
    await daemon.request("/api/sessions/s1/queue", { method: "POST", body: { id, text: TEXT, action: "add" } });
    daemon.drain();
    expect(daemon.delivered).toHaveLength(1);
  });
});
