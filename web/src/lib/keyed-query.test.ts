import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createKeyedQuery } from "./keyed-query";

/** A reader whose answers the test gives when it chooses. */
function reader() {
  const calls: { key: string; signal: AbortSignal; answer: (value: string) => void; fail: (error: unknown) => void }[] = [];
  const read = (key: string, signal: AbortSignal) =>
    new Promise<string>((answer, fail) => {
      calls.push({ key, signal, answer, fail });
    });
  return { calls, read };
}

const settle = () => new Promise<void>((done) => queueMicrotask(done)).then(() => new Promise<void>((done) => queueMicrotask(done)));

describe("createKeyedQuery", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("reads once for every listener of a key and tells them all", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read);
    const first = vi.fn();
    const second = vi.fn();
    query.subscribe("w1", first);
    query.subscribe("w1", second);
    expect(calls.map((c) => c.key)).toEqual(["w1"]);
    expect(query.get("w1")).toMatchObject({ data: undefined, loading: true });
    calls[0].answer("main");
    await settle();
    expect(query.get("w1")).toEqual({ data: "main", error: undefined, loading: false });
    expect(first).toHaveBeenCalledTimes(2);
    expect(second).toHaveBeenCalledTimes(1);
    // A listener that comes while the answer is fresh shares it.
    query.subscribe("w1", vi.fn());
    expect(calls).toHaveLength(1);
    expect(query.get("w1")).toBe(query.get("w1"));
  });

  it("keeps the last answer beside the error of a read that failed", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read);
    query.subscribe("w1", () => {});
    calls[0].answer("main");
    await settle();
    void query.reload("w1");
    expect(query.get("w1")).toMatchObject({ data: "main", loading: true });
    const error = new Error("offline");
    calls[1].fail(error);
    await settle();
    expect(query.get("w1")).toEqual({ data: "main", error, loading: false });
    void query.reload("w1");
    calls[2].answer("feature");
    await settle();
    expect(query.get("w1")).toEqual({ data: "feature", error: undefined, loading: false });
  });

  it("gathers a burst of changes into one read", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read, 150);
    query.subscribe("w1", () => {});
    calls[0].answer("one");
    await settle();
    query.invalidate("w1");
    query.invalidate("w1");
    query.invalidate("w1");
    expect(calls).toHaveLength(1);
    vi.advanceTimersByTime(149);
    expect(calls).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(calls).toHaveLength(2);
    // A read asked for outright does not wait and takes the planned one with it.
    query.invalidate("w1");
    void query.reload("w1");
    expect(calls).toHaveLength(3);
    vi.advanceTimersByTime(1000);
    expect(calls).toHaveLength(3);
  });

  it("takes an answer that came another way in the place of the one a read would bring", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read);
    const told = vi.fn();
    query.put("w1", "given");
    query.subscribe("w1", told);
    expect(calls).toHaveLength(0);
    expect(query.get("w1")).toEqual({ data: "given", error: undefined, loading: false });
    void query.reload("w1");
    query.invalidate("w1");
    query.put("w1", "newer");
    expect(calls[0].signal.aborted).toBe(true);
    calls[0].answer("old");
    await settle();
    vi.advanceTimersByTime(1000);
    expect(query.get("w1")).toEqual({ data: "newer", error: undefined, loading: false });
    expect(told).toHaveBeenCalledTimes(2);
    expect(calls).toHaveLength(1);
  });

  it("lets a read finish while changes go on, and reads what came after it began", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read, 150);
    query.subscribe("w1", () => {});
    // Each read takes longer than it is to the next change.
    for (const [i, answer] of ["one", "two", "three"].entries()) {
      query.invalidate("w1");
      vi.advanceTimersByTime(400);
      query.invalidate("w1");
      vi.advanceTimersByTime(400);
      expect(calls).toHaveLength(i + 1);
      expect(calls[i].signal.aborted).toBe(false);
      calls[i].answer(answer);
      await settle();
      expect(query.get("w1").data).toBe(answer);
      vi.advanceTimersByTime(149);
      expect(calls).toHaveLength(i + 1);
      vi.advanceTimersByTime(1);
      expect(calls).toHaveLength(i + 2);
    }
    // No change since the last one began: there is no other.
    calls[3].fail(new Error("offline"));
    await settle();
    vi.advanceTimersByTime(1000);
    expect(calls).toHaveLength(4);
  });

  it("does not read again for nobody what changed during a read", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read, 150);
    const off = query.subscribe("w1", () => {});
    query.invalidate("w1");
    off();
    calls[0].answer("one");
    await settle();
    vi.advanceTimersByTime(1000);
    expect(calls).toHaveLength(1);
    query.subscribe("w1", () => {});
    expect(calls).toHaveLength(2);
  });

  it("drops an answer that a later read overtook", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read);
    query.subscribe("w1", () => {});
    void query.reload("w1");
    expect(calls[0].signal.aborted).toBe(true);
    calls[1].answer("new");
    await settle();
    calls[0].answer("old");
    await settle();
    expect(query.get("w1").data).toBe("new");
  });

  it("reads again for the next listener when a key changed while nobody listened", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read);
    const off = query.subscribe("w1", () => {});
    calls[0].answer("one");
    await settle();
    off();
    query.invalidate("w1");
    vi.advanceTimersByTime(1000);
    expect(calls).toHaveLength(1);
    // The old answer shows until the new one is in.
    query.subscribe("w1", () => {});
    expect(calls).toHaveLength(2);
    expect(query.get("w1")).toMatchObject({ data: "one", loading: true });
  });

  it("does not take a read that began before a change nobody was there for", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read);
    const off = query.subscribe("w1", () => {});
    off();
    query.invalidate("w1");
    query.subscribe("w1", () => {});
    expect(calls).toHaveLength(2);
    expect(calls[0].signal.aborted).toBe(true);
    calls[0].answer("before the change");
    calls[1].answer("after it");
    await settle();
    expect(query.get("w1").data).toBe("after it");
  });

  it("a planned read waits when its last listener leaves", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read, 150);
    const off = query.subscribe("w1", () => {});
    calls[0].answer("one");
    await settle();
    query.invalidate("w1");
    off();
    vi.advanceTimersByTime(1000);
    expect(calls).toHaveLength(1);
    query.subscribe("w1", () => {});
    expect(calls).toHaveLength(2);
  });

  it("reads every key with a listener again when everything may have changed", async () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read, 150);
    query.subscribe("w1", () => {});
    const off = query.subscribe("w2", () => {});
    calls[0].answer("one");
    calls[1].answer("two");
    await settle();
    off();
    query.invalidateAll();
    vi.advanceTimersByTime(150);
    expect(calls.slice(2).map((c) => c.key)).toEqual(["w1"]);
    query.subscribe("w2", () => {});
    expect(calls.slice(2).map((c) => c.key)).toEqual(["w1", "w2"]);
  });

  it("answers nothing for an empty key", () => {
    const { calls, read } = reader();
    const query = createKeyedQuery(read);
    query.subscribe("", () => {});
    query.invalidate("");
    void query.reload("");
    expect(calls).toHaveLength(0);
    expect(query.get("")).toEqual({ data: undefined, error: undefined, loading: false });
  });
});
