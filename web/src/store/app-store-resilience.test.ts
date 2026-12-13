// What the store does when something on the way to it goes wrong: a listener
// of the stream throws, a frame cannot be read, a read of the attention list
// fails. Over a stand-in EventSource and fetch (the web suite has no DOM).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { READ_RETRY_MS as ATTENTION_RETRY_MS } from "../lib/retrying-read";
import { connectEventStream, disconnectEventStream, streamBus, useAppStore } from "./app-store";

class FakeEventSource {
  static readonly OPEN = 1;
  static last: FakeEventSource | null = null;
  readyState = 0;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  private listeners = new Map<string, ((ev: { data: string }) => void)[]>();
  constructor(readonly url: string) {
    FakeEventSource.last = this;
  }
  addEventListener(name: string, fn: (ev: { data: string }) => void) {
    this.listeners.set(name, [...(this.listeners.get(name) ?? []), fn]);
  }
  close() {
    this.readyState = 2;
  }
  emit(name: string, data: unknown) {
    const frame = { data: typeof data === "string" ? data : JSON.stringify(data) };
    for (const fn of this.listeners.get(name) ?? []) fn(frame);
  }
}

function open(): FakeEventSource {
  connectEventStream(["pv~s1"]);
  const es = FakeEventSource.last;
  if (!es) throw new Error("no stream was opened");
  return es;
}

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
const settle = async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); };
const row = (key: string) => ({ key, provider: "pv", native: key.slice(3), project: "p1", workspace: "ws1", title: key, status: "idle", updated: 1 });

let errors: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
  FakeEventSource.last = null;
  vi.stubGlobal("EventSource", FakeEventSource);
  errors = vi.spyOn(console, "error").mockImplementation(() => undefined);
});

afterEach(() => {
  disconnectEventStream();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  errors.mockRestore();
});

describe("a listener of the stream that throws", () => {
  it("is reported, and the other listeners still get the event and the ones after it", () => {
    const es = open();
    const seen: string[] = [];
    const stops = [
      streamBus.onWorkspaceChanged(() => { throw new Error("pane A broke"); }),
      streamBus.onWorkspaceChanged((e) => seen.push(e.workspace)),
    ];
    es.emit("workspace-changed", { workspace: "ws1", kinds: ["files"] });
    es.emit("workspace-changed", { workspace: "ws2", kinds: ["files"] });
    stops.forEach((stop) => stop());
    expect(seen).toEqual(["ws1", "ws2"]);
    expect(errors).toHaveBeenCalledTimes(2);
  });

  it("does not keep the others from reading again after a resync", () => {
    const es = open();
    let reads = 0;
    const stops = [
      streamBus.onResync(() => { throw new Error("pane A broke"); }),
      streamBus.onResync(() => { reads += 1; }),
    ];
    vi.stubGlobal("fetch", vi.fn(async () => json({})));
    es.emit("resync", null);
    stops.forEach((stop) => stop());
    expect(reads).toBe(1);
    expect(errors).toHaveBeenCalledTimes(1);
  });
});

describe("a frame about sessions, Providers or Projects that cannot be read", () => {
  it("makes the page read the state once for a burst, and the frames after it still apply", async () => {
    const fetch = vi.fn(async (_url: string) => json({ generation: "g", projects: [], providers: [{ id: "pv" }], sessions: [row("pv~s1"), row("pv~missed")] }));
    vi.stubGlobal("fetch", fetch);
    const es = open();
    es.emit("session", "{not json");
    es.emit("session", { title: "a row without a key" });
    es.emit("remove", { key: "pv~s1" });
    es.emit("providers", null);
    es.emit("projects", "[");
    expect(fetch.mock.calls.filter((c) => c[0] === "/api/state")).toHaveLength(1);
    es.emit("session", row("pv~after"));
    await settle();
    expect(useAppStore.getState().sessions.map((s) => s.key).sort()).toEqual(["pv~after", "pv~missed", "pv~s1"]);
    expect(errors).toHaveBeenCalledTimes(5);

    // The burst is over: the next unreadable frame reads again.
    es.emit("session", "{not json");
    expect(fetch.mock.calls.filter((c) => c[0] === "/api/state")).toHaveLength(2);
    await settle();
    for (const key of ["pv~after", "pv~missed", "pv~s1"]) useAppStore.getState().removeSessionLocal(key);
  });

  it("leaves an unreadable live frame out without a state read", () => {
    const fetch = vi.fn(async (_url: string) => json({}));
    vi.stubGlobal("fetch", fetch);
    const es = open();
    const seen: unknown[] = [];
    const stop = streamBus.onTextDelta((e) => seen.push(e));
    es.emit("text-delta", "{not json");
    es.emit("text-delta", { key: "pv~s1", id: "m1", offset: 0, delta: "a" });
    stop();
    expect(seen).toEqual([{ key: "pv~s1", id: "m1", offset: 0, delta: "a" }]);
    expect(fetch).not.toHaveBeenCalled();
  });
});

describe("a read of the attention list that fails", () => {
  const attentionCalls = (fetch: ReturnType<typeof vi.fn>) => fetch.mock.calls.filter((c) => c[0] === "/api/attention").length;

  beforeEach(() => {
    vi.useFakeTimers();
    useAppStore.setState({ authState: "authenticated", attention: [] });
  });

  it("is tried again by itself until it answers", async () => {
    let fail = 2;
    const fetch = vi.fn(async (_url: string) => {
      if (fail-- > 0) throw new TypeError("Failed to fetch");
      return json({ items: [{ id: "q1", session: "pv~s1", kind: "question" }] });
    });
    vi.stubGlobal("fetch", fetch);
    await useAppStore.getState().refreshAttention();
    expect(attentionCalls(fetch)).toBe(1);
    await vi.advanceTimersByTimeAsync(ATTENTION_RETRY_MS[0] - 1);
    expect(attentionCalls(fetch)).toBe(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(attentionCalls(fetch)).toBe(2);
    await vi.advanceTimersByTimeAsync(ATTENTION_RETRY_MS[1]);
    expect(attentionCalls(fetch)).toBe(3);
    expect(useAppStore.getState().attention).toEqual([{ id: "q1", session: "pv~s1", kind: "question" }]);
    // It answered: nothing is planned any more, and the next failure starts with the short wait.
    await vi.advanceTimersByTimeAsync(60_000);
    expect(attentionCalls(fetch)).toBe(3);
    fail = 1;
    await useAppStore.getState().refreshAttention();
    await vi.advanceTimersByTimeAsync(ATTENTION_RETRY_MS[0]);
    expect(attentionCalls(fetch)).toBe(5);
  });

  it("gives up after the last wait, until something asks again", async () => {
    const fetch = vi.fn(async (_url: string) => { throw new TypeError("Failed to fetch"); });
    vi.stubGlobal("fetch", fetch);
    await useAppStore.getState().refreshAttention();
    await vi.advanceTimersByTimeAsync(ATTENTION_RETRY_MS.reduce((a, b) => a + b, 0) + 120_000);
    expect(attentionCalls(fetch)).toBe(1 + ATTENTION_RETRY_MS.length);
  });

  it("is not tried again after sign-out, nor when the answer was a 401", async () => {
    const fetch = vi.fn(async (url: string) => (url === "/api/state" ? json({ generation: "g" }) : new Response("Provider 오류", { status: 401 })));
    vi.stubGlobal("fetch", fetch);
    await useAppStore.getState().refreshAttention();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(attentionCalls(fetch)).toBe(1);

    const down = vi.fn(async (_url: string) => { throw new TypeError("Failed to fetch"); });
    vi.stubGlobal("fetch", down);
    await useAppStore.getState().refreshAttention();
    useAppStore.setState({ authState: "unauthenticated" });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(attentionCalls(down)).toBe(1);
  });
});
