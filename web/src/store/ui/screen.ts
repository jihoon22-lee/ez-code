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
} from "../../lib/pane-layout";
import { getSessionForest } from "../../lib/session-forest";
import type { ProjectPart, SettingsPart } from "../../lib/settings-parts";
import type { Project } from "../../lib/types";
import { useAppStore } from "../app-store";
import { createEmptyProviderWatch } from "../empty-providers";
import { forgetRemovedSessions, providerOfSessionKey, sessionSurvival, wasSessionRemoved } from "../removed-sessions";
import { COVERS_CLOSED, SESSION_COVERS_CLOSED } from "./panels";
import { sessionFlagsKept } from "./shared-preferences";
import type { UISlice } from "./state";

// Read by the panels too; it lives apart so that panels.ts and this file do not import each other.
export { getFocusedSessionKey } from "./focused-session";

export type MainView = "overview" | "session" | "draft" | "providers" | "collection" | "usage" | "diagnostics" | "schedules" | "work" | "settings" | "project";
/** "running": at work or waiting; "review": ended, to be looked at. */
export type CollectionFilter = "running" | "attention" | "review";

/** What the usage screen counts. */
export interface UsageScope {
  /** One session, with its sub-agents. */
  session?: string;
  /** Otherwise these Projects; all when there is none. */
  projects: string[];
  /** It was opened about the budget, which then stands on top. */
  budget?: boolean;
}

/**
 * What this tab shows: the screen, and the session tabs of its panes (see
 * lib/pane-layout.ts). A change of the screen closes the phone's drawers
 * (panels) and the dialog with the requests; it never touches the list filters.
 */
export interface ScreenSlice {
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
  /**
   * Opens the new-session screen. Asked for with a Project it begins anew
   * there, in the folder `workspaceId` when one is named. What was chosen on
   * an open one stays if it is asked for without a place, or for a text that
   * was put into the draft of its own Project: `caret` is where that begins.
   */
  openDraftSession: (projectId?: string, workspaceId?: string, caret?: number) => void;
  /** Counts the new-session screens that began anew. */
  draftRound: number;
  /** The last time that screen was asked for: its field takes the focus, with the caret there. */
  draftAsked: { caret?: number };
  /** The Provider screen; with an ID, at that Provider. */
  openProviders: (id?: string) => void;
  /** The one that screen was last opened for ("" none). */
  providerShown: { id: string };
  /** Opens the Provider screen with the edit dialog of Provider `id`. */
  editProvider: (id: string) => void;
  /** Provider whose edit dialog that screen opens next ("" none). */
  providerEdit: string;
  clearProviderEdit: () => void;
  /** The usage screen, of everything unless told otherwise. */
  openUsage: (of?: Partial<UsageScope>) => void;
  usageOf: UsageScope;
  /** The diagnostics screen. */
  openDiagnostics: () => void;
  /** The app's settings, at a part of them; without one, where they begin. */
  openSettings: (part?: SettingsPart) => void;
  settingsPart: SettingsPart | "";
  /** The settings of a Project. */
  openProjectSettings: (project: string, part?: ProjectPart) => void;
  projectShown: { id: string; part: ProjectPart | "" };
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
}

const emptyProviders = createEmptyProviderWatch();

export const createScreenSlice: UISlice<ScreenSlice> = (set, get) => ({
  mainView: "overview",
  collection: "running",
  draftProjectId: "",
  draftWorkspaceId: "",
  layout: EMPTY_LAYOUT,
  renamingKey: "",

  openOverview: () => set({ mainView: "overview", ...COVERS_CLOSED }),
  openCollection: (collection) => set({ mainView: "collection", collection, ...COVERS_CLOSED }),
  draftRound: 0,
  draftAsked: {},
  openDraftSession: (projectId, workspaceId, caret) =>
    set((s) => {
      const named = projectId !== undefined && (caret === undefined || projectId !== s.draftProjectId);
      const anew = named || s.mainView !== "draft";
      return {
        mainView: "draft",
        draftProjectId: projectId ?? s.draftProjectId,
        draftWorkspaceId: workspaceId ?? (anew ? "" : s.draftWorkspaceId),
        draftRound: anew ? s.draftRound + 1 : s.draftRound,
        draftAsked: { caret },
        ...COVERS_CLOSED,
      };
    }),
  providerShown: { id: "" },
  openProviders: (id = "") => set({ mainView: "providers", providerShown: { id }, ...COVERS_CLOSED }),
  providerEdit: "",
  editProvider: (id) => set({ mainView: "providers", providerShown: { id: "" }, providerEdit: id, ...COVERS_CLOSED }),
  clearProviderEdit: () => set({ providerEdit: "" }),
  usageOf: { projects: [] },
  openUsage: (of) => set({ mainView: "usage", usageOf: { projects: [], ...of }, ...COVERS_CLOSED }),
  openDiagnostics: () => set({ mainView: "diagnostics", ...COVERS_CLOSED }),
  settingsPart: "",
  openSettings: (part) => set({ mainView: "settings", settingsPart: part ?? "", ...COVERS_CLOSED }),
  projectShown: { id: "", part: "" },
  openProjectSettings: (id, part) => set({ mainView: "project", projectShown: { id, part: part ?? "" }, ...COVERS_CLOSED }),
  scheduleFor: "",
  openSchedules: (sessionKey) =>
    set({ mainView: "schedules", scheduleFor: sessionKey ?? "", ...COVERS_CLOSED }),
  clearScheduleFor: () => set({ scheduleFor: "" }),
  scheduleEdit: "",
  editSchedule: (id) =>
    set({ mainView: "schedules", scheduleEdit: id, scheduleFor: "", ...COVERS_CLOSED }),
  clearScheduleEdit: () => set({ scheduleEdit: "" }),

  openSession: (key, target) =>
    set((s) => {
      if (!key) return s;
      const forest = getSessionForest(useAppStore.getState().listed);
      const root = forest.rootOf(key);
      const layout = openTab(s.layout, root, { target, child: root === key ? null : key });
      return { mainView: "session", layout, ...SESSION_COVERS_CLOSED };
    }),
  showConversation: () =>
    set((s) =>
      s.layout.left.tabs.length > 0
        ? { mainView: "session", ...COVERS_CLOSED }
        : { mainView: "draft", ...COVERS_CLOSED },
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
  moveTabToOtherPane: (key) => set((s) => ({ layout: moveTabIn(s.layout, key), mainView: "session", ...SESSION_COVERS_CLOSED })),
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
    const { listed, providers } = useAppStore.getState();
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
    const forest = getSessionForest(listed);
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
});

/** The session "옆으로 분할" would open beside a single tab ("" when none). */
export function splitCandidateKey(layout: PaneLayout): string {
  return layout.left.tabs.length === 1 && !layout.right ? splitCandidate(layout) : "";
}

function splitCandidate(layout: PaneLayout): string {
  const { listed, sessionsByKey } = useAppStore.getState();
  const forest = getSessionForest(listed);
  const ordered = forest.roots.filter((r) => !r.archived).map((r) => r.key);
  return pickSplitCandidate(layout, ordered, (k) => Boolean(sessionsByKey[k]) && forest.rootOf(k) === k && !sessionsByKey[k].archived);
}

export function canSplitFocused(layout: PaneLayout): boolean {
  return canSplitLayout(layout, splitCandidate(layout));
}
