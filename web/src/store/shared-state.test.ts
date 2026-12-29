// The sync of pins and drafts as the page runs it: the UI store's own
// actions on one side, a stand-in Daemon behind fetch and a stand-in stream
// on the other (the web suite has no DOM).
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { DRAFT_UPLOAD_MS } from "../lib/shared-sync-engine";
import { connectEventStream, disconnectEventStream, useAppStore } from "./app-store";
import { missingDraftParts, resolveDraftParts } from "./draft-references";
import { forgetComposerMemory, writeMemory } from "./composer-memory";
import { sessionRemoved } from "./session-lifecycle";
import { putBackUnfollowedQueueText } from "./composer-send";
import { SHARED_STATE_FEATURE, sharedSync, startSharedState } from "./shared-state";
import { useUI } from "./ui-store";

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
    const frame = { data: JSON.stringify(data) };
    for (const fn of this.listeners.get(name) ?? []) fn(frame);
  }
}

const SESSIONS = ["pv~a", "pv~b"];
const row = (key: string) => ({ key, provider: "pv", native: key.slice(3), project: "p1", workspace: "ws1", title: key, status: "idle", updated: 1 });

/** The Daemon's rows and every request the page made, in order. */
let daemon: { revision: number; drafts: Map<string, { text: string; revision: number; hasReferences?: boolean }>; pins: Map<string, { pinned: boolean; revision: number }>; requests: string[] };

function answer(url: string, init?: RequestInit): Response {
  const method = init?.method ?? "GET";
  daemon.requests.push(`${method} ${url}`);
  const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
  if (method === "GET" && url === "/api/shared") {
    return json({
      drafts: [...daemon.drafts].map(([session, value]) => ({ session, ...value })),
      pins: [...daemon.pins].map(([session, value]) => ({ session, ...value })),
    });
  }
  const write = /^\/api\/sessions\/([^/]+)\/(draft|pin)$/.exec(url);
  if (method === "PUT" && write) {
    const session = decodeURIComponent(write[1]);
    const body = JSON.parse(String(init?.body)) as { text?: string; hasReferences?: boolean; pinned?: boolean; ifAbsent?: boolean };
    const rows: Map<string, { revision: number }> = write[2] === "draft" ? daemon.drafts : daemon.pins;
    const held = rows.get(session);
    if (body.ifAbsent && held) return json({ revision: held.revision, taken: false });
    const revision = ++daemon.revision;
    if (write[2] === "draft") daemon.drafts.set(session, { text: body.text ?? "", revision, ...(body.hasReferences && { hasReferences: true }) });
    else daemon.pins.set(session, { pinned: Boolean(body.pinned), revision });
    return json({ revision, taken: true });
  }
  return new Response("not found", { status: 404 });
}

const writes = () => daemon.requests.filter((r) => r.startsWith("PUT "));
const settle = async (ms = 0) => {
  await vi.advanceTimersByTimeAsync(ms);
  await vi.advanceTimersByTimeAsync(0);
};

function stream(): FakeEventSource {
  connectEventStream(SESSIONS);
  const es = FakeEventSource.last;
  if (!es) throw new Error("no stream was opened");
  return es;
}

beforeAll(() => startSharedState());

beforeEach(() => {
  vi.useFakeTimers();
  daemon = { revision: 100, drafts: new Map(), pins: new Map(), requests: [] };
  FakeEventSource.last = null;
  vi.stubGlobal("EventSource", FakeEventSource);
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => answer(url, init)));
  useUI.setState({ drafts: {}, pinnedSessions: {} });
  useAppStore.setState({
    authState: "authenticated",
    features: [SHARED_STATE_FEATURE],
    sessions: SESSIONS.map(row) as never,
    sessionsByKey: Object.fromEntries(SESSIONS.map((key) => [key, row(key)])) as never,
  });
});

afterEach(async () => {
  await settle(60_000);
  disconnectEventStream();
  for (const key of [...SESSIONS, "pv~gone"]) {
    sharedSync.forget(key);
    forgetComposerMemory(key);
  }
  useAppStore.setState({ features: [], sessions: [], sessionsByKey: {} });
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("what the user does on this page", () => {
  it("a draft is sent once the typing pauses, and its clearing when the prompt is sent", async () => {
    await settle();
    daemon.requests.length = 0;
    useUI.getState().setDraft("pv~a", "테");
    useUI.getState().setDraft("pv~a", "테스트를 실행해 줘");
    await settle(DRAFT_UPLOAD_MS - 1);
    expect(writes()).toEqual([]);
    await settle(1);
    expect(writes()).toEqual(["PUT /api/sessions/pv~a/draft"]);
    expect(daemon.drafts.get("pv~a")?.text).toBe("테스트를 실행해 줘");
    useUI.getState().clearDraft("pv~a");
    await settle(DRAFT_UPLOAD_MS);
    expect(daemon.drafts.get("pv~a")?.text).toBe("");
  });

  it("a pin is sent at once", async () => {
    await settle();
    useUI.getState().togglePinSession("pv~b");
    await settle();
    expect(daemon.pins.get("pv~b")?.pinned).toBe(true);
    useUI.getState().togglePinSession("pv~b");
    await settle();
    expect(daemon.pins.get("pv~b")?.pinned).toBe(false);
  });

  it("the new-session draft of a Project stays on this page", async () => {
    await settle();
    daemon.requests.length = 0;
    useUI.getState().setDraft("new-session:p1", "새 세션에 쓸 글");
    await settle(DRAFT_UPLOAD_MS * 2);
    expect(daemon.requests).toEqual([]);
  });

  it("nothing is asked of a Daemon that does not share, and the edit goes out once one does", async () => {
    useAppStore.setState({ features: [] });
    await settle();
    daemon.requests.length = 0;
    useUI.getState().setDraft("pv~a", "이전 Daemon에서 쓴 글");
    useUI.getState().togglePinSession("pv~a");
    await settle(DRAFT_UPLOAD_MS * 4);
    expect(daemon.requests).toEqual([]);
    expect(useUI.getState().drafts["pv~a"]).toBe("이전 Daemon에서 쓴 글");
    // The Daemon was updated: the next state names the feature.
    useAppStore.setState({ features: [SHARED_STATE_FEATURE] });
    await settle(10_000);
    expect(daemon.drafts.get("pv~a")?.text).toBe("이전 Daemon에서 쓴 글");
    expect(daemon.pins.get("pv~a")?.pinned).toBe(true);
  });

  it("the text of a failed prompt put back into the composer is not handed to another device", async () => {
    await settle();
    useUI.getState().setDraft("pv~a", "보낸 요청");
    await settle(DRAFT_UPLOAD_MS);
    expect(daemon.drafts.get("pv~a")?.text).toBe("보낸 요청");
    // Sent, failed, and restored under its request ID.
    useUI.getState().clearDraft("pv~a");
    writeMemory("pv~a", { restored: { key: "pending-1", draft: "보낸 요청", attachments: [], references: [] } });
    useUI.getState().setDraft("pv~a", "보낸 요청");
    await settle(DRAFT_UPLOAD_MS);
    expect(daemon.drafts.get("pv~a")?.text).toBe("");
    expect(useUI.getState().drafts["pv~a"]).toBe("보낸 요청");
  });
});

describe("text put back after a queue add that could not be followed", () => {
  it("is not handed to another device until it is changed", async () => {
    await settle();
    useUI.getState().setDraft("pv~a", "대기열에 넣을 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(daemon.drafts.get("pv~a")?.text).toBe("대기열에 넣을 글");
    // Queued while the session ran, the answer lost, and too many such adds
    // kept already: the text goes back into the composer (Composer.tsx).
    useUI.getState().clearDraft("pv~a");
    putBackUnfollowedQueueText("pv~a", "대기열에 넣을 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(useUI.getState().drafts["pv~a"]).toBe("대기열에 넣을 글");
    expect(daemon.drafts.get("pv~a")?.text).toBe("");
    // Changed, it is the user's draft again, shared like any other.
    useUI.getState().setDraft("pv~a", "대기열에 넣을 글을 고침");
    await settle(DRAFT_UPLOAD_MS);
    expect(daemon.drafts.get("pv~a")?.text).toBe("대기열에 넣을 글을 고침");
    // The mark went with the change: the same text typed again is shared too.
    useUI.getState().setDraft("pv~a", "대기열에 넣을 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(daemon.drafts.get("pv~a")?.text).toBe("대기열에 넣을 글");
  });

  it("is held back until it is sent, and a sent draft is shared as cleared", async () => {
    await settle();
    putBackUnfollowedQueueText("pv~b", "다시 보낼 글");
    await settle(DRAFT_UPLOAD_MS * 2);
    expect(daemon.drafts.get("pv~b")?.text ?? "").toBe("");
    useUI.getState().clearDraft("pv~b");
    useUI.getState().setDraft("pv~b", "다시 보낼 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(daemon.drafts.get("pv~b")?.text).toBe("다시 보낼 글");
  });

  it("is not put over what the user typed meanwhile", () => {
    useUI.getState().setDraft("pv~b", "새로 쓰는 글");
    putBackUnfollowedQueueText("pv~b", "다시 보낼 글");
    expect(useUI.getState().drafts["pv~b"]).toBe("새로 쓰는 글");
  });
});

describe("what changed on another device", () => {
  it("is read when the stream says so, shown, and not sent back", async () => {
    const es = stream();
    await settle();
    daemon.drafts.set("pv~a", { text: "폰에서 쓴 글", revision: ++daemon.revision });
    daemon.pins.set("pv~b", { pinned: true, revision: ++daemon.revision });
    daemon.requests.length = 0;
    es.emit("shared", { kind: "draft", session: "pv~a", revision: daemon.revision });
    await settle(10_000);
    expect(useUI.getState().drafts).toEqual({ "pv~a": "폰에서 쓴 글" });
    expect(useUI.getState().pinnedSessions).toEqual({ "pv~b": true });
    expect(daemon.requests).toEqual(["GET /api/shared"]);

    // Sent from the phone: the composer here is emptied.
    daemon.drafts.set("pv~a", { text: "", revision: ++daemon.revision });
    daemon.pins.set("pv~b", { pinned: false, revision: ++daemon.revision });
    es.emit("shared", { kind: "draft", session: "pv~a", revision: daemon.revision });
    await settle(10_000);
    expect(useUI.getState().drafts).toEqual({});
    expect(useUI.getState().pinnedSessions).toEqual({});
    expect(writes()).toEqual([]);
  });

  it("is read again when the stream tells the page it missed something", async () => {
    const es = stream();
    await settle();
    daemon.drafts.set("pv~a", { text: "끊긴 동안 폰에서 쓴 글", revision: ++daemon.revision });
    es.emit("resync", null);
    await settle(10_000);
    expect(useUI.getState().drafts).toEqual({ "pv~a": "끊긴 동안 폰에서 쓴 글" });
  });
});

describe("what is not an edit", () => {
  it("pins dropped because their sessions left the list are not unpinned on the Daemon", async () => {
    await settle();
    useUI.getState().togglePinSession("pv~a");
    useUI.getState().togglePinSession("pv~b");
    await settle();
    daemon.requests.length = 0;
    // pv~b is no longer listed (its Project was unregistered).
    useAppStore.setState({ sessions: [row("pv~a")] as never, sessionsByKey: { "pv~a": row("pv~a") } as never, providers: [{ id: "pv" }] as never });
    useUI.getState().pruneSessions(["pv~a"]);
    await settle(10_000);
    expect(useUI.getState().pinnedSessions).toEqual({ "pv~a": true });
    expect(writes()).toEqual([]);
    expect(daemon.pins.get("pv~b")?.pinned).toBe(true);
  });

  it("a session the Daemon reports removed is forgotten", async () => {
    await settle();
    useUI.getState().togglePinSession("pv~a");
    await settle();
    expect(sharedSync.sessions()).toContain("pv~a");
    sessionRemoved("pv~a");
    expect(sharedSync.sessions()).not.toContain("pv~a");
  });
});

describe("the first time this browser meets the Daemon's copy", () => {
  it("keeps every draft it held and takes every draft it did not have, however many", async () => {
    const mine = Array.from({ length: 150 }, (_, i) => `pv~mine${i}`);
    const theirs = Array.from({ length: 120 }, (_, i) => `pv~theirs${i}`);
    const all = [...mine, ...theirs];
    useAppStore.setState({
      features: [],
      sessions: all.map(row) as never,
      sessionsByKey: Object.fromEntries(all.map((key) => [key, row(key)])) as never,
    });
    await settle();
    useUI.setState({ drafts: Object.fromEntries(mine.map((key) => [key, `이 브라우저의 글 ${key}`])) });
    for (const key of theirs) daemon.drafts.set(key, { text: `다른 기기의 글 ${key}`, revision: ++daemon.revision });
    useAppStore.setState({ features: [SHARED_STATE_FEATURE] });
    await settle(10_000);
    const held = useUI.getState().drafts;
    expect(Object.keys(held).length).toBe(all.length);
    for (const key of mine) expect(held[key]).toBe(`이 브라우저의 글 ${key}`);
    for (const key of theirs) expect(held[key]).toBe(`다른 기기의 글 ${key}`);
    // Every draft is on the Daemon as text; none arrived there as "cleared".
    expect(daemon.drafts.size).toBe(all.length);
    expect([...daemon.drafts.values()].filter((d) => d.text === "")).toEqual([]);
    for (const key of all) sharedSync.forget(key);
  });
});


it("synchronizes a marker when only attachments change and clears it after explicit exclusion", async () => {
  const key = "pv~a";
  await settle();
  useUI.getState().setDraft(key, "검토 부탁드립니다");
  await settle(DRAFT_UPLOAD_MS + 10);
  writeMemory(key, { references: [{ kind: "file", value: "not-shared.txt", workspace: "elsewhere" }] });
  await settle(DRAFT_UPLOAD_MS + 10);
  expect(daemon.drafts.get(key)).toMatchObject({ text: "검토 부탁드립니다", hasReferences: true });
  expect(JSON.stringify(daemon.drafts.get(key))).not.toContain("not-shared");
  expect(missingDraftParts(key)).toBe(false);
  // Another browser, same text and a newer revision carrying only the bit.
  forgetComposerMemory(key);
  daemon.drafts.set(key, { text: "검토 부탁드립니다", hasReferences: true, revision: ++daemon.revision });
  await sharedSync.sync();
  expect(missingDraftParts(key)).toBe(true);
  expect(useUI.getState().drafts[key]).toBe("검토 부탁드립니다");
  resolveDraftParts(key, false);
  await settle(DRAFT_UPLOAD_MS + 10);
  expect(daemon.drafts.get(key)?.hasReferences).toBeUndefined();
});

it("does not confuse an attachment-only draft with a cleared one", async () => {
  await settle();
  const key = "pv~b";
  writeMemory(key, { attachments: [{ name: "private.txt", data: "private", id: "a", mime: "text/plain" }] });
  await settle(DRAFT_UPLOAD_MS + 5);
  expect(daemon.drafts.get(key)).toMatchObject({ text: "", hasReferences: true });
  writeMemory(key, { attachments: [] });
  await settle(DRAFT_UPLOAD_MS + 5);
  expect(daemon.drafts.get(key)?.hasReferences).toBeUndefined();
});
