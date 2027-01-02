import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import { READ_RETRY_MS, retryingRead, transient } from "./retrying-read";

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

const total = READ_RETRY_MS.reduce((a, b) => a + b, 0);

describe("a read that is tried again by itself", () => {
  it("reads once when it answers", async () => {
    const read = vi.fn(async () => undefined);
    await retryingRead(read).run();
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(1);
  });

  it("tries again after each wait until it answers, then starts over with the short wait", async () => {
    let fail = 2;
    const read = vi.fn(async () => {
      if (fail-- > 0) throw new Error("down");
    });
    const r = retryingRead(read);
    await r.run();
    await vi.advanceTimersByTimeAsync(READ_RETRY_MS[0] - 1);
    expect(read).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(read).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(READ_RETRY_MS[1]);
    expect(read).toHaveBeenCalledTimes(3);
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(3);
    fail = 1;
    await r.run();
    await vi.advanceTimersByTimeAsync(READ_RETRY_MS[0]);
    expect(read).toHaveBeenCalledTimes(5);
  });

  it("gives up after the last wait until it is run again", async () => {
    const read = vi.fn(async () => { throw new Error("down"); });
    const r = retryingRead(read);
    await r.run();
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(1 + READ_RETRY_MS.length);
    await r.run();
    expect(read).toHaveBeenCalledTimes(2 + READ_RETRY_MS.length);
  });

  it("drops a planned try when it is run before that", async () => {
    let fail = 1;
    const read = vi.fn(async () => {
      if (fail-- > 0) throw new Error("down");
    });
    const r = retryingRead(read);
    await r.run();
    await r.run();
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("lets the later of two reads decide: the earlier one's failure plans nothing", async () => {
    const settle: { resolve: () => void; reject: (e: unknown) => void }[] = [];
    const read = vi.fn(() => new Promise<void>((resolve, reject) => settle.push({ resolve, reject })));
    const r = retryingRead(read);
    const first = r.run();
    const second = r.run();
    settle[0].reject(new Error("down"));
    await first;
    settle[1].resolve();
    await second;
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("does not try again when told the failure makes that pointless, at the failure or when the wait is over", async () => {
    const read = vi.fn(async () => { throw new Error("401"); });
    await retryingRead(read, { again: () => false }).run();
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(1);

    let signedIn = true;
    const other = vi.fn(async () => { throw new Error("down"); });
    await retryingRead(other, { again: () => signedIn }).run();
    signedIn = false;
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(other).toHaveBeenCalledTimes(1);
  });

  it("ends: nothing planned runs, a read that is out plans nothing, nor does one that begins later", async () => {
    const read = vi.fn(async () => { throw new Error("down"); });
    const r = retryingRead(read);
    const end = r.start();
    await r.run();
    end();
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(1);
    // The answer to what was sent before the screen was left reads once more.
    await r.run();
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(2);
    // The effect runs again: so do the tries.
    r.start();
    await r.run();
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(3 + READ_RETRY_MS.length);

    let reject: (e: unknown) => void = () => undefined;
    const slow = vi.fn(() => new Promise<void>((_, no) => { reject = no; }));
    const s = retryingRead(slow);
    const over = s.start();
    const out = s.run();
    over();
    reject(new Error("down"));
    await out;
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(slow).toHaveBeenCalledTimes(1);
  });
});

describe("a failure another try can get past", () => {
  it("is no answer at all, or the server's own failure", () => {
    expect(transient(new ApiError(0, "서버와 연결할 수 없습니다."))).toBe(true);
    expect(transient(new ApiError(502, "Bad Gateway"))).toBe(true);
    expect(transient(new ApiError(503, "Daemon 업데이트 중입니다."))).toBe(true);
    expect(transient(new TypeError("Failed to fetch"))).toBe(true);
  });

  it("is not a refusal: asking again gets the same answer", () => {
    expect(transient(new ApiError(401, "로그인이 필요합니다."))).toBe(false);
    expect(transient(new ApiError(404, "세션을 찾을 수 없습니다."))).toBe(false);
    expect(transient(new ApiError(409, "세션이 실행 중입니다."))).toBe(false);
  });

  it("stops a read from being tried again after a refusal", async () => {
    const read = vi.fn(async () => { throw new ApiError(404, "세션을 찾을 수 없습니다."); });
    await retryingRead(read, { again: transient }).run();
    await vi.advanceTimersByTimeAsync(total + 60_000);
    expect(read).toHaveBeenCalledTimes(1);
  });
});
