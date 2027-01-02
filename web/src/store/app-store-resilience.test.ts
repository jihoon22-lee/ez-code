// What the store does when something on the way to it goes wrong: a listener
// of the stream throws, a frame cannot be read, a read of the attention list
// fails. Over a stand-in EventSource and fetch (the web suite has no DOM).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Provider } from "../lib/types";
import { forgetRemovedSessions, wasSessionRemoved } from "./removed-sessions";
import { sessionScope } from "./session-storage";
import { READ_RETRY_MS as ATTENTION_RETRY_MS } from "../lib/retrying-read";
import { connectEventStream, disconnectEventStream, reconnectEventStreamNow, requestStreamSnapshot, streamBus, useAppStore } from "./app-store";

class FakeEventSource {
  static readonly CONNECTING = 0;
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
  emit(name: string, data: unknown, lastEventId = "") {
    const frame = { lastEventId, data: typeof data === "string" ? data : JSON.stringify(data) };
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
/** Until what was answered has been taken in, however many steps that has. */
const settle = () => new Promise((resolve) => setTimeout(resolve));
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

describe("changing watched sessions while a request is in flight", () => {
  const a = "pv~s1", b = "pv~s2", c = "pv~s3";
  const params = (es: FakeEventSource) => new URL(es.url, "http://localhost").searchParams;
  const ready = (es: FakeEventSource) => {
    es.readyState = FakeEventSource.OPEN;
    es.onopen?.();
    return es;
  };
  function holdUpdates() {
    vi.useFakeTimers();
    vi.stubGlobal("window", globalThis);
    const updates: { sessions: string[]; clientId: string; signal: AbortSignal; finish: (code?: number) => Promise<void> }[] = [];
    vi.stubGlobal("fetch", vi.fn((url: string, init: RequestInit) => {
      if (url !== "/api/events/subscription") return Promise.resolve(json({}));
      return new Promise<Response>((resolve) => {
        const data = JSON.parse(String(init.body)) as { sessions: string[]; clientId: string };
        updates.push({ ...data, signal: init.signal!, finish: async (status = 204) => {
          resolve(new Response(null, { status }));
          await vi.advanceTimersByTimeAsync(0);
        } });
      });
    }));
    return updates;
  }

  it("keeps B after B → C → B and never submits the stale C", async () => {
    const updates = holdUpdates();
    const first = ready(open());
    for (const key of [b, c, b]) connectEventStream([key]);
    expect(updates.map(u => u.sessions)).toEqual([[b]]);
    await updates[0].finish();
    expect(updates.map(u => u.sessions)).toEqual([[b]]);
    expect(FakeEventSource.last).toBe(first);
  });

  it("coalesces both panes, including selections made before the initial open", async () => {
    const updates = holdUpdates();
    const first = open();
    connectEventStream([b]);
    connectEventStream([c, c, "", b, a]);
    expect(updates).toHaveLength(0);
    ready(first);
    expect(updates.map(u => u.sessions)).toEqual([[c, b]]);
    connectEventStream([a, b]);
    connectEventStream([]);
    await updates[0].finish();
    expect(updates.map(u => u.sessions)).toEqual([[c, b], []]);
    expect(updates[1].clientId).toBe(params(first).get("clientId"));
    await updates[1].finish();
  });

  it.each([204, 503])("does not lose a pane change during a text recovery (%d)", async (code) => {
    const updates = holdUpdates();
    ready(open());
    expect(requestStreamSnapshot()).toBe(true);
    expect(requestStreamSnapshot()).toBe(false);
    connectEventStream([b, c]);
    await updates[0].finish(code);
    expect(updates.map(u => u.sessions)).toEqual([[a], [b, c]]);
    await updates[1].finish();
  });

  it("reopens only the latest selection if the previous change fails", async () => {
    const updates = holdUpdates();
    const first = ready(open());
    connectEventStream([b]);
    connectEventStream([c]);
    await updates[0].finish(404);
    const replacement = FakeEventSource.last!;
    expect(replacement).not.toBe(first);
    expect(params(replacement).getAll("session")).toEqual([c]);
    expect(params(replacement).get("clientId")).not.toBe(params(first).get("clientId"));
    expect(updates).toHaveLength(1);
  });

  it("does not leave a newer pane behind a hung subscription change", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("fetch", (_: string, init: RequestInit) => new Promise((_, reject) => {
      init.signal!.addEventListener("abort", () => reject(new DOMException("closed", "AbortError")), { once: true });
    }));
    const first = ready(open());
    connectEventStream([b]);
    connectEventStream([c]);
    await vi.advanceTimersByTimeAsync(9_999);
    expect(FakeEventSource.last).toBe(first);
    await vi.advanceTimersByTimeAsync(1);
    expect(params(FakeEventSource.last!).getAll("session")).toEqual([c]);
  });

  it("retains the latest selection through a transport failure and ignores late replies", async () => {
    const updates = holdUpdates();
    const first = ready(open());
    connectEventStream([b]);
    connectEventStream([a, c]);
    first.onerror?.();
    expect(updates[0].signal.aborted).toBe(true);
    reconnectEventStreamNow();
    await vi.advanceTimersByTimeAsync(0);
    const replacement = ready(FakeEventSource.last!);
    expect(params(replacement).getAll("session")).toEqual([a, c]);
    connectEventStream([c]);
    await updates[0].finish(503);
    expect(FakeEventSource.last).toBe(replacement);
    expect(updates.map(u => u.sessions)).toEqual([[b], [c]]);
    await updates[1].finish();
  });
});

describe("a store switch while the stream catches up with REST", () => {
  const key = "pv~reused";
  const second = "a".repeat(64);
  const snap = (revision: number, storageScope = "") => ({
    epoch: "instance", revision, projects: [], providers: [{ id: "pv", storageScope }],
    sessions: [{ ...row(key), storageScope, title: storageScope ? "second" : "first" }],
  });

  afterEach(() => {
    forgetRemovedSessions([key]);
    useAppStore.getState().applySnapshot({ generation: "next", projects: [], providers: [{ id: "pv" } as Provider], sessions: [] });
  });

  it("ignores a prior store's remove, session and providers frames already overtaken by REST", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => json(url === "/api/state" ? snap(20, second) : {})));
    const es = open();
    es.emit("snapshot", snap(10), "instance:10");
    await useAppStore.getState().refreshState();
    expect(useAppStore.getState().sessionsByKey[key]?.title).toBe("second");
    es.emit("remove", JSON.stringify(key), "instance:11");
    expect(wasSessionRemoved(key)).toBe(false);
    expect(useAppStore.getState().sessionsByKey[key]?.title).toBe("second");
    es.emit("session", snap(12).sessions[0], "instance:12");
    es.emit("providers", snap(13).providers, "instance:13");
    es.emit("snapshot", snap(14), "instance:14");
    expect(sessionScope(key)).toBe(second);
    expect(useAppStore.getState().sessionsByKey[key]?.title).toBe("second");
    es.emit("remove", JSON.stringify(key), "instance:21");
    expect(wasSessionRemoved(key)).toBe(true);
    expect(useAppStore.getState().sessionsByKey[key]).toBeUndefined();
  });

  it("still handles removes for other providers and resets the switch revision on restart", async () => {
    const other = "other~session";
    const after = { ...snap(25, second), providers: [...snap(25, second).providers, { id: "other" }] };
    vi.stubGlobal("fetch", vi.fn(async (url: string) => json(url === "/api/state" ? after : {})));
    const es = open();
    es.emit("snapshot", { ...snap(10), providers: [...snap(10).providers, { id: "other" }] }, "instance:10");
    await useAppStore.getState().refreshState();
    es.emit("remove", JSON.stringify(other), "instance:11");
    expect(wasSessionRemoved(other)).toBe(true);
    forgetRemovedSessions([other]);
    es.emit("snapshot", { ...snap(1, second), epoch: "restart" }, "restart:1");
    es.emit("remove", JSON.stringify(key), "restart:2");
    expect(wasSessionRemoved(key)).toBe(true);
  });

  it("detaches the old row when providers change and won't restore it from a late state read", async () => {
    let finish: (v: Response) => void = () => { throw new Error("no read"); };
    vi.stubGlobal("fetch", vi.fn((url: string) => url === "/api/state"
      ? new Promise<Response>((resolve) => { finish = resolve; }) : Promise.resolve(json({}))));
    const es = open();
    es.emit("snapshot", snap(10), "instance:10");
    const pending = useAppStore.getState().refreshState();
    es.emit("providers", snap(15, second).providers, "instance:15");
    expect(useAppStore.getState().sessionsByKey[key]).toBeUndefined();
    expect(wasSessionRemoved(key)).toBe(false);
    finish(json(snap(12)));
    await pending;
    expect(sessionScope(key)).toBe(second);
    expect(useAppStore.getState().sessions).toEqual([]);
    es.emit("session", snap(17, second).sessions[0], "instance:17");
    expect(useAppStore.getState().sessionsByKey[key]?.title).toBe("second");
  });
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
      return json({ items: [{ id: "q1", session: "pv~s1", kind: "form" }] });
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
    expect(useAppStore.getState().attention).toEqual([{ id: "q1", session: "pv~s1", kind: "form" }]);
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
