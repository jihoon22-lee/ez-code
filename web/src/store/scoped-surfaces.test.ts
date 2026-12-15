// The panel actions over a stubbed fetch: what goes out, under which request
// ID, and that a refusal reads the Project's panels again.
import { afterEach, describe, expect, it, vi } from "vitest";
import { panel } from "../lib/scoped-surfaces-fixture";
import { connectEventStream, disconnectEventStream, useAppStore } from "./app-store";
import {
  panelQueryKey,
  pendingPressID,
  pressSurfaceAction,
  projectPanels,
  removeScopedSurface,
  sendSurfaceAnswer,
  statusSurface,
  watchProjectPanels,
} from "./scoped-surfaces";

type Sent = { url: string; method?: string; body?: { action?: string; version?: string; request?: string } };

function stub(reply: (sent: Sent) => Response) {
  const sent: Sent[] = [];
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    const call: Sent = { url, method: init?.method, body: init?.body ? JSON.parse(String(init.body)) : undefined };
    sent.push(call);
    return reply(call);
  });
  return sent;
}
const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "content-type": "application/json" } });
const refusal = (message: string, status: number) => new Response(message, { status, headers: { "content-type": "text/plain" } });
const settle = () => new Promise((resolve) => setTimeout(resolve, 250));

afterEach(() => vi.unstubAllGlobals());

describe("panel reads", () => {
  it("ask nothing of a Daemon without scoped surfaces", () => {
    expect(panelQueryKey("p1", "w1", false)).toBe("");
    expect(panelQueryKey(undefined, "w1", true)).toBe("");
    expect(panelQueryKey("p1", "w1", true)).toBe("p1\nw1");
    expect(projectPanels.get("")).toMatchObject({ data: undefined, loading: false });
  });
});

describe("a panel's button", () => {
  it("goes out against the version shown under one request ID, kept for another press after no answer", async () => {
    const p = panel();
    let reachable = false;
    const sent = stub(() => {
      if (!reachable) throw new TypeError("offline");
      return json({ session: "oc~ses_a", id: "x" });
    });
    expect(await pressSurfaceAction(p, p.actions[0])).toMatchObject({ ok: false, status: 0 });
    expect(pendingPressID(p, p.actions[0])).toMatch(/^[0-9a-f]{32}$/);
    reachable = true;
    expect(await pressSurfaceAction(p, p.actions[0])).toEqual({ ok: true, session: "oc~ses_a" });
    expect(sent.map((s) => [s.url, s.method])).toEqual([
      ["/api/surfaces/surface-1/action", "POST"],
      ["/api/surfaces/surface-1/action", "POST"],
    ]);
    expect(sent[0].body).toEqual({ action: "rerun", version: "v2", request: sent[0].body?.request });
    expect(sent[1].body?.request).toBe(sent[0].body?.request);
    // Answered, the next press is a new one.
    expect(pendingPressID(p, p.actions[0])).toBeUndefined();
    await pressSurfaceAction(p, p.actions[0]);
    expect(sent[2].body?.request).toMatch(/^[0-9a-f]{32}$/);
    expect(sent[2].body?.request).not.toBe(sent[0].body?.request);
  });

  it("is refused for a newer revision or a writer that is gone, says why, and the panels are read again", async () => {
    for (const [status, message] of [
      [409, "화면이 새로 바뀌었습니다. 다시 확인하세요."],
      [410, "이 화면을 쓴 세션이 없어 동작을 보낼 수 없습니다."],
    ] as const) {
      const p = panel({ project: `p-${status}` });
      const sent = stub((s) => (s.url.startsWith("/api/projects/") ? json({ surfaces: [] }) : refusal(message, status)));
      const off = watchProjectPanels(panelQueryKey(p.project, "w1", true), () => {});
      await settle();
      const reads = () => sent.filter((s) => s.url.startsWith("/api/projects/")).length;
      expect(reads()).toBe(1);
      expect(await pressSurfaceAction(p, p.actions[0])).toEqual({ ok: false, status, message });
      expect(pendingPressID(p, p.actions[0])).toBeUndefined();
      await settle();
      expect(reads()).toBe(2);
      off();
    }
  });
});

describe("a form's answer", () => {
  it("goes to the panel's route from the tools tab and the session's from the timeline, against the version shown", async () => {
    const sent = stub(() => new Response(null, { status: 204 }));
    const entry = { id: "surface-1", session: "oc~ses_a", version: "v7" };
    await sendSurfaceAnswer(entry, "panel", { choice: "ship" });
    await sendSurfaceAnswer(entry, "session", { choice: "ship" });
    expect(sent.map((s) => [s.url, s.method])).toEqual([
      ["/api/surfaces/surface-1/answer", "POST"],
      ["/api/sessions/oc~ses_a/surfaces/surface-1/answer", "POST"],
    ]);
    expect(sent[0].body).toEqual({ action: "submit", version: "v7", values: { choice: "ship" } });
  });
});

describe("removing a slot", () => {
  it("names the version the user saw", async () => {
    const sent = stub(() => new Response(null, { status: 204 }));
    expect(await removeScopedSurface(panel())).toEqual({ ok: true });
    expect(sent).toEqual([{ url: "/api/surfaces/surface-1?version=v2", method: "DELETE", body: undefined }]);
  });

  it("is refused when the slot was written again", async () => {
    stub(() => refusal("화면이 새로 바뀌었습니다. 다시 확인하세요.", 409));
    expect(await removeScopedSurface(panel())).toEqual({ ok: false, status: 409, message: "화면이 새로 바뀌었습니다. 다시 확인하세요." });
  });
});

class FakeEventSource {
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
    for (const fn of this.listeners.get(name) ?? []) fn({ data: JSON.stringify(data) });
  }
}

describe("what the stream says", () => {
  it("reads the panels of the Project it names again, and no other Project's", async () => {
    vi.useFakeTimers();
    try {
      vi.stubGlobal("EventSource", FakeEventSource);
      const sent = stub(() => json({ surfaces: [panel()] }));
      useAppStore.setState({ authState: "authenticated" });
      connectEventStream([]);
      const es = FakeEventSource.last!;
      const off = [watchProjectPanels(panelQueryKey("p-a", "w1", true), () => {}), watchProjectPanels(panelQueryKey("p-b", "w9", true), () => {})];
      await vi.advanceTimersByTimeAsync(0);
      const reads = () => sent.filter((r) => r.url.startsWith("/api/projects/")).map((r) => r.url);
      expect(reads().sort()).toEqual(["/api/projects/p-a/surfaces?workspace=w1", "/api/projects/p-b/surfaces?workspace=w9"]);
      expect(projectPanels.get("p-a\nw1").data?.map((p) => p.slot)).toEqual(["checks"]);
      sent.length = 0;
      es.emit("scoped-surface", { id: "surface-1", scope: "project", project: "p-a", workspace: "" });
      es.emit("scoped-surface", { id: "surface-2", scope: "workspace", project: "p-a", workspace: "w1" });
      await vi.advanceTimersByTimeAsync(200);
      expect(reads()).toEqual(["/api/projects/p-a/surfaces?workspace=w1"]);
      off.forEach((stop) => stop());
    } finally {
      disconnectEventStream();
      vi.useRealTimers();
    }
  });

  it("reads the status surface at most once a second, however many forms start or stop waiting", async () => {
    vi.useFakeTimers();
    try {
      vi.stubGlobal("EventSource", FakeEventSource);
      const status = { document: { kind: "panel", title: "전체 상태", fallback: "…", blocks: [] }, targets: {}, revision: 1, projects: {} };
      const sent = stub(() => json(status));
      useAppStore.setState({ authState: "authenticated" });
      connectEventStream([]);
      const es = FakeEventSource.last!;
      const off = statusSurface.subscribe("status", () => {});
      await vi.advanceTimersByTimeAsync(0);
      const reads = () => sent.filter((r) => r.url === "/api/surfaces/status").length;
      expect(reads()).toBe(1);
      for (let i = 0; i < 5; i++) {
        es.emit("surface-forms", { session: "oc~ses_a" });
        await vi.advanceTimersByTimeAsync(100);
      }
      expect(reads()).toBe(1);
      await vi.advanceTimersByTimeAsync(1_000);
      expect(reads()).toBe(2);
      off();
    } finally {
      disconnectEventStream();
      vi.useRealTimers();
    }
  });
});
