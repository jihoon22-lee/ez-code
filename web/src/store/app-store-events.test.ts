// The live stream's events as the store handles them, over a stand-in
// EventSource (the web suite has no DOM): the global `mcp` event, debounced
// by an open extension list, and the retry and compaction a session row
// carries while the Native reports them.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { watchMcpChanges } from "../lib/extensions-api";
import type { McpChangedEvent, Session } from "../lib/types";
import { daemonNow, daemonTimeIs } from "../lib/daemon-clock";
import { connectEventStream, disconnectEventStream, streamBus, useAppStore } from "./app-store";
import { progressOf, progressReplaced } from "./progress";

class FakeEventSource {
  static readonly OPEN = 1;
  static last: FakeEventSource | null = null;
  readonly url: string;
  readyState = 0;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  private listeners = new Map<string, ((ev: { data: string }) => void)[]>();
  constructor(url: string) {
    this.url = url;
    FakeEventSource.last = this;
  }
  addEventListener(name: string, fn: (ev: { data: string }) => void) {
    this.listeners.set(name, [...(this.listeners.get(name) ?? []), fn]);
  }
  close() {
    this.readyState = 2;
  }
  /** Delivers one frame: an object is sent as JSON, a string as it is. */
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

beforeEach(() => {
  FakeEventSource.last = null;
  vi.stubGlobal("EventSource", FakeEventSource);
});

afterEach(() => {
  disconnectEventStream();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("has the conversation read again when a call in it was allowed without a question", () => {
  const read = vi.fn();
  const stop = streamBus.onDetail(read);
  const es = open();
  es.emit("auto-answer", { session: "pv~s1", message: "m", call: "c", reason: "access" });
  es.emit("auto-answer", "cut short");
  stop();
  expect(read.mock.calls).toEqual([[{ key: "pv~s1" }]]);
});

describe("the progress of the work", () => {
  afterEach(() => {
    progressReplaced({});
    daemonTimeIs(0, 0);
  });

  it("comes with the snapshot, with the Daemon's time, and then by itself", () => {
    const es = open();
    const state = { generation: "g", projects: [], providers: [{ id: "pv" }], sessions: [] };
    es.emit("snapshot", { ...state, now: Date.now() + 60_000, progress: { "pv~s1": { state: "working", calls: 1 } } });
    expect(progressOf("pv~s1").calls).toBe(1);
    expect(Math.round((daemonNow() - Date.now()) / 1000)).toBe(60);
    es.emit("progress", { key: "pv~s1", summary: { state: "reply", ask: { kind: "question" } } });
    expect(progressOf("pv~s1").state).toBe("reply");
    // A state that says nothing of it (its frame was cut short) clears nothing.
    es.emit("snapshot", state);
    expect(progressOf("pv~s1").state).toBe("reply");
  });

  it("is read again when a frame cannot be", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const fetched = vi.fn(async () => new Response("{}", { status: 200, headers: { "content-type": "application/json" } }));
    vi.stubGlobal("fetch", fetched);
    const es = open();
    es.emit("progress", { key: "pv~s1" });
    await vi.waitFor(() => expect(fetched).toHaveBeenCalledTimes(1));
    // One read serves a burst; this frame comes after that read.
    await new Promise((resolve) => setTimeout(resolve));
    es.emit("progress", "not json");
    await vi.waitFor(() => expect(fetched).toHaveBeenCalledTimes(2));
    vi.mocked(console.error).mockRestore();
  });

  it("names the session whose waiting prompts changed", () => {
    const es = open();
    const told: string[] = [];
    const stop = streamBus.onQueue((session) => told.push(session));
    es.emit("queue", { session: "pv~s1", count: 2 });
    es.emit("queue", { count: 2 });
    es.emit("queue", null);
    stop();
    es.emit("queue", { session: "pv~s1", count: 0 });
    expect(told).toEqual(["pv~s1"]);
  });
});

describe("the mcp event", () => {
  it("reaches the listeners with its Provider and server; a malformed frame does not", () => {
    const es = open();
    const seen: McpChangedEvent[] = [];
    const stop = streamBus.onMcp((e) => seen.push(e));
    es.emit("mcp", { provider: "pv", server: "probe" });
    es.emit("mcp", "not json");
    es.emit("mcp", null);
    es.emit("mcp", { server: "probe" });
    es.emit("mcp", { provider: "pv2" });
    stop();
    es.emit("mcp", { provider: "pv", server: "after" });
    expect(seen).toEqual([
      { provider: "pv", server: "probe" },
      { provider: "pv2", server: "" },
    ]);
  });

  it("makes an open extension list of that Provider read again once, 300 ms after a burst", () => {
    vi.useFakeTimers();
    const es = open();
    const refresh = vi.fn();
    const stop = watchMcpChanges("pv", refresh);

    // A server that starts reports its status and its resources.
    es.emit("mcp", { provider: "pv", server: "probe" });
    vi.advanceTimersByTime(200);
    es.emit("mcp", { provider: "other", server: "probe" });
    es.emit("mcp", { provider: "pv", server: "probe" });
    vi.advanceTimersByTime(299);
    expect(refresh).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(refresh).toHaveBeenCalledTimes(1);

    // Another Provider's change is not this list's.
    es.emit("mcp", { provider: "other", server: "probe" });
    vi.advanceTimersByTime(1000);
    expect(refresh).toHaveBeenCalledTimes(1);

    // Closing the list drops a pending read and stops listening.
    es.emit("mcp", { provider: "pv", server: "probe" });
    stop();
    vi.advanceTimersByTime(1000);
    es.emit("mcp", { provider: "pv", server: "probe" });
    vi.advanceTimersByTime(1000);
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(vi.getTimerCount()).toBe(0);
  });
});

describe("a session row's retry and compaction", () => {
  const base: Session = {
    key: "pv~s1",
    native: "s1",
    provider: "pv",
    project: "p1",
    workspace: "ws1",
    title: "작업",
    agent: "",
    status: "running",
    updated: 10,
    attention: { known: true, permissions: 0, questions: 0 },
  };
  const row = () => useAppStore.getState().sessionsByKey["pv~s1"];

  it("follow the session events, and go when a row no longer has them", () => {
    useAppStore.setState({ sessions: [], sessionsByKey: {} });
    const es = open();
    const retry = { attempt: 2, at: 1_800_000_002_024, status: 429, kind: "provider.rate-limit", message: "Probe rate limited" };
    es.emit("session", { ...base, status: "retry", retry });
    expect(row().retry).toEqual(retry);
    expect(row().compaction).toBeUndefined();

    // The attempt started: the Daemon leaves the field out (omitzero).
    es.emit("session", { ...base, updated: 11 });
    expect(row().retry).toBeUndefined();

    es.emit("session", { ...base, updated: 12, compaction: { state: "running", reason: "manual", started: 5 } });
    expect(row().compaction).toEqual({ state: "running", reason: "manual", started: 5 });
    es.emit("session", { ...base, status: "idle", updated: 13, compaction: { state: "ended", reason: "manual", started: 5, ended: 9 } });
    expect(row().compaction).toEqual({ state: "ended", reason: "manual", started: 5, ended: 9 });

    // The next run started.
    es.emit("session", { ...base, updated: 14 });
    expect(row().compaction).toBeUndefined();
    expect(useAppStore.getState().sessions[0]).toBe(row());
  });

  it("come with the snapshot too", () => {
    // A snapshot also reads the attention list.
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ items: [] }), { status: 200, headers: { "content-type": "application/json" } })));
    const es = open();
    es.emit("snapshot", {
      generation: "g",
      projects: [],
      providers: [],
      sessions: [{ ...base, compaction: { state: "failed", reason: "manual", message: "Compaction summary did not match the required template" } }],
    });
    expect(row().compaction).toEqual({ state: "failed", reason: "manual", message: "Compaction summary did not match the required template" });
  });
});
