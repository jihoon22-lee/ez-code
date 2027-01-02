import { beforeEach, describe, expect, it, vi } from "vitest";

// The store persists through window.localStorage; give it a counting stub.
const storage = vi.hoisted(() => {
  const data = new Map<string, string>();
  const s = {
    writes: [] as string[],
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => {
      s.writes.push(k);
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
    matchMedia: () => ({ matches: true }),
  };
  return s;
});
import { sessionState } from "../../../tests/session-state";
import { openTab, EMPTY_LAYOUT } from "../../lib/pane-layout";
import type { Project, Provider, Session } from "../../lib/types";
import { SHARED_UI_KEYS, UI_STORAGE_KEY } from "../../lib/ui-persist";
import { useAppStore } from "../app-store";
import { useUI } from "../ui-store";

type State = ReturnType<typeof useUI.getState>;
type ActionName = { [K in keyof State]: State[K] extends (...args: never[]) => unknown ? K : never }[keyof State];

const session = (key: string, opts: Partial<Session> = {}): Session => ({
  key,
  native: key.split("~")[1],
  provider: key.split("~")[0],
  project: "p1",
  workspace: "w1",
  title: key,
  status: "idle",
  agent: "",
  updated: 1,
  attention: { known: true, permissions: 0, questions: 0 },
  ...opts,
});
const project = { id: "p1", workspaces: [{ id: "w1" }, { id: "w2" }] } as Project;

/**
 * Each action of the store, called on the same starting state: which keys it
 * changes, in how many updates, and whether it stores the UI. A slice that
 * reaches into another concern shows here as a key outside its own; an
 * action split into several updates shows as more than one notification.
 */
const CASES: Record<ActionName, { args: unknown[]; changes: string[]; updates: number; stores: boolean }> = {
  setTheme: { args: ["dark"], changes: ["theme"], updates: 1, stores: true },
  setLocale: { args: ["en"], changes: ["locale"], updates: 1, stores: true },
  setReducedMotion: { args: [true], changes: ["reducedMotion"], updates: 1, stores: true },
  setDesktopNotifications: { args: [true], changes: ["desktopNotifications"], updates: 1, stores: true },
  setRichUIGuide: { args: [false], changes: ["richUIGuide"], updates: 1, stores: true },
  setExternalEditor: { args: ["cursor"], changes: ["externalEditor"], updates: 1, stores: true },
  setExternalEditorTemplate: { args: ["zed://file{path}:{line}"], changes: ["externalEditorTemplate"], updates: 1, stores: true },
  setRunningSendMode: { args: ["steer"], changes: ["runningSendMode"], updates: 1, stores: true },
  setProjectsCollapsed: { args: [["p2"], true], changes: ["collapsedProjects"], updates: 1, stores: true },
  toggleProjectCollapsed: { args: ["p1"], changes: ["collapsedProjects"], updates: 1, stores: true },
  togglePinSession: { args: ["a~1"], changes: ["pinnedSessions"], updates: 1, stores: true },
  toggleSessionExpanded: { args: ["a~1"], changes: ["expandedSessions"], updates: 1, stores: true },

  setLeftSidebarOpen: { args: [false], changes: ["leftSidebarOpen"], updates: 1, stores: true },
  toggleLeftSidebar: { args: [], changes: ["leftSidebarOpen"], updates: 1, stores: true },
  setRightSidebarOpen: { args: [true], changes: ["rightSidebarOpen"], updates: 1, stores: true },
  toggleRightSidebar: { args: [], changes: ["rightSidebarOpen"], updates: 1, stores: true },
  setMobileNavOpen: { args: [false], changes: ["mobileNavOpen"], updates: 1, stores: false },
  setMobileToolsOpen: { args: [false], changes: ["mobileToolsOpen"], updates: 1, stores: false },
  openMobileTool: { args: ["git"], changes: ["mobileNavOpen", "rightTab", "toolsBefore"], updates: 1, stores: true },
  setRightTab: { args: ["git"], changes: ["rightSidebarOpen", "rightTab", "toolsBefore"], updates: 1, stores: true },
  closeTool: { args: ["files"], changes: ["rightTab", "toolsBefore"], updates: 1, stores: true },
  openTool: { args: ["git", true], changes: ["rightSidebarOpen", "rightTab", "toolsBefore"], updates: 1, stores: true },
  toggleTools: { args: [false], changes: ["mobileNavOpen", "mobileToolsOpen"], updates: 1, stores: false },
  setTerminalDockedBottom: { args: [true], changes: ["terminalDockedBottom"], updates: 1, stores: true },
  toggleTerminalDockedBottom: { args: [], changes: ["terminalDockedBottom"], updates: 1, stores: true },
  toolsWere: { args: ["p1", "w2"], changes: ["toolsLast"], updates: 1, stores: false },
  pickToolsWorkspace: { args: ["p1", "w2"], changes: ["toolsScope", "toolsPicked", "toolsLast", "workspaceByProject"], updates: 1, stores: true },
  toolsToSession: { args: [], changes: [], updates: 1, stores: false },
  openToolFor: { args: ["p1", "w2", "git"], changes: ["rightSidebarOpen", "mobileNavOpen", "rightTab", "toolsBefore", "toolsScope", "attentionOpen"], updates: 1, stores: true },
  clearToolsScope: { args: [], changes: ["toolsScope"], updates: 1, stores: false },

  openOverview: { args: [], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "attentionOpen"], updates: 1, stores: true },
  openCollection: { args: ["review"], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "collection", "attentionOpen"], updates: 1, stores: true },
  openDraftSession: { args: ["p1", "w2", 0], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "draftProjectId", "draftWorkspaceId", "draftRound", "draftAsked", "attentionOpen"], updates: 1, stores: true },
  openProviders: { args: ["oc"], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "providerShown", "attentionOpen"], updates: 1, stores: true },
  editProvider: { args: ["oc"], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "providerEdit", "attentionOpen"], updates: 1, stores: true },
  openUsage: { args: [{ session: "a~1" }], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "usageOf", "attentionOpen"], updates: 1, stores: true },
  openDiagnostics: { args: [], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "attentionOpen"], updates: 1, stores: true },
  openSettings: { args: ["notify"], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "settingsPart", "attentionOpen"], updates: 1, stores: true },
  openProjectSettings: { args: ["p1", "access"], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "projectShown", "attentionOpen"], updates: 1, stores: true },
  openSchedules: { args: ["a~2"], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "scheduleFor", "attentionOpen"], updates: 1, stores: true },
  clearScheduleFor: { args: [], changes: ["scheduleFor"], updates: 1, stores: false },
  editSchedule: { args: ["s1"], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "scheduleEdit", "attentionOpen", "scheduleFor"], updates: 1, stores: true },
  clearScheduleEdit: { args: [], changes: ["scheduleEdit"], updates: 1, stores: false },
  clearProviderEdit: { args: [], changes: ["providerEdit"], updates: 1, stores: false },
  openSession: { args: ["a~2"], changes: ["mobileNavOpen", "layout", "attentionOpen"], updates: 1, stores: true },
  showConversation: { args: [], changes: ["mobileNavOpen", "mobileToolsOpen", "attentionOpen"], updates: 1, stores: false },
  activateTab: { args: ["left", "a~2"], changes: ["layout"], updates: 1, stores: true },
  closeTab: { args: ["a~1"], changes: ["layout"], updates: 1, stores: true },
  closeOtherTabs: { args: ["left", "a~1"], changes: ["layout"], updates: 1, stores: true },
  closeTabsToRight: { args: ["a~2"], changes: ["layout"], updates: 1, stores: true },
  closeAllTabs: { args: [], changes: ["mainView", "layout"], updates: 1, stores: true },
  moveTabToOtherPane: { args: ["a~1"], changes: ["mobileNavOpen", "layout", "attentionOpen"], updates: 1, stores: true },
  splitPane: { args: [], changes: ["layout"], updates: 1, stores: true },
  closePane: { args: ["right"], changes: [], updates: 1, stores: false },
  setFocusedPane: { args: ["left"], changes: [], updates: 0, stores: false },
  toggleSplitMode: { args: [], changes: ["layout"], updates: 1, stores: true },
  selectSubAgent: { args: ["a~1", "a~c"], changes: ["layout"], updates: 1, stores: true },
  startRename: { args: ["a~2"], changes: ["renamingKey"], updates: 1, stores: false },
  stopRename: { args: [], changes: ["renamingKey"], updates: 1, stores: false },
  pruneSessions: { args: [["a~2"]], changes: ["layout", "pinnedSessions", "expandedSessions"], updates: 1, stores: true },
  settleRestoredDraft: { args: [[]], changes: [], updates: 0, stores: false },

  openWork: { args: ["notes", { kind: "note", project: "p1", id: "n1" }], changes: ["mobileNavOpen", "mobileToolsOpen", "mainView", "workTab", "workItem", "workProject", "attentionOpen"], updates: 1, stores: true },
  setWorkProject: { args: ["p1"], changes: ["workProject"], updates: 1, stores: false },
  showWorkItem: { args: [null], changes: ["workItem"], updates: 1, stores: false },
  setWorkTab: { args: ["board"], changes: ["workTab"], updates: 1, stores: false },
  setFlowDialog: { args: [{ kind: "commands", project: "p1" }], changes: ["flowDialog"], updates: 1, stores: false },
  setWorkDialog: { args: [{ kind: "new", project: "p1" }], changes: ["workDialog"], updates: 1, stores: false },

  setSidebarQuery: { args: ["x"], changes: ["sidebarQuery"], updates: 1, stores: false },
  setSidebarFilter: { args: ["archived"], changes: ["sidebarFilter"], updates: 1, stores: false },
  revealInSidebar: { args: ["a~c"], changes: ["mobileNavOpen", "collapsedProjects", "expandedSessions", "sidebarReveal", "attentionOpen"], updates: 1, stores: true },

  jumpToFile: { args: ["w2", "a.go", { line: 3 }], changes: ["rightSidebarOpen", "toolsScope", "fileTarget", "attentionOpen"], updates: 1, stores: true },
  clearFileTarget: { args: [], changes: ["fileTarget"], updates: 1, stores: false },
  showFlowRow: { args: ["w2", "PR"], changes: ["rightSidebarOpen", "mobileNavOpen", "rightTab", "toolsBefore", "toolsScope", "flowTarget", "attentionOpen"], updates: 1, stores: true },
  clearFlowTarget: { args: [], changes: ["flowTarget"], updates: 1, stores: false },
  jumpToMessage: { args: ["a~1", "msg_9", "needle"], changes: ["messageTarget"], updates: 1, stores: false },
  clearMessageTarget: { args: [], changes: ["messageTarget"], updates: 1, stores: false },
  insertQuote: { args: ["a~1", "@a.go"], changes: ["pendingQuote"], updates: 1, stores: false },
  clearQuote: { args: [], changes: ["pendingQuote"], updates: 1, stores: false },
  triggerInlineAction: { args: ["a~1", "send", "hello"], changes: ["pendingInlineAction"], updates: 1, stores: false },
  clearInlineAction: { args: [], changes: ["pendingInlineAction"], updates: 1, stores: false },
  setSessionRichUIGuide: { args: ["a~1", false], changes: ["richUIGuideBySession"], updates: 1, stores: false },
  runInTerminal: { args: ["w2", "ls"], changes: ["rightSidebarOpen", "rightTab", "toolsBefore", "toolsScope", "pendingTerminalCommand", "attentionOpen"], updates: 1, stores: true },
  clearTerminalCommand: { args: [], changes: ["pendingTerminalCommand"], updates: 1, stores: false },
  openTerminalIn: { args: ["w2", "src"], changes: ["rightSidebarOpen", "rightTab", "toolsBefore", "toolsScope", "pendingTerminalOpen", "attentionOpen"], updates: 1, stores: true },
  clearTerminalOpen: { args: [], changes: ["pendingTerminalOpen"], updates: 1, stores: false },

  setDraft: { args: ["a~1", "hello"], changes: ["drafts"], updates: 1, stores: false },
  clearDraft: { args: ["a~1"], changes: ["drafts"], updates: 1, stores: false },

  setCommandPaletteOpen: { args: [true], changes: ["commandPaletteOpen"], updates: 1, stores: false },
  setAttentionOpen: { args: [false], changes: ["attentionOpen"], updates: 1, stores: false },
  setDiffReviewOpen: { args: [true], changes: ["diffReviewOpen"], updates: 1, stores: false },
  setAddProjectOpen: { args: [true], changes: ["addProjectOpen"], updates: 1, stores: false },
  askAuto: { args: ["p1"], changes: ["autoProjectId"], updates: 1, stores: false },
  askHooks: { args: [{ project: "p1" }], changes: ["hooksQuestion"], updates: 1, stores: false },
  setPresetsDialog: { args: [{}], changes: ["presetsDialog"], updates: 1, stores: false },
  setSnippetsOpen: { args: [true], changes: ["snippetsOpen"], updates: 1, stores: false },
  setShortcutsOpen: { args: [true], changes: ["shortcutsOpen"], updates: 1, stores: false },
  setSessionDialog: { args: [{ kind: "rename", session: "a~1", from: "list" }], changes: ["sessionDialog"], updates: 1, stores: false },
  setCollaborateSessionKey: { args: ["a~1", "compare"], changes: ["collaborateSessionKey", "collaborateAction"], updates: 1, stores: false },
};

const sessions = [session("a~1"), session("a~2"), session("a~c", { parentNative: "1" })];
let start: State;

beforeEach(() => {
  useAppStore.setState({
    projects: [project],
    ...sessionState(sessions),
    providers: [{ id: "a" } as Provider],
  });
  useUI.setState({
    ...useUI.getInitialState(),
    // Drawers, dialogs and the tools' scope start open, so an action that
    // closes or drops one of them shows as a change.
    mainView: "session",
    layout: openTab(openTab(EMPTY_LAYOUT, "a~2"), "a~1"),
    reducedMotion: false,
    mobileNavOpen: true,
    mobileToolsOpen: true,
    attentionOpen: true,
    toolsScope: { projectId: "p1", workspaceId: "w1", forKey: "a~1" },
    toolsBefore: ["usage"],
    // Pending requests and marks are set too, so clearing one shows.
    scheduleFor: "a~1",
    scheduleEdit: "s0",
    providerEdit: "oc0",
    renamingKey: "a~1",
    workProject: "p2",
    workItem: { kind: "task", project: "p2", id: "t0" },
    workDialog: { kind: "remove-note", note: { project: "p2", id: "n0", title: "n" } },
    fileTarget: { workspaceId: "w1", path: "b.go", seq: 1 },
    flowTarget: { workspace: "w1", row: "CI", seq: 1 },
    messageTarget: { sessionKey: "a~1", messageId: "msg_1", seq: 6 },
    pendingQuote: { sessionKey: "a~1", text: "@b.go", seq: 2 },
    pendingInlineAction: { sessionKey: "a~1", mode: "prefill", text: "draft", seq: 5 },
    pendingTerminalCommand: { workspaceId: "w1", command: "pwd", seq: 3, at: 1 },
    pendingTerminalOpen: { workspaceId: "w1", cwd: "", seq: 4, at: 1 },
    collapsedProjects: { p1: true },
    pinnedSessions: { "a~gone": true },
    expandedSessions: { "a~gone": true },
    drafts: { "a~1": "draft" },
  }, true);
  start = useUI.getState();
  storage.writes = [];
});

describe("every action of the UI store", () => {
  it("is in the table", () => {
    const actions = Object.keys(useUI.getState()).filter((k) => typeof (useUI.getState() as unknown as Record<string, unknown>)[k] === "function");
    expect(actions.sort()).toEqual(Object.keys(CASES).sort());
  });

  for (const [name, c] of Object.entries(CASES) as [ActionName, (typeof CASES)[ActionName]][]) {
    it(`${name} changes only ${c.changes.join(", ") || "nothing"}, in ${c.updates} update, ${c.stores ? "and stores the UI" : "without storing"}`, () => {
      let updates = 0;
      const stop = useUI.subscribe(() => updates++);
      try {
        (useUI.getState()[name] as (...args: unknown[]) => void)(...c.args);
      } finally {
        stop();
      }
      const after = useUI.getState() as unknown as Record<string, unknown>;
      const before = start as unknown as Record<string, unknown>;
      const changed = Object.keys(after).filter((k) => JSON.stringify(after[k]) !== JSON.stringify(before[k]));
      const stores = storage.writes.filter((k) => k === UI_STORAGE_KEY).length > 0;
      expect({ changes: changed.sort(), updates, stores }).toEqual({ changes: [...c.changes].sort(), updates: c.updates, stores: c.stores });
      // Drafts are saved later, on their own timer, never with the UI.
      expect(storage.writes.filter((k) => k !== UI_STORAGE_KEY)).toEqual([]);
    });
  }
});

describe("the shared preferences", () => {
  // Only these actions are meant to reach the state every browser tab shares.
  const REACHES_SHARED = new Set<ActionName>([
    "setTheme", "setLocale", "setReducedMotion", "setDesktopNotifications", "setRichUIGuide", "setExternalEditor", "setExternalEditorTemplate", "setRunningSendMode",
    "setProjectsCollapsed", "toggleProjectCollapsed", "togglePinSession", "toggleSessionExpanded",
    // Crossings: a pick of the tools' worktree is remembered for the Project,
    // pruning drops pins and unfolded rows of gone sessions, and revealing a
    // row unfolds its Project and parents.
    "pickToolsWorkspace", "pruneSessions", "revealInSidebar",
  ]);

  it("are changed only by their own actions and the named crossings", () => {
    const shared = new Set<string>(SHARED_UI_KEYS);
    for (const [name, c] of Object.entries(CASES) as [ActionName, (typeof CASES)[ActionName]][]) {
      expect({ name, shared: c.changes.some((k) => shared.has(k)) }).toEqual({ name, shared: REACHES_SHARED.has(name) });
    }
  });
});
