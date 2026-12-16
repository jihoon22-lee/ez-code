import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import {
  allTabs,
  activateTab as activateTabIn,
  canSplit as canSplitLayout,
  closeAllTabs as closeAllTabsIn,
  closeOtherTabs as closeOtherTabsIn,
  closePane as closePaneIn,
  closeTab as closeTabIn,
  closeTabsToRight as closeTabsToRightIn,
  EMPTY_LAYOUT,
  focusedView,
  focusPane,
  moveTabToOtherPane as moveTabIn,
  openTab,
  paneOf,
  pickSplitCandidate,
  pruneLayout,
  rehomeTabs,
  retainViews,
  selectView,
  splitPane as splitPaneIn,
  toggleSplit,
  type OpenTarget,
  type PaneId,
  type PaneLayout,
} from "../lib/pane-layout";
import { getSessionForest } from "../lib/session-forest";
import type { Project } from "../lib/types";
import { activeToolsScope, type ToolsScope } from "../lib/tools-scope";
import { aimToolsAt, toolsPickKey, withToolsPick, type ToolsWorkspaceInput } from "../lib/tools-workspace";
import { mergeStoredUI, migratePersistedUI, readPersistedUI, sharedUIChanges, UI_STORAGE_KEY, UI_STORAGE_VERSION, type PersistedUI, type SharedUI } from "../lib/ui-persist";
import { commandRefusal, normalizeCommand } from "../lib/terminal-command";
import { useAppStore } from "./app-store";
import { toast } from "./toast-store";
import { safeStorage, trySetItem, type StorageLike } from "../lib/safe-storage";
import { setOpenSessionCheck } from "./composer-memory";
import { adoptDraftValues, applyDraftChanges, DRAFT_LIMIT, parseDrafts, sameDrafts } from "./draft-sync";
import { noteSharedEdit } from "../lib/shared-edits";
import { createEmptyProviderWatch } from "./empty-providers";
import { heldDraftChanged } from "./held-requests";
import { withheldQueueTexts } from "./withheld-queue-texts";
import { forgetRemovedSessions, providerOfSessionKey, sessionSurvival, wasSessionRemoved } from "./removed-sessions";

export type ThemeMode = "system" | "dark" | "light";
export type RightTab = "files" | "git" | "github" | "usage" | "extensions" | "terminal" | "surfaces";
export type MainView = "overview" | "session" | "draft" | "providers" | "collection" | "usage" | "diagnostics" | "schedules";
export type CollectionFilter = "running" | "attention" | "pinned";
export type CollabAction = "review" | "compare" | "handoff" | "worktree";
export type SidebarFilter = "all" | "archived";

export interface FileFocusTarget {
  workspaceId: string;
  path: string;
  line?: number;
  diff?: boolean;
  seq: number;
}

interface UIState {
  // Appearance, CPU rendering saver mode & browser notifications
  theme: ThemeMode;
  reducedMotion: boolean;
  desktopNotifications: boolean;
  setTheme: (theme: ThemeMode) => void;
  setReducedMotion: (reduced: boolean) => void;
  setDesktopNotifications: (enabled: boolean) => void;

  // 3-pane shell geometry
  leftSidebarOpen: boolean;
  rightSidebarOpen: boolean;
  mobileNavOpen: boolean;
  mobileToolsOpen: boolean;
  rightTab: RightTab;
  terminalDockedBottom: boolean;
  /**
   * Project or workspace the tools were pointed at from a sidebar menu. It
   * holds only while the same session stays focused (see lib/tools-scope.ts).
   */
  toolsScope: ToolsScope | null;
  /**
   * Worktrees picked by hand in the tools header, per project and focused
   * session (see lib/tools-workspace.ts). They belong to this tab.
   */
  toolsPicked: Record<string, string>;
  /** The tools header's worktree choice for the project it shows. */
  pickToolsWorkspace: (projectId: string, workspaceId: string) => void;
  /** Opens a tool for a project/workspace instead of the focused session's. */
  openToolFor: (projectId: string, workspaceId: string, tab: RightTab) => void;
  setLeftSidebarOpen: (open: boolean) => void;
  toggleLeftSidebar: () => void;
  setRightSidebarOpen: (open: boolean) => void;
  toggleRightSidebar: () => void;
  setMobileNavOpen: (open: boolean) => void;
  setMobileToolsOpen: (open: boolean) => void;
  openMobileTool: (tab: RightTab) => void;
  setRightTab: (tab: RightTab) => void;
  /**
   * Shows a tool where this screen has its tools: the right sidebar on
   * desktop, the full-screen sheet below the desktop breakpoint.
   */
  openTool: (tab: RightTab, desktop: boolean) => void;
  /** Opens or closes the tools this screen has (sidebar or sheet). */
  toggleTools: (desktop: boolean) => void;
  setTerminalDockedBottom: (docked: boolean) => void;
  toggleTerminalDockedBottom: () => void;

  // Navigation & per-pane session tabs (see lib/pane-layout.ts)
  mainView: MainView;
  collection: CollectionFilter;
  draftProjectId: string;
  draftWorkspaceId: string;
  layout: PaneLayout;
  /** Session whose title is being edited inline (tab double-click, rename action). */
  renamingKey: string;
  openOverview: () => void;
  openCollection: (kind: CollectionFilter) => void;
  /** Opens the new-session screen; `workspaceId` preselects one of the project's workspaces. */
  openDraftSession: (projectId?: string, workspaceId?: string) => void;
  openProviders: () => void;
  openUsage: () => void;
  /** The diagnostics screen (only offered when the Daemon has `diagnostics-v1`). */
  openDiagnostics: () => void;
  /**
   * The scheduled prompts screen (only offered when the Daemon has
   * `schedule-v1`). With a session key it opens the new-schedule dialog for
   * that session.
   */
  openSchedules: (sessionKey?: string) => void;
  /** Session whose new-schedule dialog the schedules screen opens next ("" none). */
  scheduleFor: string;
  clearScheduleFor: () => void;
  /** Opens the schedules screen with the edit dialog of schedule `id` (from its notice). */
  editSchedule: (id: string) => void;
  /** Schedule whose edit dialog the schedules screen opens next ("" none). */
  scheduleEdit: string;
  clearScheduleEdit: () => void;
  /**
   * Opens a session. Sub-agent sessions open inside their root's tab. A
   * session already shown in a pane is focused there, never duplicated.
   */
  openSession: (key: string, target?: OpenTarget) => void;
  /** Mobile "대화": back to the open tabs, or the draft when none. */
  showConversation: () => void;
  activateTab: (pane: PaneId, key: string) => void;
  closeTab: (key: string) => void;
  closeOtherTabs: (pane: PaneId, key: string) => void;
  closeTabsToRight: (key: string) => void;
  /** Closes every tab of a pane, or of both panes when none is given. */
  closeAllTabs: (pane?: PaneId) => void;
  moveTabToOtherPane: (key: string) => void;
  splitPane: () => void;
  closePane: (pane: PaneId) => void;
  setFocusedPane: (pane: PaneId) => void;
  toggleSplitMode: () => void;
  /** Shows a sub-agent session inside the root's tab (null = 메인). */
  selectSubAgent: (rootKey: string, childKey: string | null) => void;
  startRename: (key: string) => void;
  stopRename: () => void;
  /**
   * Drops persisted keys of sessions missing from an authoritative snapshot.
   * A tab is also let go when its provider has been up with nothing listed
   * for a grace period (see empty-providers.ts); `now` is for tests.
   */
  pruneSessions: (existing: string[], now?: number) => void;
  /**
   * After the first snapshot of a page load: a restored new-session screen
   * whose Project is no longer registered gives way to 전체 프로젝트.
   */
  settleRestoredDraft: (projects: Pick<Project, "id" | "workspaces">[]) => void;

  // Sidebar search, filters, pins & collapse
  sidebarQuery: string;
  sidebarFilter: SidebarFilter;
  collapsedProjects: Record<string, boolean>;
  pinnedSessions: Record<string, boolean>;
  /** Parent sessions whose sub-agent rows are expanded in the sidebar. */
  expandedSessions: Record<string, boolean>;
  /** Last "사이드바에서 보기" request; the sidebar scrolls to and flashes the row. */
  sidebarReveal: { key: string; seq: number } | null;
  /** Unfolds the project and parents of a session and asks the sidebar to show it. */
  revealInSidebar: (key: string) => void;
  setSidebarQuery: (q: string) => void;
  /** Folds or unfolds the given projects in the sidebar. */
  setProjectsCollapsed: (projectIds: string[], collapsed: boolean) => void;
  setSidebarFilter: (f: SidebarFilter) => void;
  toggleProjectCollapsed: (projectId: string) => void;
  togglePinSession: (key: string) => void;
  toggleSessionExpanded: (key: string) => void;

  // The worktree last picked for each project & file/diff jump
  workspaceByProject: Record<string, string>;
  fileTarget: FileFocusTarget | null;
  /** Makes the tools show `workspaceId`, so the panel of that workspace serves the request. */
  jumpToFile: (workspaceId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  clearFileTarget: () => void;

  // Chat quote insertion (e.g. from FilesPanel "@path:L10-L20")
  pendingQuote: { sessionKey: string; text: string; seq: number } | null;
  insertQuote: (sessionKey: string, text: string) => void;
  clearQuote: () => void;

  // Run shell snippet from Markdown code block directly in workspace terminal
  pendingTerminalCommand: { workspaceId: string; command: string; seq: number; at: number } | null;
  /** Refuses (with a toast) a command that has control or bidi characters. */
  runInTerminal: (workspaceId: string, command: string) => void;
  clearTerminalCommand: () => void;
  /** A request for a NEW terminal that starts in a workspace-relative folder ("" = root). */
  pendingTerminalOpen: { workspaceId: string; cwd: string; seq: number; at: number } | null;
  openTerminalIn: (workspaceId: string, cwd: string) => void;
  clearTerminalOpen: () => void;
  /** Drops the tools scope (a sidebar menu pointed the tools somewhere else). */
  clearToolsScope: () => void;

  // Per-session text drafts (in-memory + persisted, bounded LRU)
  drafts: Record<string, string>;
  setDraft: (sessionKey: string, text: string) => void;
  clearDraft: (sessionKey: string) => void;

  // Per-session composer send mode while running ("queue" | "steer")
  runningSendMode: "queue" | "steer";
  setRunningSendMode: (mode: "queue" | "steer") => void;

  // Global modals
  commandPaletteOpen: boolean;
  settingsOpen: boolean;
  attentionOpen: boolean;
  diffReviewOpen: boolean;
  addProjectOpen: boolean;
  projectSettingsId: string | null;
  collaborateSessionKey: string | null;
  /** Which collaboration the dialog starts on. */
  collaborateAction: CollabAction;
  setCommandPaletteOpen: (open: boolean) => void;
  setSettingsOpen: (open: boolean) => void;
  setAttentionOpen: (open: boolean) => void;
  setDiffReviewOpen: (open: boolean) => void;
  setAddProjectOpen: (open: boolean) => void;
  setProjectSettingsId: (projectId: string | null) => void;
  setCollaborateSessionKey: (sessionKey: string | null, action?: CollabAction) => void;
}

let jumpSeq = 0;

const emptyProviders = createEmptyProviderWatch();

const DRAFTS_STORAGE_KEY = "ez-code-drafts-v1";
let draftSaveTimer: number | null = null;

function loadStoredDrafts(): Record<string, string> {
  if (typeof window === "undefined") return {};
  try {
    const raw = window.localStorage.getItem(DRAFTS_STORAGE_KEY);
    if (raw) {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === "object") return parsed as Record<string, string>;
    }
    // Migrate legacy drafts from ez-code-ui-v4 if present
    const legacy = window.localStorage.getItem("ez-code-ui-v4");
    if (legacy) {
      const parsed = JSON.parse(legacy) as { state?: { drafts?: Record<string, string> } };
      if (parsed?.state?.drafts && typeof parsed.state.drafts === "object") {
        // Nothing is stored under the drafts key yet: these count as this
        // tab's edits, so the first save stores them instead of dropping them.
        for (const [key, text] of Object.entries(parsed.state.drafts)) {
          if (typeof text === "string" && text) draftChanges.set(key, text);
        }
        return parsed.state.drafts;
      }
    }
  } catch { /* ignore storage errors */ }
  return {};
}

// What this tab typed or cleared since it last saved (see draft-sync.ts).
const draftChanges = new Map<string, string | null>();

function readStoredDrafts(): Record<string, string> {
  return parseDrafts(window.localStorage.getItem(DRAFTS_STORAGE_KEY));
}

/** Saves this tab's draft edits into what is stored now, other tabs' drafts included. */
function flushDrafts() {
  if (typeof window === "undefined") return;
  if (draftSaveTimer !== null) window.clearTimeout(draftSaveTimer);
  draftSaveTimer = null;
  if (draftChanges.size === 0) return;
  try {
    const stored = readStoredDrafts();
    const merged = applyDraftChanges(stored, draftChanges);
    if (!sameDrafts(stored, merged)) window.localStorage.setItem(DRAFTS_STORAGE_KEY, JSON.stringify(merged));
    draftChanges.clear();
  } catch {
    // Storage is full or unavailable: the edits stay for the next save.
    return;
  }
  adoptStoredDrafts();
}

/** Shows the drafts other tabs stored; what this tab has not saved yet stays on top. */
function adoptStoredDrafts() {
  if (typeof window === "undefined") return;
  let merged: Record<string, string>;
  try {
    // Only a save drops drafts over the limit; showing what is stored does not.
    merged = adoptDraftValues(readStoredDrafts(), draftChanges);
  } catch {
    return;
  }
  if (!sameDrafts(useUI.getState().drafts, merged)) useUI.setState({ drafts: merged });
}

/**
 * Takes over drafts as the Daemon holds them ("" removes one). This is not
 * an edit of this tab: it goes straight into what is stored, where the
 * other tabs of this browser find it.
 */
export function adoptSharedDrafts(changes: ReadonlyMap<string, string>) {
  const fromDaemon = new Map<string, string | null>();
  for (const [key, text] of changes) fromDaemon.set(key, text || null);
  let stored = false;
  if (typeof window !== "undefined") {
    try {
      const before = readStoredDrafts();
      const merged = adoptDraftValues(before, fromDaemon);
      if (!sameDrafts(before, merged)) window.localStorage.setItem(DRAFTS_STORAGE_KEY, JSON.stringify(merged));
      stored = true;
    } catch {
      // Storage is full or unavailable: they are shown from memory.
    }
  }
  if (stored) adoptStoredDrafts();
  else useUI.setState((s) => ({ drafts: adoptDraftValues(s.drafts, fromDaemon) }));
}

/** Takes over pins as the Daemon holds them (false removes one); not a toggle made here. */
export function adoptSharedPins(changes: ReadonlyMap<string, boolean>) {
  useUI.setState((s) => {
    const next = { ...s.pinnedSessions };
    let changed = false;
    for (const [key, pinned] of changes) {
      if (pinned === Boolean(next[key])) continue;
      if (pinned) next[key] = true;
      else delete next[key];
      changed = true;
    }
    return changed ? { pinnedSessions: next } : s;
  });
}

function noteDraftChange(sessionKey: string, text: string | null) {
  // A held first prompt's request ID is stored only while the draft is it,
  // and text put back after an unfollowed queue add is held back as long.
  heldDraftChanged(sessionKey, text ?? "");
  withheldQueueTexts.draftChanged(sessionKey, text ?? "");
  noteSharedEdit("drafts", sessionKey, text === null);
  if (typeof window === "undefined") return;
  // Re-inserting keeps the edits in the order they were made.
  draftChanges.delete(sessionKey);
  draftChanges.set(sessionKey, text);
  if (draftSaveTimer !== null) window.clearTimeout(draftSaveTimer);
  draftSaveTimer = window.setTimeout(flushDrafts, 300);
}

// Every tab stores the whole UI state under one key. Three things keep a tab
// from storing its own copy over another tab's change: it stores only when its
// own stored part changed; it takes over the shared part (pins, preferences)
// as soon as another tab stores it, without storing in turn; and a write
// merges with what is stored (mergeStoredUI), for the moment between another
// tab's write and its storage event reaching this one.
let lastStoredUI: string | null = null;
let adoptingStoredUI = false;
// The stored payload this tab's shared part was last in step with.
let uiBase: string | null = null;

// Storage can be blocked (cookies off) or full. The UI keeps working from
// memory then; what cannot be saved is said once instead of failing every click.
let localStore: StorageLike | null | undefined;
function uiStorage(): StorageLike | null {
  if (localStore === undefined) localStore = safeStorage();
  return localStore;
}
let warnedUnsaved = false;

function storeUI(name: string, value: string) {
  if (name === UI_STORAGE_KEY) {
    if (adoptingStoredUI) {
      lastStoredUI = value;
      return;
    }
    if (value === lastStoredUI) return;
    lastStoredUI = value;
    storeMergedUI(value);
    return;
  }
  storeOrWarn(name, value);
}

function storeMergedUI(value: string) {
  let stored: string | null = null;
  try {
    stored = uiStorage()?.getItem(UI_STORAGE_KEY) ?? null;
  } catch { /* unreadable: this tab's state is stored as it is */ }
  const { payload, adopted } = mergeStoredUI(uiBase, value, stored);
  if (storeOrWarn(UI_STORAGE_KEY, payload)) uiBase = payload;
  if (adopted) adoptUI(adopted);
}

/** Writes one value; a write that fails is said once. */
function storeOrWarn(name: string, value: string): boolean {
  if (trySetItem(uiStorage(), name, value)) return true;
  if (warnedUnsaved) return false;
  warnedUnsaved = true;
  toast("화면 설정을 저장하지 못했습니다", "error", "브라우저 저장소를 쓸 수 없어 새로고침하면 설정이 초기화될 수 있습니다.");
  return false;
}

function adoptStoredUI() {
  if (typeof window === "undefined") return;
  let changes: ReturnType<typeof sharedUIChanges>;
  try {
    const raw = window.localStorage.getItem(UI_STORAGE_KEY);
    changes = sharedUIChanges(useUI.getState(), raw);
    uiBase = raw;
  } catch {
    return;
  }
  if (changes) adoptUI(changes);
}

/** Takes over another tab's shared state without storing it back. */
function adoptUI(changes: Partial<SharedUI>) {
  adoptingStoredUI = true;
  try {
    useUI.setState(changes);
  } finally {
    adoptingStoredUI = false;
  }
}

function defaultReducedMotion(): boolean {
  if (typeof window === "undefined") return false;
  return window.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches ?? false;
}

/** The scope that survives a request aimed at `workspaceId`: its own, or none. */
function scopeFor(scope: ToolsScope | null, workspaceId: string): ToolsScope | null {
  return scope && scope.workspaceId === workspaceId ? scope : null;
}

/** What lib/tools-workspace.ts resolves from, as the two stores are now. */
export function toolsWorkspaceInput(
  s: Pick<UIState, "mainView" | "layout" | "toolsScope" | "toolsPicked" | "workspaceByProject">,
): ToolsWorkspaceInput {
  const app = useAppStore.getState();
  const focusedKey = getFocusedSessionKey(s);
  return {
    projects: app.projects,
    focusedKey,
    session: focusedKey ? app.sessionsByKey[focusedKey] : undefined,
    toolsScope: s.toolsScope,
    picked: s.toolsPicked,
    workspaceByProject: s.workspaceByProject,
  };
}

/**
 * A panel ignores a request for a workspace it is not showing. This makes the
 * tools show the workspace the request is for.
 */
function aimedAt(s: UIState, workspaceId: string): Pick<UIState, "toolsScope" | "toolsPicked"> {
  const aimed = aimToolsAt(toolsWorkspaceInput(s), workspaceId);
  return { toolsScope: aimed.toolsScope, toolsPicked: aimed.picked };
}

export const useUI = create<UIState>()(
  persist(
    (set, get) => ({
      theme: "system",
      reducedMotion: defaultReducedMotion(),
      desktopNotifications: false,
      setTheme: (theme) => set({ theme }),
      setReducedMotion: (reducedMotion) => set({ reducedMotion }),
      setDesktopNotifications: (desktopNotifications) => set({ desktopNotifications }),

      leftSidebarOpen: true,
      rightSidebarOpen: false,
      mobileNavOpen: false,
      mobileToolsOpen: false,
      rightTab: "files",
      terminalDockedBottom: false,
      toolsScope: null,
      toolsPicked: {},
      pickToolsWorkspace: (projectId, workspaceId) =>
        set((s) => {
          const input = toolsWorkspaceInput(s);
          const scope = activeToolsScope(s.toolsScope, input.focusedKey);
          return {
            // A menu's pointer at this project wins over a pick, so it moves with the choice.
            toolsScope: scope && scope.projectId === projectId ? { ...scope, workspaceId } : s.toolsScope,
            toolsPicked: withToolsPick(s.toolsPicked, toolsPickKey(projectId, input.session?.key ?? ""), workspaceId),
            workspaceByProject: { ...s.workspaceByProject, [projectId]: workspaceId },
          };
        }),
      openToolFor: (projectId, workspaceId, tab) =>
        set((s) => ({
          toolsScope: { projectId, workspaceId, forKey: getFocusedSessionKey(s) },
          rightTab: s.terminalDockedBottom && tab === "terminal" ? s.rightTab : tab,
          rightSidebarOpen: s.terminalDockedBottom && tab === "terminal" ? s.rightSidebarOpen : true,
          mobileToolsOpen: true,
          mobileNavOpen: false,
        })),
      setLeftSidebarOpen: (leftSidebarOpen) => set({ leftSidebarOpen }),
      toggleLeftSidebar: () => set((s) => ({ leftSidebarOpen: !s.leftSidebarOpen })),
      setRightSidebarOpen: (rightSidebarOpen) => set({ rightSidebarOpen }),
      toggleRightSidebar: () => set((s) => ({ rightSidebarOpen: !s.rightSidebarOpen })),
      setMobileNavOpen: (mobileNavOpen) => set({ mobileNavOpen }),
      setMobileToolsOpen: (mobileToolsOpen) => set({ mobileToolsOpen }),
      openMobileTool: (rightTab) => set({ rightTab, mobileToolsOpen: true, mobileNavOpen: false }),
      setRightTab: (rightTab) => set({ rightTab, rightSidebarOpen: true }),
      openTool: (tab, desktop) =>
        set((s) => {
          if (!desktop) return { rightTab: tab, mobileToolsOpen: true, mobileNavOpen: false };
          // The bottom dock is showing the terminal already.
          if (tab === "terminal" && s.terminalDockedBottom) return s;
          return { rightTab: tab, rightSidebarOpen: true };
        }),
      toggleTools: (desktop) =>
        set((s) => (desktop ? { rightSidebarOpen: !s.rightSidebarOpen } : { mobileToolsOpen: !s.mobileToolsOpen, mobileNavOpen: false })),
      setTerminalDockedBottom: (terminalDockedBottom) => set({ terminalDockedBottom }),
      toggleTerminalDockedBottom: () =>
        set((s) => {
          const next = !s.terminalDockedBottom;
          return {
            terminalDockedBottom: next,
            rightTab: !next ? "terminal" : s.rightTab === "terminal" ? "files" : s.rightTab,
          };
        }),

      mainView: "overview",
      collection: "running",
      draftProjectId: "",
      draftWorkspaceId: "",
      layout: EMPTY_LAYOUT,
      renamingKey: "",

      openOverview: () => set({ mainView: "overview", mobileNavOpen: false, mobileToolsOpen: false }),
      openCollection: (collection) => set({ mainView: "collection", collection, mobileNavOpen: false, mobileToolsOpen: false }),
      openDraftSession: (projectId, workspaceId) =>
        set((s) => ({
          mainView: "draft",
          draftProjectId: projectId !== undefined ? projectId : s.draftProjectId,
          draftWorkspaceId: workspaceId ?? "",
          mobileNavOpen: false,
          mobileToolsOpen: false,
        })),
      openProviders: () => set({ mainView: "providers", settingsOpen: false, mobileNavOpen: false, mobileToolsOpen: false }),
      openUsage: () => set({ mainView: "usage", mobileNavOpen: false, mobileToolsOpen: false }),
      openDiagnostics: () => set({ mainView: "diagnostics", mobileNavOpen: false, mobileToolsOpen: false }),
      scheduleFor: "",
      openSchedules: (sessionKey) =>
        set({ mainView: "schedules", scheduleFor: sessionKey ?? "", mobileNavOpen: false, mobileToolsOpen: false }),
      clearScheduleFor: () => set({ scheduleFor: "" }),
      scheduleEdit: "",
      editSchedule: (id) =>
        set({ mainView: "schedules", scheduleEdit: id, scheduleFor: "", attentionOpen: false, mobileNavOpen: false, mobileToolsOpen: false }),
      clearScheduleEdit: () => set({ scheduleEdit: "" }),

      openSession: (key, target) =>
        set((s) => {
          if (!key) return s;
          const forest = getSessionForest(useAppStore.getState().sessions);
          const root = forest.rootOf(key);
          const layout = openTab(s.layout, root, { target, child: root === key ? null : key });
          return { mainView: "session", layout, mobileNavOpen: false };
        }),
      showConversation: () =>
        set((s) =>
          s.layout.left.tabs.length > 0
            ? { mainView: "session", mobileNavOpen: false, mobileToolsOpen: false }
            : { mainView: "draft", mobileNavOpen: false, mobileToolsOpen: false },
        ),
      activateTab: (pane, key) => set((s) => ({ layout: activateTabIn(s.layout, pane, key), mainView: "session" })),
      closeTab: (key) =>
        set((s) => {
          const layout = closeTabIn(s.layout, key);
          if (layout === s.layout) return s;
          const empty = layout.left.tabs.length === 0;
          return { layout, mainView: empty && s.mainView === "session" ? "overview" : s.mainView };
        }),
      closeOtherTabs: (pane, key) => set((s) => ({ layout: closeOtherTabsIn(s.layout, pane, key) })),
      closeTabsToRight: (key) => set((s) => ({ layout: closeTabsToRightIn(s.layout, key) })),
      closeAllTabs: (pane) =>
        set((s) => {
          const layout = closeAllTabsIn(s.layout, pane);
          const empty = layout.left.tabs.length === 0;
          return { layout, mainView: empty && s.mainView === "session" ? "overview" : s.mainView };
        }),
      moveTabToOtherPane: (key) => set((s) => ({ layout: moveTabIn(s.layout, key), mainView: "session" })),
      splitPane: () => set((s) => ({ layout: splitPaneIn(s.layout, splitCandidate(s.layout)), mainView: "session" })),
      closePane: (pane) => set((s) => ({ layout: closePaneIn(s.layout, pane) })),
      setFocusedPane: (pane) =>
        set((s) => {
          const layout = focusPane(s.layout, pane);
          return layout === s.layout ? s : { layout };
        }),
      toggleSplitMode: () =>
        set((s) => {
          if (s.mainView !== "session") return s;
          return { layout: toggleSplit(s.layout, splitCandidate(s.layout)) };
        }),
      selectSubAgent: (rootKey, childKey) => set((s) => ({ layout: selectView(s.layout, rootKey, childKey) })),
      startRename: (key) => set({ renamingKey: key }),
      stopRename: () => set({ renamingKey: "" }),
      pruneSessions: (existing, now = Date.now()) => {
        // Runs on every session update. persist writes localStorage on every
        // set() call, so compute first and only set when something changed.
        const s = get();
        const known = new Set(existing);
        const { sessions, providers } = useAppStore.getState();
        // An empty list is no snapshot to prune by. The one thing it can still
        // tell: a provider that stays up and lists nothing has no session.
        // The wait belongs to an open tab, not to the provider: one that has
        // been empty for an hour must not cost the tab of its first session,
        // seen unlisted once in an answer older than the session, its grace.
        const tabbed = new Set(allTabs(s.layout).map(providerOfSessionKey));
        const emptied = emptyProviders.observe(
          providers.filter((p) => tabbed.has(p.id)),
          new Set(existing.map(providerOfSessionKey)),
          now,
        );
        // A provider whose rows have not arrived yet (for example an invalid
        // cached summary right after a Daemon restart) keeps its keys until it
        // has listed; keys of unregistered providers are dropped. A key the
        // Daemon reported removed is gone in any case, so a provider left with
        // no sessions does not keep a ghost tab.
        forgetRemovedSessions(known);
        const registered = new Set(providers.map((p) => p.id));
        // Gone for certain, whatever the list holds: the Daemon reported the
        // removal, or the session's provider is no longer registered.
        const surelyGone = (k: string) => !known.has(k) && (wasSessionRemoved(k) || !registered.has(providerOfSessionKey(k)));
        if (existing.length === 0 && emptied.size === 0 && !allTabs(s.layout).some(surelyGone)) {
          // Nothing to prune by, but a session view with no tab has nothing to
          // show. This is the one thing an empty list may still decide, and it
          // is decided by the tabs, not by the list: tabs survive a snapshot
          // that was empty only because the providers were still listing.
          if (s.mainView === "session" && s.layout.left.tabs.length === 0) set({ mainView: "overview" });
          return;
        }
        const exists = sessionSurvival(existing, registered);
        // A tab is held for a provider that may still be listing, not for one
        // that has had its time. Pins and unfolded rows are kept either way.
        const held = (k: string) => known.has(k) || !emptied.has(providerOfSessionKey(k));
        // With an empty list exists() holds exactly the definite rules above:
        // no provider has listed, so only a removal or an unregistered
        // provider closes a tab here; a merely missing session waits for held().
        const open = (k: string) => exists(k) && held(k);
        const forest = getSessionForest(sessions);
        const pruned = retainViews(
          rehomeTabs(pruneLayout(s.layout, open), (k) => (known.has(k) ? forest.rootOf(k) : k)),
          (child, root) => !known.has(child) || forest.rootOf(child) === root,
        );
        const layout = JSON.stringify(pruned) === JSON.stringify(s.layout) ? s.layout : pruned;
        const keep = (flags: Record<string, boolean>) => {
          const next: Record<string, boolean> = {};
          let changed = false;
          for (const k of Object.keys(flags)) {
            if (exists(k)) next[k] = true;
            else changed = true;
          }
          return changed ? next : flags;
        };
        const pinnedSessions = existing.length === 0 ? s.pinnedSessions : keep(s.pinnedSessions);
        const expandedSessions = existing.length === 0 ? s.expandedSessions : keep(s.expandedSessions);
        const mainView = layout.left.tabs.length === 0 && s.mainView === "session" ? "overview" : s.mainView;
        if (
          layout === s.layout &&
          pinnedSessions === s.pinnedSessions &&
          expandedSessions === s.expandedSessions &&
          mainView === s.mainView
        ) {
          return;
        }
        set({ layout, pinnedSessions, expandedSessions, mainView });
      },
      settleRestoredDraft: (projects) =>
        set((s) => {
          if (s.mainView !== "draft" || !s.draftProjectId) return s;
          const project = projects.find((p) => p.id === s.draftProjectId);
          if (!project) return { mainView: "overview", draftProjectId: "", draftWorkspaceId: "" };
          if (s.draftWorkspaceId && !project.workspaces.some((w) => w.id === s.draftWorkspaceId)) return { draftWorkspaceId: "" };
          return s;
        }),

      sidebarQuery: "",
      sidebarFilter: "all",
      collapsedProjects: {},
      pinnedSessions: {},
      expandedSessions: {},
      sidebarReveal: null,
      revealInSidebar: (key) =>
        set((s) => {
          const { sessions, sessionsByKey } = useAppStore.getState();
          const session = sessionsByKey[key];
          if (!session) return s;
          const expandedSessions = { ...s.expandedSessions };
          for (const a of getSessionForest(sessions).ancestors(key)) expandedSessions[a] = true;
          // The user's own search and archive filter stay as they set them; the
          // sidebar says so when the row is hidden by one of them.
          return {
            collapsedProjects: { ...s.collapsedProjects, [session.project]: false },
            expandedSessions,
            leftSidebarOpen: true,
            // The drawer exists only below the desktop breakpoint.
            mobileNavOpen: !window.matchMedia("(min-width: 768px)").matches,
            sidebarReveal: { key, seq: ++jumpSeq },
          };
        }),
      setSidebarQuery: (sidebarQuery) => set({ sidebarQuery }),
      setProjectsCollapsed: (projectIds, collapsed) =>
        set((s) => {
          const next = { ...s.collapsedProjects };
          for (const id of projectIds) {
            if (collapsed) next[id] = true;
            else delete next[id];
          }
          return { collapsedProjects: next };
        }),
      setSidebarFilter: (sidebarFilter) => set({ sidebarFilter }),
      toggleProjectCollapsed: (projectId) =>
        set((s) => ({
          collapsedProjects: { ...s.collapsedProjects, [projectId]: !s.collapsedProjects[projectId] },
        })),
      togglePinSession: (key) => {
        set((s) => {
          const next = { ...s.pinnedSessions };
          if (next[key]) delete next[key];
          else next[key] = true;
          return { pinnedSessions: next };
        });
        noteSharedEdit("pins", key);
      },
      toggleSessionExpanded: (key) =>
        set((s) => {
          const next = { ...s.expandedSessions };
          if (next[key]) delete next[key];
          else next[key] = true;
          return { expandedSessions: next };
        }),

      workspaceByProject: {},

      fileTarget: null,
      jumpToFile: (workspaceId, path, opts) =>
        set((s) => ({
          fileTarget: { workspaceId, path, line: opts?.line, diff: opts?.diff, seq: ++jumpSeq },
          ...aimedAt(s, workspaceId),
          rightTab: opts?.diff ? "git" : "files",
          rightSidebarOpen: true,
          mobileToolsOpen: true,
        })),
      clearFileTarget: () => set({ fileTarget: null }),

      pendingQuote: null,
      insertQuote: (sessionKey, text) =>
        set({ pendingQuote: { sessionKey, text, seq: ++jumpSeq } }),
      clearQuote: () => set({ pendingQuote: null }),

      pendingTerminalCommand: null,
      runInTerminal: (workspaceId, rawCommand) => {
        const command = normalizeCommand(rawCommand);
        const refusal = commandRefusal(command);
        if (refusal) {
          toast("터미널에서 실행하지 않았습니다", "error", refusal);
          return;
        }
        set((s) => ({
          pendingTerminalCommand: { workspaceId, command, seq: ++jumpSeq, at: Date.now() },
          ...aimedAt(s, workspaceId),
          rightTab: s.terminalDockedBottom ? s.rightTab : "terminal",
          rightSidebarOpen: s.terminalDockedBottom ? s.rightSidebarOpen : true,
          mobileToolsOpen: true,
        }));
      },
      clearTerminalCommand: () => set({ pendingTerminalCommand: null }),
      pendingTerminalOpen: null,
      openTerminalIn: (workspaceId, cwd) =>
        set((s) => {
          // The request is for this workspace's terminal: scope the tools to it, so a
          // bottom dock that follows the focused session's workspace still serves it.
          const project = useAppStore.getState().projects.find((p) => p.workspaces.some((w) => w.id === workspaceId));
          return {
            pendingTerminalOpen: { workspaceId, cwd, seq: ++jumpSeq, at: Date.now() },
            toolsScope: project ? { projectId: project.id, workspaceId, forKey: getFocusedSessionKey(s) } : scopeFor(s.toolsScope, workspaceId),
            rightTab: s.terminalDockedBottom ? s.rightTab : "terminal",
            rightSidebarOpen: s.terminalDockedBottom ? s.rightSidebarOpen : true,
            mobileToolsOpen: true,
          };
        }),
      clearTerminalOpen: () => set({ pendingTerminalOpen: null }),
      clearToolsScope: () => set((s) => (s.toolsScope ? { toolsScope: null } : s)),

      drafts: loadStoredDrafts(),
      setDraft: (sessionKey, text) =>
        set((s) => {
          const next = { ...s.drafts };
          // Always delete first so re-inserting refreshes MRU order (true LRU eviction).
          delete next[sessionKey];
          if (text) {
            next[sessionKey] = text;
            const keys = Object.keys(next);
            if (keys.length > DRAFT_LIMIT) {
              delete next[keys[0]];
            }
          }
          noteDraftChange(sessionKey, text || null);
          return { drafts: next };
        }),
      clearDraft: (sessionKey) =>
        set((s) => {
          // Noted even when this tab holds no draft: another tab may have stored one.
          noteDraftChange(sessionKey, null);
          if (!(sessionKey in s.drafts)) return s;
          const next = { ...s.drafts };
          delete next[sessionKey];
          return { drafts: next };
        }),

      runningSendMode: "queue",
      setRunningSendMode: (runningSendMode) => set({ runningSendMode }),

      commandPaletteOpen: false,
      settingsOpen: false,
      attentionOpen: false,
      diffReviewOpen: false,
      addProjectOpen: false,
      projectSettingsId: null,
      collaborateSessionKey: null,
      collaborateAction: "review",
      setCommandPaletteOpen: (commandPaletteOpen) => set({ commandPaletteOpen }),
      setSettingsOpen: (settingsOpen) => set({ settingsOpen }),
      setAttentionOpen: (attentionOpen) => set({ attentionOpen }),
      setDiffReviewOpen: (diffReviewOpen) => set({ diffReviewOpen }),
      setAddProjectOpen: (addProjectOpen) => set({ addProjectOpen }),
      setProjectSettingsId: (projectSettingsId) => set({ projectSettingsId }),
      setCollaborateSessionKey: (collaborateSessionKey, action) => set({ collaborateSessionKey, collaborateAction: action ?? "review" }),
    }),
    {
      name: UI_STORAGE_KEY,
      version: UI_STORAGE_VERSION,
      storage: createJSONStorage(() => ({
        getItem: (name) => {
          const storage = uiStorage();
          if (!storage) return null;
          try {
            if (name !== UI_STORAGE_KEY) return storage.getItem(name);
            uiBase = readPersistedUI(storage);
            return uiBase;
          } catch {
            return null;
          }
        },
        setItem: storeUI,
        removeItem: (name) => {
          try {
            uiStorage()?.removeItem?.(name);
          } catch { /* nothing stored, nothing to remove */ }
        },
      })),
      migrate: (persisted, version) => migratePersistedUI(persisted, version) as unknown as UIState,
      merge: (persisted, current) => ({ ...current, ...(migratePersistedUI(persisted, UI_STORAGE_VERSION) as Partial<UIState>) }),
      partialize: (s): PersistedUI => ({
        theme: s.theme,
        reducedMotion: s.reducedMotion,
        desktopNotifications: s.desktopNotifications,
        leftSidebarOpen: s.leftSidebarOpen,
        rightSidebarOpen: s.rightSidebarOpen,
        rightTab: s.rightTab,
        terminalDockedBottom: s.terminalDockedBottom,
        // What a reload comes back to: the last session, or the new-session
        // screen of a Project. Every other screen starts on 전체 프로젝트, so
        // an older web reading this after a rollback never meets a screen it
        // does not know (사용량, 진단).
        mainView: s.mainView === "session" ? "session" : s.mainView === "draft" && s.draftProjectId ? "draft" : "overview",
        ...(s.mainView === "draft" && s.draftProjectId ? { draftProjectId: s.draftProjectId, draftWorkspaceId: s.draftWorkspaceId } : {}),
        layout: s.layout,
        collapsedProjects: s.collapsedProjects,
        pinnedSessions: s.pinnedSessions,
        expandedSessions: s.expandedSessions,
        workspaceByProject: s.workspaceByProject,
        runningSendMode: s.runningSendMode,
      }),
    },
  ),
);

// Another tab stored something (`storage` fires only in the other tabs), or
// this tab is looked at again: take over what is shared. Storage is read
// again each time; the event's own value may already be out of date.
if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
  window.addEventListener("storage", (e) => {
    if (e.key === UI_STORAGE_KEY || e.key === null) adoptStoredUI();
    if (e.key === DRAFTS_STORAGE_KEY || e.key === null) adoptStoredDrafts();
  });
  window.addEventListener("focus", () => {
    adoptStoredUI();
    adoptStoredDrafts();
  });
  // A draft typed within the last 300 ms is saved before the page goes away.
  window.addEventListener("pagehide", flushDrafts);
  if (typeof document !== "undefined") {
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "hidden") {
        flushDrafts();
        return;
      }
      adoptStoredUI();
      adoptStoredDrafts();
    });
  }
}

/** The session "옆으로 분할" would open beside a single tab ("" when none). */
// Composer memory never evicts a session that is open in a pane (as a tab or
// as the sub-agent shown in one).
setOpenSessionCheck((key) => {
  const { layout } = useUI.getState();
  return paneOf(layout, key) !== null || Object.values(layout.views).includes(key);
});

export function splitCandidateKey(layout: PaneLayout): string {
  return layout.left.tabs.length === 1 && !layout.right ? splitCandidate(layout) : "";
}

function splitCandidate(layout: PaneLayout): string {
  const { sessions, sessionsByKey } = useAppStore.getState();
  const forest = getSessionForest(sessions);
  const ordered = forest.roots.filter((r) => !r.archived).map((r) => r.key);
  return pickSplitCandidate(layout, ordered, (k) => Boolean(sessionsByKey[k]) && forest.rootOf(k) === k && !sessionsByKey[k].archived);
}

export function canSplitFocused(layout: PaneLayout): boolean {
  return canSplitLayout(layout, splitCandidate(layout));
}

/** The session shown in the focused pane (a sub-agent when one is selected). */
export function getFocusedSessionKey(s: Pick<UIState, "mainView" | "layout">): string {
  if (s.mainView !== "session") return "";
  return focusedView(s.layout);
}

export function applyDocumentPreferences(theme: ThemeMode, reducedMotion: boolean) {
  const root = document.documentElement;
  const resolved =
    theme === "system"
      ? window.matchMedia?.("(prefers-color-scheme: light)")?.matches
        ? "light"
        : "dark"
      : theme;
  root.dataset.theme = resolved;
  if (reducedMotion) {
    root.dataset.motion = "reduced";
  } else {
    delete root.dataset.motion;
  }
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) {
    meta.setAttribute("content", resolved === "light" ? "#f8f7f4" : "#0c0c0e");
  }
}
