import { beforeEach, describe, expect, it, vi } from "vitest";

// ui-store persists through window.localStorage; give it a counting stub.
const storage = vi.hoisted(() => {
  const data = new Map<string, string>();
  const s = {
    writes: 0,
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => {
      s.writes++;
      data.set(k, v);
    },
    removeItem: (k: string) => void data.delete(k),
  };
  (globalThis as { window?: unknown }).window = {
    localStorage: s,
    setTimeout: globalThis.setTimeout,
    clearTimeout: globalThis.clearTimeout,
    addEventListener: () => {},
    removeEventListener: () => {},
  };
  return s;
});
import { EMPTY_LAYOUT, normalizeLayout, openTab } from "../lib/pane-layout";
import type { Provider, Session } from "../lib/types";
import { useAppStore } from "./app-store";
import { noteSessionRemoved } from "./removed-sessions";
import { useUI } from "./ui-store";

const session = (key: string, opts: Partial<Session> = {}): Session => ({
  key,
  native: key.split("~")[1],
  provider: key.split("~")[0],
  project: "proj",
  workspace: "ws",
  title: key,
  status: "idle",
  updated: 1,
  attention: { known: true, permissions: 0, questions: 0 },
  ...opts,
});
const provider = (id: string) => ({ id }) as Provider;

function seed(sessions: Session[], providers: string[]) {
  useAppStore.setState({
    sessions,
    sessionsByKey: Object.fromEntries(sessions.map((s) => [s.key, s])),
    providers: providers.map(provider),
  });
}

describe("pruneSessions", () => {
  beforeEach(() => {
    useUI.setState({ layout: EMPTY_LAYOUT, pinnedSessions: {}, expandedSessions: {}, mainView: "session" });
  });

  it("keeps the same state object when nothing changes (no persist write)", () => {
    seed([session("a~1")], ["a"]);
    useUI.setState({ layout: openTab(EMPTY_LAYOUT, "a~1") });
    const before = useUI.getState();
    const writes = storage.writes;
    useUI.getState().pruneSessions(["a~1"]);
    expect(useUI.getState()).toBe(before);
    expect(storage.writes).toBe(writes);
  });

  it("drops gone sessions but keeps keys of a provider that has not listed yet", () => {
    seed([session("a~1")], ["a", "b"]);
    useUI.setState({
      layout: normalizeLayout({ ...EMPTY_LAYOUT, left: { tabs: ["a~1", "a~gone", "b~1", "x~1"], active: "a~1" } }),
      pinnedSessions: { "b~1": true, "a~gone": true },
    });
    useUI.getState().pruneSessions(["a~1"]);
    const s = useUI.getState();
    expect(s.layout.left.tabs).toEqual(["a~1", "b~1"]);
    expect(s.pinnedSessions).toEqual({ "b~1": true });
  });

  it("drops a sub-agent view whose child is no longer in the root's tree", () => {
    // C was nested under R, then became a root (for example R was restored
    // from the archive while C stayed archived).
    seed([session("a~r"), session("a~c", { archived: true, parentNative: "r" })], ["a"]);
    useUI.setState({ layout: openTab(EMPTY_LAYOUT, "a~r", { child: "a~c" }) });
    useUI.getState().pruneSessions(["a~r", "a~c"]);
    expect(useUI.getState().layout.views).toEqual({});
  });

  it("drops a removed session's tab even when its provider has no sessions left", () => {
    // b~1 was b's only session; the Daemon reported it removed. b now lists
    // nothing, exactly like a provider that has not listed yet, but the
    // remove event is definite.
    seed([session("a~1")], ["a", "b"]);
    useUI.setState({
      layout: normalizeLayout({ ...EMPTY_LAYOUT, left: { tabs: ["a~1", "b~1", "b~2"], active: "b~1" } }),
    });
    noteSessionRemoved("b~1");
    useUI.getState().pruneSessions(["a~1"]);
    const l = useUI.getState().layout;
    // b~2 is kept (b has not listed it yet); the removed b~1 is gone, so the
    // pane's active tab is a real one.
    expect(l.left.tabs).toEqual(["a~1", "b~2"]);
    expect(l.left.active).not.toBe("b~1");
  });
});

describe("openTerminalIn", () => {
  it("scopes the tools to the target workspace so a docked terminal serves the request", () => {
    useAppStore.setState({
      projects: [
        { id: "p1", workspaces: [{ id: "w1" }] },
        { id: "p2", workspaces: [{ id: "w2" }] },
      ] as never,
    });
    useUI.setState({ toolsScope: null, mainView: "overview", terminalDockedBottom: true });
    useUI.getState().openTerminalIn("w2", "src");
    const s = useUI.getState();
    expect(s.toolsScope).toMatchObject({ projectId: "p2", workspaceId: "w2" });
    expect(s.pendingTerminalOpen).toMatchObject({ workspaceId: "w2", cwd: "src" });
  });
});
