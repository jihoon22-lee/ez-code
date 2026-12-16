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
import { migratePersistedUI, UI_STORAGE_KEY, UI_STORAGE_VERSION, type PersistedUI } from "../lib/ui-persist";
import { commandRefusal, normalizeCommand } from "../lib/terminal-command";
import { useAppStore } from "./app-store";
import { toast } from "./toast-store";
import { setOpenSessionCheck } from "./composer-memory";
import { createEmptyProviderWatch } from "./empty-providers";
import { forgetRemovedSessions, providerOfSessionKey, sessionSurvival, wasSessionRemoved } from "./removed-sessions";
import { createDialogsSlice } from "./ui/dialogs";
import { adoptStoredDrafts, createDraftsSlice, DRAFTS_STORAGE_KEY, flushDrafts } from "./ui/drafts";
import { createListFiltersSlice } from "./ui/list-filters";
import { aimedAt, createPanelsSlice, scopedTo, sidebarShown, toolShown } from "./ui/panels";
import {
  adoptStoredUI,
  createSharedPreferencesSlice,
  sessionFlagsKept,
  uiStateStorage,
  unfoldedFor,
} from "./ui/shared-preferences";
import type { UIState } from "./ui/state";

export type { CollabAction } from "./ui/dialogs";
export { adoptSharedDrafts } from "./ui/drafts";
export type { SidebarFilter } from "./ui/list-filters";
export { toolsWorkspaceInput, type RightTab } from "./ui/panels";
export { getFocusedSessionKey } from "./ui/screen";
export { adoptSharedPins, applyDocumentPreferences, type ThemeMode } from "./ui/shared-preferences";

export type MainView = "overview" | "session" | "draft" | "providers" | "collection" | "usage" | "diagnostics" | "schedules";
export type CollectionFilter = "running" | "attention" | "pinned";

export interface FileFocusTarget {
  workspaceId: string;
  path: string;
  line?: number;
  diff?: boolean;
  seq: number;
}

/** The concerns not yet in a slice of their own (see ui/). */
export interface UIRest {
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

  // Sidebar reveal
  /** Last "사이드바에서 보기" request; the sidebar scrolls to and flashes the row. */
  sidebarReveal: { key: string; seq: number } | null;
  /** Unfolds the project and parents of a session and asks the sidebar to show it. */
  revealInSidebar: (key: string) => void;

  // File/diff jump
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
}

let jumpSeq = 0;

const emptyProviders = createEmptyProviderWatch();

export const useUI = create<UIState>()(
  persist(
    (set, get, api) => ({
      ...createSharedPreferencesSlice(set, get, api),
      ...createPanelsSlice(set, get, api),
      ...createDialogsSlice(set, get, api),
      ...createListFiltersSlice(set, get, api),
      ...createDraftsSlice(set, get, api),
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
        // Crossing (shared preferences): pins and unfolded rows of gone sessions go too.
        const { pinnedSessions, expandedSessions } =
          existing.length === 0 ? { pinnedSessions: s.pinnedSessions, expandedSessions: s.expandedSessions } : sessionFlagsKept(s, exists);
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

      sidebarReveal: null,
      revealInSidebar: (key) =>
        set((s) => {
          const { sessions, sessionsByKey } = useAppStore.getState();
          const session = sessionsByKey[key];
          if (!session) return s;
          // The user's own search and archive filter stay as they set them; the
          // sidebar says so when the row is hidden by one of them.
          return {
            ...unfoldedFor(s, session.project, getSessionForest(sessions).ancestors(key)),
            ...sidebarShown(),
            sidebarReveal: { key, seq: ++jumpSeq },
          };
        }),
      fileTarget: null,
      jumpToFile: (workspaceId, path, opts) =>
        set((s) => ({
          fileTarget: { workspaceId, path, line: opts?.line, diff: opts?.diff, seq: ++jumpSeq },
          ...aimedAt(s, workspaceId),
          ...toolShown(s, opts?.diff ? "git" : "files"),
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
          ...toolShown(s, "terminal"),
        }));
      },
      clearTerminalCommand: () => set({ pendingTerminalCommand: null }),
      pendingTerminalOpen: null,
      openTerminalIn: (workspaceId, cwd) =>
        set((s) => ({
          pendingTerminalOpen: { workspaceId, cwd, seq: ++jumpSeq, at: Date.now() },
          // The request is for this workspace's terminal: the tools are scoped to it.
          ...scopedTo(s, workspaceId),
          ...toolShown(s, "terminal"),
        })),
      clearTerminalOpen: () => set({ pendingTerminalOpen: null }),
    }),
    {
      name: UI_STORAGE_KEY,
      version: UI_STORAGE_VERSION,
      storage: createJSONStorage(() => uiStateStorage),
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

