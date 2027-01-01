import { beforeEach, describe, expect, it, vi } from "vitest";

// ui-store persists through window.localStorage; give it a counting stub.
const storage = vi.hoisted(() => {
  const data = new Map<string, string>();
  const listeners = new Map<string, ((event: unknown) => void)[]>();
  const s = {
    writes: 0,
    /** Writes throw, as with a full quota or storage that refuses writes. */
    failWrites: false,
    /** A window at or above the desktop breakpoint. */
    wide: true,
    /** Another browser tab stores a value (this tab's writes are not counted). */
    put: (k: string, v: string) => void data.set(k, v),
    /** Delivers a window event to the listeners the stores registered. */
    fire: (type: string, event: unknown = {}) => {
      for (const fn of listeners.get(type) ?? []) fn(event);
    },
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => {
      if (s.failWrites) throw new DOMException("The quota has been exceeded.", "QuotaExceededError");
      s.writes++;
      data.set(k, v);
    },
    removeItem: (k: string) => void data.delete(k),
  };
  (globalThis as { window?: unknown }).window = {
    localStorage: s,
    setTimeout: globalThis.setTimeout,
    clearTimeout: globalThis.clearTimeout,
    addEventListener: (type: string, fn: (event: unknown) => void) => {
      listeners.set(type, [...(listeners.get(type) ?? []), fn]);
    },
    removeEventListener: () => {},
    matchMedia: () => ({ matches: s.wide }),
  };
  return s;
});
import { EMPTY_LAYOUT, normalizeLayout, openTab } from "../lib/pane-layout";
import type { Provider, Session } from "../lib/types";
import { useAppStore } from "./app-store";
import { noteSessionRemoved } from "./removed-sessions";
import { resolveToolsWorkspace } from "../lib/tools-workspace";
import { toolsWorkspaceInput, useUI } from "./ui-store";
import { selectSessionStores } from "./session-storage";
import { useToasts } from "./toast-store";

const session = (key: string, opts: Partial<Session> = {}): Session => ({
  key,
  native: key.split("~")[1],
  provider: key.split("~")[0],
  project: "proj",
  workspace: "ws",
  title: key,
  status: "idle",
  agent: "",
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

  it("keeps the session view and its tabs through an empty list (providers still listing after a Daemon restart)", () => {
    seed([session("a~1")], ["a"]);
    useUI.setState({ layout: openTab(EMPTY_LAYOUT, "a~1") });
    useAppStore.setState({ sessions: [], sessionsByKey: {} });
    useUI.getState().pruneSessions([]);
    expect(useUI.getState().mainView).toBe("session");
    expect(useUI.getState().layout.left.tabs).toEqual(["a~1"]);
  });

  it("leaves a session view that has no tab to show, even when the list is empty", () => {
    // The decision AppShell used to take from the empty list belongs to the tabs.
    seed([], ["a"]);
    useUI.setState({ layout: EMPTY_LAYOUT, mainView: "session" });
    useUI.getState().pruneSessions([]);
    expect(useUI.getState().mainView).toBe("overview");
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

  it("drops the tab of the last session the Daemon removed and leaves the session view at once", () => {
    seed([], ["a"]);
    useUI.setState({ layout: openTab(EMPTY_LAYOUT, "a~last") });
    noteSessionRemoved("a~last");
    useUI.getState().pruneSessions([]);
    expect(useUI.getState().layout.left.tabs).toEqual([]);
    expect(useUI.getState().mainView).toBe("overview");
  });

  it("drops tabs of an unregistered provider when the list is empty, keeping the others", () => {
    seed([], ["a"]);
    useUI.setState({ layout: normalizeLayout({ ...EMPTY_LAYOUT, left: { tabs: ["a~1", "x~1"], active: "x~1" } }) });
    useUI.getState().pruneSessions([]);
    expect(useUI.getState().layout.left.tabs).toEqual(["a~1"]);
    expect(useUI.getState().mainView).toBe("session");
    // With no tab left the session view goes too.
    seed([], []);
    useUI.getState().pruneSessions([]);
    expect(useUI.getState().layout.left.tabs).toEqual([]);
    expect(useUI.getState().mainView).toBe("overview");
  });
});

describe("a tab whose session is not listed", () => {
  const GRACE = 30_000;
  const up = (id: string, epoch = "e1") => ({ id, epoch, lifecycle: "running", health: { api: true } }) as Provider;
  const tabsOf = () => useUI.getState().layout.left.tabs;
  const withProviders = (sessions: Session[], providers: Provider[]) => {
    seed(sessions, []);
    useAppStore.setState({ providers });
  };

  beforeEach(() => {
    useUI.setState({ layout: EMPTY_LAYOUT, pinnedSessions: {}, expandedSessions: {}, mainView: "session" });
  });

  it("is let go once its provider has been up with nothing listed for the grace period, and 전체 프로젝트 shows", () => {
    // The remembered session was c's only one and was deleted while this
    // browser was closed, so no remove event ever reached it.
    withProviders([session("a~1")], [up("a"), up("c")]);
    useUI.setState({ layout: openTab(EMPTY_LAYOUT, "c~gone"), pinnedSessions: { "c~gone": true } });
    const t0 = 1_000_000;
    useUI.getState().pruneSessions(["a~1"], t0);
    expect(tabsOf()).toEqual(["c~gone"]);
    useUI.getState().pruneSessions(["a~1"], t0 + GRACE - 1);
    expect(tabsOf()).toEqual(["c~gone"]);
    useUI.getState().pruneSessions(["a~1"], t0 + GRACE);
    expect(tabsOf()).toEqual([]);
    expect(useUI.getState().mainView).toBe("overview");
    // Only the tab: a pin costs nothing to keep and comes back with the session.
    expect(useUI.getState().pinnedSessions).toEqual({ "c~gone": true });
  });

  it("gets the whole grace period from the moment it is open, however long its provider has been empty", () => {
    withProviders([session("a~1")], [up("a"), up("c")]);
    const t0 = 1_000_000;
    // c has been up and empty for a long time, with no tab of its own.
    useUI.getState().pruneSessions(["a~1"], t0);
    useUI.getState().pruneSessions(["a~1"], t0 + GRACE * 10);
    // Its first session is opened; an answer older than the session lands.
    useUI.setState({ layout: openTab(EMPTY_LAYOUT, "c~new") });
    useUI.getState().pruneSessions(["a~1"], t0 + GRACE * 10 + 5);
    expect(tabsOf()).toEqual(["c~new"]);
    useUI.getState().pruneSessions(["a~1", "c~new"], t0 + GRACE * 10 + 50);
    useUI.getState().pruneSessions(["a~1", "c~new"], t0 + GRACE * 12);
    expect(tabsOf()).toEqual(["c~new"]);
  });

  it("leaves the other tabs and focuses a real one", () => {
    withProviders([session("a~1")], [up("a"), up("d")]);
    useUI.setState({ layout: normalizeLayout({ ...EMPTY_LAYOUT, left: { tabs: ["a~1", "d~gone"], active: "d~gone" } }) });
    useUI.getState().pruneSessions(["a~1"], 0);
    useUI.getState().pruneSessions(["a~1"], GRACE);
    expect(useUI.getState().layout.left).toMatchObject({ tabs: ["a~1"], active: "a~1" });
    expect(useUI.getState().mainView).toBe("session");
  });

  it("is held for as long as its provider is not up, or has just restarted", () => {
    withProviders([session("a~1")], [up("a"), { ...up("e"), lifecycle: "starting" } as Provider]);
    useUI.setState({ layout: openTab(EMPTY_LAYOUT, "e~1") });
    useUI.getState().pruneSessions(["a~1"], 0);
    useUI.getState().pruneSessions(["a~1"], GRACE * 3);
    expect(tabsOf()).toEqual(["e~1"]);
    // Up now: the wait starts here, and starts again with a new epoch.
    useAppStore.setState({ providers: [up("a"), up("e")] });
    useUI.getState().pruneSessions(["a~1"], GRACE * 3 + 1);
    useAppStore.setState({ providers: [up("a"), up("e", "e2")] });
    useUI.getState().pruneSessions(["a~1"], GRACE * 4 + 2);
    expect(tabsOf()).toEqual(["e~1"]);
    useUI.getState().pruneSessions(["a~1"], GRACE * 5 + 2);
    expect(tabsOf()).toEqual([]);
  });

  it("is let go the same way when no provider lists any session, and nothing else is touched", () => {
    withProviders([], [up("f")]);
    useUI.setState({
      layout: openTab(EMPTY_LAYOUT, "f~gone"),
      mainView: "overview",
      pinnedSessions: { "f~gone": true, "x~1": true },
      expandedSessions: { "x~1": true },
    });
    useUI.getState().pruneSessions([], 0);
    expect(tabsOf()).toEqual(["f~gone"]);
    useUI.getState().pruneSessions([], GRACE);
    expect(tabsOf()).toEqual([]);
    expect(useUI.getState().pinnedSessions).toEqual({ "f~gone": true, "x~1": true });
    expect(useUI.getState().expandedSessions).toEqual({ "x~1": true });
  });
});

describe("the new-session screen of a Project", () => {
  const stored = () => JSON.parse(storage.getItem("ez-code-ui-v5") ?? "{}").state;
  const projects = [
    { id: "p1", workspaces: [{ id: "a" }, { id: "b" }] },
    { id: "p2", workspaces: [{ id: "c" }] },
  ] as never;

  it("is stored with its Project, so a reload comes back to it", () => {
    useUI.getState().openDraftSession("p1", "b");
    expect(stored()).toMatchObject({ mainView: "draft", draftProjectId: "p1", draftWorkspaceId: "b" });
    useUI.getState().openOverview();
    expect(stored().mainView).toBe("overview");
    expect(stored().draftProjectId).toBeUndefined();
  });

  it("is not stored when it names no Project", () => {
    useUI.setState({ draftProjectId: "", draftWorkspaceId: "" });
    useUI.getState().openDraftSession();
    expect(stored().mainView).toBe("overview");
  });

  it("stays when its Project is still registered", () => {
    useUI.getState().openDraftSession("p1", "b");
    useUI.getState().settleRestoredDraft(projects);
    expect(useUI.getState()).toMatchObject({ mainView: "draft", draftProjectId: "p1", draftWorkspaceId: "b" });
  });

  it("gives way to 전체 프로젝트 when its Project is no longer registered", () => {
    useUI.getState().openDraftSession("gone", "w");
    useUI.getState().settleRestoredDraft(projects);
    expect(useUI.getState()).toMatchObject({ mainView: "overview", draftProjectId: "", draftWorkspaceId: "" });
  });

  it("keeps the Project and forgets a workspace that was detached", () => {
    useUI.getState().openDraftSession("p1", "detached");
    useUI.getState().settleRestoredDraft(projects);
    expect(useUI.getState()).toMatchObject({ mainView: "draft", draftProjectId: "p1", draftWorkspaceId: "" });
  });

  it("leaves every other screen alone", () => {
    useUI.setState({ mainView: "usage", draftProjectId: "gone" });
    useUI.getState().settleRestoredDraft(projects);
    expect(useUI.getState().mainView).toBe("usage");
  });
});

describe("the diagnostics screen", () => {
  const stored = () => JSON.parse(storage.getItem("ez-code-ui-v5") ?? "{}").state;

  it("opens like 사용량, closing the mobile drawer and tools sheet", () => {
    useUI.setState({ mainView: "overview", mobileNavOpen: true, mobileToolsOpen: true });
    useUI.getState().openDiagnostics();
    expect(useUI.getState()).toMatchObject({ mainView: "diagnostics", mobileNavOpen: false, mobileToolsOpen: false });
  });

  it("is never stored as the screen to come back to, so an older web after a rollback never reads it", () => {
    useUI.setState({ mainView: "session", layout: openTab(EMPTY_LAYOUT, "a~1") });
    expect(stored().mainView).toBe("session");
    useUI.getState().openDiagnostics();
    expect(useUI.getState().mainView).toBe("diagnostics");
    expect(stored().mainView).toBe("overview");
    // The tabs stay for the next visit to the session view.
    expect(stored().layout.left.tabs).toEqual(["a~1"]);
    useUI.setState({ layout: EMPTY_LAYOUT, mainView: "overview" });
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

  it("opens the terminal of the sheet on a narrow screen, where nothing is docked", () => {
    useUI.setState({ rightTab: "files", terminalDockedBottom: true });
    useUI.getState().openTerminalIn("w1", "src");
    expect(useUI.getState().rightTab).toBe("files");
    storage.wide = false;
    useUI.getState().openTerminalIn("w1", "src");
    expect(useUI.getState()).toMatchObject({ rightTab: "terminal", mobileToolsOpen: true });
    storage.wide = true;
  });
});

describe("the tools shown before the one shown now", () => {
  const ui = () => useUI.getState();
  const tools = () => [ui().rightTab, ui().toolsBefore];
  beforeEach(() => useUI.setState({ rightTab: "files", toolsBefore: [], terminalDockedBottom: false }));

  it("are remembered once each, the last one at the end, from wherever a tool is opened", () => {
    ui().setRightTab("usage");
    ui().openToolFor("p1", "w1", "surfaces");
    expect(tools()).toEqual(["surfaces", ["files", "usage"]]);
    ui().openTool("files", true);
    ui().openMobileTool("usage");
    expect(tools()).toEqual(["usage", ["surfaces", "files"]]);
    // Opening the one that is shown changes nothing.
    const before = ui().toolsBefore;
    ui().openTool("usage", false);
    ui().setRightTab("usage");
    expect(ui().toolsBefore).toBe(before);
  });

  it("come back one after the other as the one shown is closed", () => {
    for (const tab of ["git", "usage", "extensions"] as const) ui().setRightTab(tab);
    ui().closeTool("extensions");
    expect(tools()).toEqual(["usage", ["files", "git"]]);
    ui().closeTool("usage");
    expect(tools()).toEqual(["git", ["files"]]);
  });

  it("lose one that is closed while another is shown", () => {
    for (const tab of ["usage", "extensions", "git"] as const) ui().setRightTab(tab);
    ui().closeTool("usage");
    expect(tools()).toEqual(["git", ["files", "extensions"]]);
    ui().closeTool("git");
    expect(tools()).toEqual(["extensions", ["files"]]);
  });

  it("end at the files when there is none left", () => {
    useUI.setState({ rightTab: "usage" });
    ui().closeTool("usage");
    expect(tools()).toEqual(["files", []]);
  });

  it("show again as the terminal moves to the bottom, and the terminal as it comes back", () => {
    for (const tab of ["git", "terminal"] as const) ui().setRightTab(tab);
    ui().toggleTerminalDockedBottom();
    expect(tools()).toEqual(["git", ["files"]]);
    ui().toggleTerminalDockedBottom();
    expect(tools()).toEqual(["terminal", ["files", "git"]]);
    // Docked while another tool is shown, it is no longer one of those before it either.
    ui().setRightTab("files");
    ui().toggleTerminalDockedBottom();
    expect(tools()).toEqual(["files", ["git"]]);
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
      toolsLast: null,
      workspaceByProject: {},
      fileTarget: null,
      pendingTerminalCommand: null,
    });
  });
  // What the right sidebar, the docked terminal and the command palette all show.
  const shown = () => resolveToolsWorkspace(toolsWorkspaceInput(useUI.getState())).workspace?.id;

  it("follows the focused session, then the worktree picked in the tools", () => {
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

  it("go back to the focused session's workspace, from a picked one and from another Project's", () => {
    useUI.getState().pickToolsWorkspace("p1", "b");
    useUI.getState().toolsToSession();
    expect(shown()).toBe("a");
    useUI.getState().openToolFor("p2", "c", "git");
    expect(shown()).toBe("c");
    useUI.getState().toolsToSession();
    expect(shown()).toBe("a");
    expect(useUI.getState().rightTab).toBe("git");
    // Nothing to go back to without one.
    useUI.setState({ mainView: "overview" });
    useUI.getState().openToolFor("p2", "c", "git");
    useUI.getState().toolsToSession();
    expect(shown()).toBe("c");
  });

  it("stay where they were on a screen without a session, until another worktree is picked there", () => {
    useUI.getState().toolsWere("p1", "b");
    useUI.setState({ mainView: "overview" });
    expect(shown()).toBe("b");
    useUI.getState().pickToolsWorkspace("p1", "a");
    expect(shown()).toBe("a");
    // Back from a session of another project they do not return to that pick.
    useUI.getState().toolsWere("p2", "c");
    expect(shown()).toBe("c");
    useUI.setState({ mainView: "session" });
    expect(shown()).toBe("a");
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

describe("two browser tabs", () => {
  const UI_KEY = "ez-code-ui-v5";
  const DRAFTS_KEY = "ez-code-drafts-v1";
  const storedUI = () => JSON.parse(storage.getItem(UI_KEY) ?? "{}").state;
  const storedDrafts = () => JSON.parse(storage.getItem(DRAFTS_KEY) ?? "{}");
  /** Another tab stores its whole state: what this tab stored, with its own changes. */
  const otherTabStores = (change: Record<string, unknown>) => {
    storage.put(UI_KEY, JSON.stringify({ state: { ...storedUI(), ...change }, version: 1 }));
    storage.fire("storage", { key: UI_KEY });
  };
  const otherTabStoresDrafts = (drafts: Record<string, string>, heard = true) => {
    storage.put(DRAFTS_KEY, JSON.stringify(drafts));
    if (heard) storage.fire("storage", { key: DRAFTS_KEY });
  };

  beforeEach(() => {
    storage.fire("pagehide");
    storage.put(DRAFTS_KEY, "{}");
    seed([session("a~1"), session("a~2")], ["a"]);
    useUI.setState({
      layout: openTab(EMPTY_LAYOUT, "a~1"),
      mainView: "session",
      pinnedSessions: {},
      leftSidebarOpen: true,
      rightTab: "files",
      drafts: {},
    });
    // Whatever the tests before left: storage now holds this tab's state.
    useUI.getState().toggleLeftSidebar();
    useUI.getState().toggleLeftSidebar();
  });

  it("keeps a pin made in another tab when this tab stores a change of its own", () => {
    const mine = useUI.getState().layout;
    const writes = storage.writes;
    otherTabStores({ pinnedSessions: { "a~2": true }, layout: openTab(EMPTY_LAYOUT, "a~2"), leftSidebarOpen: false });
    expect(useUI.getState().pinnedSessions).toEqual({ "a~2": true });
    // The panes and sidebars of this tab stay, and taking the pin over stores nothing.
    expect(useUI.getState().layout).toBe(mine);
    expect(useUI.getState().leftSidebarOpen).toBe(true);
    expect(storage.writes).toBe(writes);

    useUI.getState().setRightTab("git");
    expect(storedUI().rightTab).toBe("git");
    expect(storedUI().pinnedSessions).toEqual({ "a~2": true });
  });

  it("keeps what another tab stored before this tab heard of it, and takes it over", () => {
    useUI.getState().togglePinSession("a~1");
    useUI.setState({ theme: "system", collapsedProjects: { p1: true } });
    // The other tab's write lands; its storage event has not reached this tab yet.
    storage.put(
      UI_KEY,
      JSON.stringify({
        state: { ...storedUI(), theme: "light", pinnedSessions: { "a~1": true, "a~2": true }, collapsedProjects: {}, layout: openTab(EMPTY_LAYOUT, "a~2") },
        version: 1,
      }),
    );
    // This tab changes one entry of a shared map and one of its own settings.
    useUI.getState().togglePinSession("a~1");
    useUI.getState().setRightTab("git");
    const stored = storedUI();
    // Its own edits win; the other tab's edits to what this tab left alone stay.
    expect(stored.pinnedSessions).toEqual({ "a~2": true });
    expect(stored.theme).toBe("light");
    expect(stored.collapsedProjects).toEqual({});
    expect(stored.rightTab).toBe("git");
    // The panes stay this tab's.
    expect(stored.layout.left.tabs).toEqual(["a~1"]);
    // And this tab shows what it kept.
    expect(useUI.getState().theme).toBe("light");
    expect(useUI.getState().pinnedSessions).toEqual({ "a~2": true });
    expect(useUI.getState().collapsedProjects).toEqual({});
  });

  it("does not undo an unpin made in another tab", () => {
    useUI.getState().togglePinSession("a~1");
    expect(storedUI().pinnedSessions).toEqual({ "a~1": true });
    otherTabStores({ pinnedSessions: {} });
    expect(useUI.getState().pinnedSessions).toEqual({});
    useUI.getState().setRightTab("git");
    expect(storedUI().pinnedSessions).toEqual({});
  });

  it("changes nothing when the other tab stored only its own panes", () => {
    const before = useUI.getState();
    otherTabStores({ layout: openTab(EMPTY_LAYOUT, "a~2"), rightTab: "terminal" });
    expect(useUI.getState()).toBe(before);
  });

  it("stores nothing over another tab's state while only a draft is typed here", () => {
    otherTabStores({ layout: openTab(EMPTY_LAYOUT, "a~2") });
    const writes = storage.writes;
    useUI.getState().setDraft("a~1", "typing");
    useUI.getState().setCommandPaletteOpen(true);
    useUI.getState().setCommandPaletteOpen(false);
    expect(storage.writes).toBe(writes);
    expect(storedUI().layout.left.tabs).toEqual(["a~2"]);
  });

  it("keeps a draft typed in another tab when this tab saves its own", () => {
    // This tab never heard of the other tab's draft.
    otherTabStoresDrafts({ "a~2": "from the other tab" }, false);
    useUI.getState().setDraft("a~1", "mine");
    storage.fire("pagehide");
    expect(storedDrafts()).toEqual({ "a~2": "from the other tab", "a~1": "mine" });
    expect(useUI.getState().drafts).toEqual({ "a~2": "from the other tab", "a~1": "mine" });
  });

  it("does not bring back a draft that another tab cleared by sending it", () => {
    useUI.getState().setDraft("a~1", "hello");
    storage.fire("pagehide");
    expect(storedDrafts()).toEqual({ "a~1": "hello" });
    otherTabStoresDrafts({}, false);
    useUI.getState().setDraft("a~2", "next");
    storage.fire("pagehide");
    expect(storedDrafts()).toEqual({ "a~2": "next" });
    expect(useUI.getState().drafts).toEqual({ "a~2": "next" });
  });

  it("shows what another tab typed or sent, except in the session being typed in here", () => {
    useUI.getState().setDraft("a~1", "typing here");
    otherTabStoresDrafts({ "a~1": "older", "a~2": "theirs" });
    expect(useUI.getState().drafts).toEqual({ "a~2": "theirs", "a~1": "typing here" });
    storage.fire("pagehide");
    expect(storedDrafts()).toEqual({ "a~2": "theirs", "a~1": "typing here" });
    otherTabStoresDrafts({ "a~1": "typing here" });
    expect(useUI.getState().drafts).toEqual({ "a~1": "typing here" });
  });

  it("clears a draft that was sent here, also when this tab had not loaded it", () => {
    otherTabStoresDrafts({ "a~1": "typed elsewhere", "a~2": "kept" }, false);
    useUI.getState().clearDraft("a~1");
    storage.fire("pagehide");
    expect(storedDrafts()).toEqual({ "a~2": "kept" });
  });
});

describe("storage that refuses writes", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    useToasts.setState({ items: [] });
    storage.failWrites = false;
  });

  it("does not throw out of a UI action, keeps the change, and says once that it is not saved", () => {
    storage.failWrites = true;
    const before = useUI.getState().leftSidebarOpen;
    expect(() => useUI.getState().toggleLeftSidebar()).not.toThrow();
    expect(useUI.getState().leftSidebarOpen).toBe(!before);
    expect(() => useUI.getState().toggleLeftSidebar()).not.toThrow();
    expect(useToasts.getState().items).toHaveLength(1);
    expect(useToasts.getState().items[0].kind).toBe("error");
    storage.failWrites = false;
    useUI.getState().toggleLeftSidebar();
  });
});

// AGENTS.md: the screen selection and the filters the user set on a list are
// kept apart. Changing one does not change the other, and a reload brings the
// selection back whatever filter hides it.
describe("the screen selection and the list filters", () => {
  const UI_KEY = "ez-code-ui-v5";
  const storedUI = () => JSON.parse(storage.getItem(UI_KEY) ?? "{}").state;
  const FILTERS = { sidebarQuery: "needle", sidebarFilter: "archived" } as const;
  const filters = () => ({ sidebarQuery: useUI.getState().sidebarQuery, sidebarFilter: useUI.getState().sidebarFilter });
  const selection = () => {
    const s = useUI.getState();
    return { mainView: s.mainView, layout: s.layout, draftProjectId: s.draftProjectId, draftWorkspaceId: s.draftWorkspaceId, collection: s.collection };
  };

  beforeEach(() => {
    seed([session("a~1"), session("a~2")], ["a"]);
    useUI.setState({ layout: openTab(EMPTY_LAYOUT, "a~1"), mainView: "session", draftProjectId: "", draftWorkspaceId: "", collection: "running", ...FILTERS });
  });

  it("keeps the filters through every change of the screen", () => {
    const ui = useUI.getState();
    const changes: [string, () => void][] = [
      ["전체 프로젝트", () => ui.openOverview()],
      ["모아 보기", () => ui.openCollection("attention")],
      ["새 세션", () => ui.openDraftSession("p1", "w1")],
      ["세션", () => ui.openSession("a~2")],
      ["대화로 돌아가기", () => ui.showConversation()],
      ["Provider", () => ui.openProviders()],
      ["사용량", () => ui.openUsage()],
      ["진단", () => ui.openDiagnostics()],
      ["탭 닫기", () => ui.closeTab("a~2")],
      ["사이드바에서 보기", () => ui.revealInSidebar("a~1")],
    ];
    for (const [name, change] of changes) {
      change();
      expect(filters(), name).toEqual(FILTERS);
    }
  });

  it("keeps the selection through every change of a filter", () => {
    useUI.getState().openSession("a~2");
    const before = selection();
    useUI.getState().setSidebarQuery("nothing matches this");
    useUI.getState().setSidebarFilter("all");
    useUI.getState().setSidebarQuery("");
    expect(selection()).toEqual(before);
    useUI.getState().openDraftSession("p1", "w1");
    const draft = selection();
    useUI.getState().setSidebarFilter("archived");
    useUI.getState().setSidebarQuery("x");
    expect(selection()).toEqual(draft);
  });

  it("stores the selection, never the filters, and a reload brings the selection back under any filter", async () => {
    useUI.getState().openSession("a~2");
    useUI.getState().setSidebarQuery("hides every row");
    useUI.getState().setSidebarFilter("archived");
    const stored = storedUI();
    expect(stored.mainView).toBe("session");
    expect(JSON.stringify(stored.layout)).toContain("a~2");
    expect(stored).not.toHaveProperty("sidebarQuery");
    expect(stored).not.toHaveProperty("sidebarFilter");
    // The page is read again: the selection is what storage holds, the filters are the user's current ones.
    const chosen = selection();
    const onDisk = storage.getItem(UI_KEY)!;
    useUI.setState({ mainView: "overview", layout: EMPTY_LAYOUT });
    storage.put(UI_KEY, onDisk);
    await useUI.persist.rehydrate();
    expect(selection()).toEqual(chosen);
    expect(filters()).toEqual({ sidebarQuery: "hides every row", sidebarFilter: "archived" });
  });
});

describe("Native session store changes", () => {
  it("retains each store's unsent text and pins even when session IDs match", () => {
    const key = "switch~same";
    const other = "stay~here";
    const home = [{ id: "switch" }];
    const away = [{ id: "switch", storageScope: "a".repeat(64) }];
    try {
      useUI.getState().setDraft(key, "home");
      useUI.getState().togglePinSession(key);
      useUI.getState().setDraft(other, "other");
      selectSessionStores(away);
      expect(useUI.getState().drafts[key]).toBeUndefined();
      expect(useUI.getState().pinnedSessions[key]).toBeUndefined();
      expect(useUI.getState().drafts[other]).toBe("other");
      useUI.getState().setDraft(key, "away");
      selectSessionStores(home);
      expect(useUI.getState().drafts[key]).toBe("home");
      expect(useUI.getState().pinnedSessions[key]).toBe(true);
      selectSessionStores(away);
      expect(useUI.getState().drafts[key]).toBe("away");
      expect(useUI.getState().pinnedSessions[key]).toBeUndefined();
    } finally {
      selectSessionStores(home);
    }
  });
});
