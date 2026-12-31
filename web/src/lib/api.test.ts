import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, ApiError, ApiTimeoutError, DEFAULT_TIMEOUT_MS, timeoutFor } from "./api";
import { onUnauthorized } from "./auth-events";

type FetchArgs = [string, RequestInit];

/** A fetch that never answers until its signal aborts (a half-open connection). */
function stalled() {
  return vi.fn((_url: string, init: RequestInit) =>
    new Promise<Response>((_resolve, reject) => {
      init.signal?.addEventListener("abort", () => reject(init.signal?.reason ?? new DOMException("aborted", "AbortError")));
    }),
  );
}

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  onUnauthorized(null);
});

describe("api timeout", () => {
  it("gives up on a request that never answers, as an error whose outcome is unknown", async () => {
    const fetch = stalled();
    vi.stubGlobal("fetch", fetch);
    const call = api("/api/sessions/s1/queue", { method: "POST", body: { text: "안녕" } });
    const settled = vi.fn();
    call.catch(settled);
    await vi.advanceTimersByTimeAsync(DEFAULT_TIMEOUT_MS - 1);
    expect(settled).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(2000);
    const err = settled.mock.calls[0][0];
    expect(err).toBeInstanceOf(ApiTimeoutError);
    expect(err).toBeInstanceOf(ApiError);
    // Status 0, like a lost connection: never a definite 4xx, never a silent AbortError.
    expect(err.status).toBe(0);
    expect((fetch.mock.calls[0] as FetchArgs)[1].signal?.aborted).toBe(true);
  });

  it("covers reading the body, not only the response headers", async () => {
    const body = new ReadableStream<Uint8Array>({ start() {} }); // headers arrive, the body never does
    vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
      const res = new Response(body, { status: 200, headers: { "content-type": "application/json" } });
      init.signal?.addEventListener("abort", () => void body.cancel().catch(() => undefined));
      // What a real fetch does to a body in flight when its signal aborts.
      vi.spyOn(res, "json").mockImplementation(
        () => new Promise((_resolve, reject) => init.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")))),
      );
      return res;
    }));
    const call = api("/api/state");
    const settled = vi.fn();
    call.catch(settled);
    await vi.advanceTimersByTimeAsync(DEFAULT_TIMEOUT_MS + 1);
    expect(settled.mock.calls[0][0]).toBeInstanceOf(ApiTimeoutError);
  });

  it("a caller can set its own limit or none", async () => {
    vi.stubGlobal("fetch", stalled());
    const short = vi.fn();
    api("/api/state", { timeoutMs: 500 }).catch(short);
    const none = vi.fn();
    api("/api/state", { timeoutMs: false }).then(none, none);
    await vi.advanceTimersByTimeAsync(501);
    expect(short.mock.calls[0][0]).toBeInstanceOf(ApiTimeoutError);
    await vi.advanceTimersByTimeAsync(60 * 60 * 1000);
    expect(none).not.toHaveBeenCalled();
  });

  it("still applies when the caller passes a signal, and the caller's abort stays an AbortError", async () => {
    vi.stubGlobal("fetch", stalled());
    const timedOut = vi.fn();
    api("/api/state", { signal: new AbortController().signal }).catch(timedOut);
    const controller = new AbortController();
    const aborted = vi.fn();
    api("/api/state", { signal: controller.signal }).catch(aborted);
    controller.abort();
    await vi.advanceTimersByTimeAsync(0);
    expect(aborted.mock.calls[0][0]).toBeInstanceOf(DOMException);
    expect(aborted.mock.calls[0][0].name).toBe("AbortError");
    await vi.advanceTimersByTimeAsync(DEFAULT_TIMEOUT_MS + 1);
    expect(timedOut.mock.calls[0][0]).toBeInstanceOf(ApiTimeoutError);
  });

  it("keeps an answer that arrived in time and leaves no timer behind", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(200, { ok: true })));
    await expect(api("/api/state")).resolves.toEqual({ ok: true });
    expect(vi.getTimerCount()).toBe(0);
  });

  it("keeps the status of an answer that did arrive", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(409, { message: "Provider 상태가 변경되었습니다." })));
    await expect(api("/api/sessions/s1/prompt", { body: {} })).rejects.toMatchObject({ status: 409, message: "Provider 상태가 변경되었습니다." });
  });
});

describe("timeoutFor", () => {
  it("has one default and longer limits for the calls the Daemon itself allows longer", () => {
    expect(timeoutFor("GET", "/api/state", 0)).toBe(DEFAULT_TIMEOUT_MS);
    expect(timeoutFor("GET", "/api/sessions/pv~s1/messages?timeline=1", 0)).toBe(DEFAULT_TIMEOUT_MS);
    // Cloning a repository may take the Daemon five minutes.
    expect(timeoutFor("POST", "/api/projects", 0)).toBeGreaterThan(5 * 60_000);
    expect(timeoutFor("POST", "/api/projects/new", 0)).toBeGreaterThan(5 * 60_000);
    expect(timeoutFor("GET", "/api/projects/p1/usage", 0)).toBe(DEFAULT_TIMEOUT_MS);
    expect(timeoutFor("PATCH", "/api/projects/p1", 0)).toBe(DEFAULT_TIMEOUT_MS);
    // Starting or stopping a Provider waits for the Native process.
    expect(timeoutFor("POST", "/api/providers/pv/restart", 0)).toBeGreaterThan(DEFAULT_TIMEOUT_MS);
    expect(timeoutFor("GET", "/api/providers/pv/logs", 0)).toBe(DEFAULT_TIMEOUT_MS);
    // Push and pull talk to a remote.
    expect(timeoutFor("POST", "/api/workspaces/w1/git/remote", 0)).toBeGreaterThan(DEFAULT_TIMEOUT_MS);
    expect(timeoutFor("GET", "/api/workspaces/w1/git?x=/git/remote", 0)).toBe(DEFAULT_TIMEOUT_MS);
  });

  it("gives up on a prompt sooner and gives its receipt the time the Daemon may take: the receipt settles what happened", () => {
    expect(timeoutFor("POST", "/api/sessions/pv~s1/prompt", 0)).toBe(30_000);
    expect(timeoutFor("GET", "/api/sessions/pv~s1/prompt-receipts/req1", 0)).toBe(45_000);
    expect(timeoutFor("POST", "/api/sessions/pv~s1/prompt-receipts/req1/abandon", 0)).toBe(45_000);
  });

  it("allows a large upload its time", () => {
    const attachments = 16 * 1024 * 1024;
    expect(timeoutFor("POST", "/api/sessions/pv~s1/prompt", attachments)).toBeGreaterThan(4 * 60_000);
    expect(timeoutFor("POST", "/api/sessions/pv~s1/prompt", 2000)).toBeLessThan(31_000);
  });
});

describe("api 401", () => {
  it("reports a 401 of the app's API once per response and still throws it", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("로그인이 필요합니다.", { status: 401 })));
    const seen = vi.fn();
    onUnauthorized(seen);
    await expect(api("/api/sessions/s1/messages")).rejects.toMatchObject({ status: 401, message: "로그인이 필요합니다." });
    expect(seen).toHaveBeenCalledTimes(1);
  });

  it("leaves a 401 to a caller that handles it, and the pairing form's wrong code is not a sign-out", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("로그인이 필요합니다.", { status: 401 })));
    const seen = vi.fn();
    onUnauthorized(seen);
    await expect(api("/api/state", { unauthorized: "caller" })).rejects.toMatchObject({ status: 401 });
    await expect(api("/auth/pair", { method: "POST", body: { code: "x" } })).rejects.toMatchObject({ status: 401 });
    expect(seen).not.toHaveBeenCalled();
  });

  it("does not report other failures", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("없음", { status: 404 })));
    const seen = vi.fn();
    onUnauthorized(seen);
    await expect(api("/api/sessions/s1/messages")).rejects.toMatchObject({ status: 404 });
    expect(seen).not.toHaveBeenCalled();
  });
});

describe("a refusal's JSON body", () => {
  it("is kept on the error, so a caller can read fields beyond the message", async () => {
    // A restore that left the working tree mixed answers 409 {message, mixed, undo}.
    const body = { message: "복원하지 못했습니다", mixed: true, undo: "pre1" };
    vi.stubGlobal("fetch", vi.fn(async () => json(409, body)));
    const err = await api("/api/sessions/s1/checkpoints/cp1/restore", { method: "POST", body: {} }).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 409, message: "복원하지 못했습니다", payload: body });
  });

  it("has no payload for a plain-text refusal", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("작업을 중단한 뒤 복원하세요.", { status: 409 })));
    const err = await api("/api/x", { method: "POST", body: {} }).catch((e) => e);
    expect(err).toMatchObject({ status: 409, message: "작업을 중단한 뒤 복원하세요." });
    expect((err as ApiError).payload).toBeUndefined();
  });
});

describe("the code the Daemon names a refusal by", () => {
  it("is kept on the error beside the sentence and the status", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("세션이 실행 중입니다.\n", { status: 409, headers: { "Ez-Error": "session-running" } })));
    await expect(api("/api/sessions/pv~s1/prompt", { body: {} })).rejects.toMatchObject({
      status: 409,
      message: "세션이 실행 중입니다.",
      code: "session-running",
    });
  });

  it("is absent for a Daemon that names none, and a name this page does not know is kept as it came", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("세션이 실행 중입니다.", { status: 409 })));
    const plain = await api("/api/x").catch((err: ApiError) => err);
    expect(plain).toBeInstanceOf(ApiError);
    expect((plain as ApiError).code).toBeUndefined();

    vi.stubGlobal("fetch", vi.fn(async () => json(503, { message: "잠시 뒤 다시 시도하세요." })));
    expect(((await api("/api/x").catch((err: ApiError) => err)) as ApiError).code).toBeUndefined();

    vi.stubGlobal("fetch", vi.fn(async () => new Response("나중에 생긴 거절", { status: 409, headers: { "Ez-Error": "something-newer" } })));
    expect(((await api("/api/x").catch((err: ApiError) => err)) as ApiError).code).toBe("something-newer");
  });

  it("carries the approval a project-boundary refusal waits for", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response("허락해야 합니다.", { status: 409, headers: { "Ez-Error": "project-boundary", "Ez-Approval": "bt_1" } })),
    );
    await expect(api("/api/sessions/pv~s1/prompt", { body: {} })).rejects.toMatchObject({ status: 409, code: "project-boundary", approval: "bt_1" });
    vi.stubGlobal("fetch", vi.fn(async () => new Response("세션이 실행 중입니다.", { status: 409, headers: { "Ez-Error": "session-running" } })));
    expect(((await api("/api/x").catch((err: ApiError) => err)) as ApiError).approval).toBeUndefined();
  });
});
