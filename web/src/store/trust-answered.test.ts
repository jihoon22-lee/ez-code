// A session older than the question is refused what it asks its Provider
// until its Project has the answer. The views of such a session hear when the
// answer arrives, given in this browser or in another one, so that they read
// again at once instead of waiting for 다시 시도 or their next retry. The web
// suite has no DOM: what the conversation pane listens to is checked here.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../lib/types";
import { connectEventStream, disconnectEventStream, streamBus, useAppStore } from "./app-store";
import { trustProjectConfig } from "./project-actions";

class FakeEventSource {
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
  emit(name: string, data: unknown) {
    for (const fn of this.listeners.get(name) ?? []) fn({ data: JSON.stringify(data) });
  }
}

function project(patch: Partial<Project> = {}): Project {
  return { id: "p1", name: "app", directory: "/home/u/app", workspaces: [{ id: "w1", host: "h", directory: "/home/u/app" }], order: 0, favorite: false, ...patch };
}

let initial: ReturnType<typeof useAppStore.getState>;
beforeEach(() => {
  initial = useAppStore.getState();
  FakeEventSource.last = null;
  vi.stubGlobal("EventSource", FakeEventSource);
});
afterEach(() => {
  disconnectEventStream();
  useAppStore.setState(initial, true);
  vi.unstubAllGlobals();
});

describe("the answer about a Project's repository config", () => {
  it("reaches the views of the Project when it is given in this browser", async () => {
    useAppStore.setState({ projects: [project({ configTrusted: false }), project({ id: "p2", configTrusted: false })] });
    const heard: string[] = [];
    const stop = streamBus.onTrustAnswered((id) => heard.push(id));
    vi.stubGlobal("fetch", async () =>
      new Response(JSON.stringify(project({ configTrusted: true })), { status: 200, headers: { "content-type": "application/json" } }));
    expect(await trustProjectConfig(project())).toBe(true);
    stop();
    expect(heard).toEqual(["p1"]);
  });

  it("reaches them when another browser gave it, and when a carried trust is confirmed", () => {
    useAppStore.setState({ projects: [project({ configTrusted: false }), project({ id: "p2", configTrusted: true, configTrustCarried: true })] });
    connectEventStream([]);
    const es = FakeEventSource.last;
    if (!es) throw new Error("no stream was opened");
    const heard: string[] = [];
    const stop = streamBus.onTrustAnswered((id) => heard.push(id));
    es.emit("projects", [project({ configTrusted: true }), project({ id: "p2", configTrusted: true, configTrustCarried: true })]);
    es.emit("projects", [project({ configTrusted: true }), project({ id: "p2", configTrusted: true })]);
    // Nothing changed: nothing is heard.
    es.emit("projects", [project({ configTrusted: true }), project({ id: "p2", configTrusted: true })]);
    // The answer about Claude Code opens what it kept closed, too.
    es.emit("projects", [project({ configTrusted: true, configTrustClaude: true }), project({ id: "p2", configTrusted: true })]);
    stop();
    expect(heard).toEqual(["p1", "p2", "p1"]);
  });
});
