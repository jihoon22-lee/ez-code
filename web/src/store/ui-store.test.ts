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
import { resolveToolsWorkspace } from "../lib/tools-workspace";
import { toolsWorkspaceInput, useUI } from "./ui-store";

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

describe("openTool", () => {
  it("opens the tools sheet on a narrow screen, where the right sidebar does not exist", () => {
    useUI.setState({ rightTab: "files", rightSidebarOpen: false, mobileToolsOpen: false, mobileNavOpen: true });
    useUI.getState().openTool("git", false);
    const s = useUI.getState();
    expect(s).toMatchObject({ rightTab: "git", mobileToolsOpen: true, mobileNavOpen: false });
    // The desktop sidebar's own flag is left as the user set it.
    expect(s.rightSidebarOpen).toBe(false);
  });

  it("opens the right sidebar on desktop", () => {
    useUI.setState({ rightTab: "files", rightSidebarOpen: false, mobileToolsOpen: false, terminalDockedBottom: false });
    useUI.getState().openTool("terminal", true);
    expect(useUI.getState()).toMatchObject({ rightTab: "terminal", rightSidebarOpen: true, mobileToolsOpen: false });
  });

  it("leaves the desktop layout alone when the terminal is already docked at the bottom", () => {
    useUI.setState({ rightTab: "git", rightSidebarOpen: false, terminalDockedBottom: true });
    useUI.getState().openTool("terminal", true);
    expect(useUI.getState()).toMatchObject({ rightTab: "git", rightSidebarOpen: false });
    // The sheet has its own terminal tab.
    useUI.getState().openTool("terminal", false);
    expect(useUI.getState()).toMatchObject({ rightTab: "terminal", mobileToolsOpen: true });
    useUI.setState({ terminalDockedBottom: false, mobileToolsOpen: false });
  });

  it("toggles the tools the screen has", () => {
    useUI.setState({ rightSidebarOpen: false, mobileToolsOpen: false });
    useUI.getState().toggleTools(false);
    expect(useUI.getState()).toMatchObject({ rightSidebarOpen: false, mobileToolsOpen: true });
    useUI.getState().toggleTools(false);
    useUI.getState().toggleTools(true);
    expect(useUI.getState()).toMatchObject({ rightSidebarOpen: true, mobileToolsOpen: false });
    useUI.setState({ rightSidebarOpen: false });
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

describe("the tools' workspace", () => {
  beforeEach(() => {
    useAppStore.setState({
      projects: [
        { id: "p1", workspaces: [{ id: "a" }, { id: "b" }] },
        { id: "p2", workspaces: [{ id: "c" }] },
      ] as never,
    });
    seed([session("x~1", { project: "p1", workspace: "a" })], ["x"]);
    useUI.setState({
      layout: openTab(EMPTY_LAYOUT, "x~1"),
      mainView: "session",
      toolsScope: null,
      toolsPicked: {},
      workspaceByProject: {},
      fileTarget: null,
      pendingTerminalCommand: null,
    });
  });
  // What the right sidebar, the docked terminal and the command palette all show.
  const shown = () => resolveToolsWorkspace(toolsWorkspaceInput(useUI.getState())).workspace?.id;

  it("follows the focused session, then the worktree picked in the tools header", () => {
    expect(shown()).toBe("a");
    useUI.getState().pickToolsWorkspace("p1", "b");
    expect(shown()).toBe("b");
    expect(useUI.getState().workspaceByProject).toEqual({ p1: "b" });
  });

  it("goes back to the session's workspace for a file link of that workspace, so the Files panel serves it", () => {
    useUI.getState().pickToolsWorkspace("p1", "b");
    useUI.getState().jumpToFile("a", "src/x.ts");
    expect(useUI.getState().fileTarget).toMatchObject({ workspaceId: "a", path: "src/x.ts" });
    expect(shown()).toBe("a");
  });

  it("keeps the picked worktree when the file is in it", () => {
    useUI.getState().pickToolsWorkspace("p1", "b");
    useUI.getState().jumpToFile("b", "src/x.ts");
    expect(shown()).toBe("b");
    expect(useUI.getState().toolsScope).toBeNull();
  });

  it("shows the workspace a command is run in, also when it is another project's", () => {
    useUI.getState().pickToolsWorkspace("p1", "b");
    useUI.getState().runInTerminal("a", "ls");
    expect(shown()).toBe("a");
    useUI.getState().runInTerminal("c", "ls");
    expect(useUI.getState().pendingTerminalCommand).toMatchObject({ workspaceId: "c", command: "ls" });
    expect(shown()).toBe("c");
  });

  it("moves a sidebar menu's pointer with the header choice", () => {
    useUI.getState().openToolFor("p1", "a", "files");
    useUI.getState().pickToolsWorkspace("p1", "b");
    expect(shown()).toBe("b");
    expect(useUI.getState().toolsScope).toMatchObject({ projectId: "p1", workspaceId: "b" });
  });

  it("keeps the header choice to this tab: only the project's last worktree is stored", () => {
    useUI.getState().pickToolsWorkspace("p1", "b");
    const stored = JSON.parse(storage.getItem("ez-code-ui-v5") ?? "{}").state;
    expect(stored.workspaceByProject).toEqual({ p1: "b" });
    expect(stored.toolsPicked).toBeUndefined();
  });
});
