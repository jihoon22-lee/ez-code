import { create } from "zustand";
import { persist } from "zustand/middleware";

export type ThemeMode = "system" | "dark" | "light";
export type RightTab = "files" | "git" | "github" | "usage" | "extensions" | "terminal";
export type MainView = "overview" | "session" | "draft" | "providers" | "collection";
export type CollectionFilter = "running" | "attention" | "pinned";
export type SidebarFilter = "all" | "archived";
export type FocusedPane = "left" | "right";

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
  setLeftSidebarOpen: (open: boolean) => void;
  toggleLeftSidebar: () => void;
  setRightSidebarOpen: (open: boolean) => void;
  toggleRightSidebar: () => void;
  setMobileNavOpen: (open: boolean) => void;
  setMobileToolsOpen: (open: boolean) => void;
  openMobileTool: (tab: RightTab) => void;
  setRightTab: (tab: RightTab) => void;
  setTerminalDockedBottom: (docked: boolean) => void;
  toggleTerminalDockedBottom: () => void;

  // Navigation & split-pane sessions
  mainView: MainView;
  collection: CollectionFilter;
  draftProjectId: string;
  openTabs: string[];
  splitMode: boolean;
  focusedPane: FocusedPane;
  activeSessionLeft: string;
  activeSessionRight: string;
  openOverview: () => void;
  openCollection: (kind: CollectionFilter) => void;
  openDraftSession: (projectId?: string) => void;
  openProviders: () => void;
  openSession: (key: string, pane?: FocusedPane) => void;
  closeTab: (key: string) => void;
  setFocusedPane: (pane: FocusedPane) => void;
  toggleSplitMode: () => void;

  // Sidebar search, filters, pins & collapse
  sidebarQuery: string;
  sidebarFilter: SidebarFilter;
  collapsedProjects: Record<string, boolean>;
  pinnedSessions: Record<string, boolean>;
  setSidebarQuery: (q: string) => void;
  setSidebarFilter: (f: SidebarFilter) => void;
  toggleProjectCollapsed: (projectId: string) => void;
  togglePinSession: (key: string) => void;

  // Right sidebar workspace override & file/diff jump
  workspaceByProject: Record<string, string>;
  setProjectWorkspace: (projectId: string, workspaceId: string) => void;
  fileTarget: FileFocusTarget | null;
  jumpToFile: (workspaceId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  clearFileTarget: () => void;

  // Chat quote insertion (e.g. from FilesPanel "@path:L10-L20")
  pendingQuote: { sessionKey: string; text: string; seq: number } | null;
  insertQuote: (sessionKey: string, text: string) => void;
  clearQuote: () => void;

  // Run shell snippet from Markdown code block directly in workspace terminal
  pendingTerminalCommand: { workspaceId: string; command: string; seq: number } | null;
  runInTerminal: (workspaceId: string, command: string) => void;
  clearTerminalCommand: () => void;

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
  newSessionProjectId: string | null;
  addProjectOpen: boolean;
  projectSettingsId: string | null;
  collaborateSessionKey: string | null;
  setCommandPaletteOpen: (open: boolean) => void;
  setSettingsOpen: (open: boolean) => void;
  setAttentionOpen: (open: boolean) => void;
  setDiffReviewOpen: (open: boolean) => void;
  openNewSessionModal: (projectId?: string) => void;
  closeNewSessionModal: () => void;
  setAddProjectOpen: (open: boolean) => void;
  setProjectSettingsId: (projectId: string | null) => void;
  setCollaborateSessionKey: (sessionKey: string | null) => void;
}

let jumpSeq = 0;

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
        return parsed.state.drafts;
      }
    }
  } catch { /* ignore storage errors */ }
  return {};
}

function scheduleSaveDrafts(drafts: Record<string, string>) {
  if (typeof window === "undefined") return;
  if (draftSaveTimer !== null) window.clearTimeout(draftSaveTimer);
  draftSaveTimer = window.setTimeout(() => {
    draftSaveTimer = null;
    try {
      window.localStorage.setItem(DRAFTS_STORAGE_KEY, JSON.stringify(drafts));
    } catch { /* ignore quota errors */ }
  }, 300);
}

function defaultReducedMotion(): boolean {
  if (typeof window === "undefined") return false;
  return window.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches ?? false;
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
      setLeftSidebarOpen: (leftSidebarOpen) => set({ leftSidebarOpen }),
      toggleLeftSidebar: () => set((s) => ({ leftSidebarOpen: !s.leftSidebarOpen })),
      setRightSidebarOpen: (rightSidebarOpen) => set({ rightSidebarOpen }),
      toggleRightSidebar: () => set((s) => ({ rightSidebarOpen: !s.rightSidebarOpen })),
      setMobileNavOpen: (mobileNavOpen) => set({ mobileNavOpen }),
      setMobileToolsOpen: (mobileToolsOpen) => set({ mobileToolsOpen }),
      openMobileTool: (rightTab) => set({ rightTab, mobileToolsOpen: true, mobileNavOpen: false }),
      setRightTab: (rightTab) => set({ rightTab, rightSidebarOpen: true }),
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
      openTabs: [],
      splitMode: false,
      focusedPane: "left",
      activeSessionLeft: "",
      activeSessionRight: "",

      openOverview: () => set({ mainView: "overview", mobileNavOpen: false, mobileToolsOpen: false }),
      openCollection: (collection) => set({ mainView: "collection", collection, mobileNavOpen: false, mobileToolsOpen: false }),
      openDraftSession: (projectId) =>
        set((s) => ({
          mainView: "draft",
          draftProjectId: projectId !== undefined ? projectId : s.draftProjectId,
          mobileNavOpen: false,
          mobileToolsOpen: false,
        })),
      openProviders: () => set({ mainView: "providers", settingsOpen: false, mobileNavOpen: false, mobileToolsOpen: false }),

      openSession: (key, pane) =>
        set((s) => {
          const tabs = s.openTabs.includes(key) ? s.openTabs : [...s.openTabs, key];
          const wantsRightSplit = pane === "right" && Boolean(s.activeSessionLeft) && s.activeSessionLeft !== key;
          const targetPane: FocusedPane = pane ?? (s.splitMode ? s.focusedPane : "left");
          if (targetPane === "right" && (s.splitMode || wantsRightSplit)) {
            return {
              mainView: "session",
              openTabs: tabs,
              splitMode: true,
              activeSessionRight: key,
              focusedPane: "right",
              mobileNavOpen: false,
            };
          }
          return {
            mainView: "session",
            openTabs: tabs,
            activeSessionLeft: key,
            focusedPane: "left",
            mobileNavOpen: false,
          };
        }),

      closeTab: (key) =>
        set((s) => {
          const openTabs = s.openTabs.filter((t) => t !== key);
          let activeSessionLeft = s.activeSessionLeft;
          let activeSessionRight = s.activeSessionRight;
          if (activeSessionLeft === key) {
            activeSessionLeft = openTabs.find((t) => t !== activeSessionRight) ?? openTabs[0] ?? "";
          }
          if (activeSessionRight === key) {
            activeSessionRight = openTabs.find((t) => t !== activeSessionLeft) ?? "";
          }
          const splitMode = s.splitMode && Boolean(activeSessionLeft && activeSessionRight && activeSessionLeft !== activeSessionRight);
          const mainView = openTabs.length === 0 && s.mainView === "session" ? "overview" : s.mainView;
          return { openTabs, activeSessionLeft, activeSessionRight, splitMode, mainView, focusedPane: splitMode ? s.focusedPane : "left" };
        }),

      setFocusedPane: (focusedPane) => set({ focusedPane }),

      toggleSplitMode: () =>
        set((s) => {
          if (s.splitMode) {
            const kept = s.focusedPane === "right" && s.activeSessionRight ? s.activeSessionRight : s.activeSessionLeft;
            return { splitMode: false, activeSessionLeft: kept, focusedPane: "left" };
          }
          const second = s.openTabs.find((t) => t !== s.activeSessionLeft) ?? "";
          return {
            splitMode: true,
            activeSessionRight: second || s.activeSessionRight,
            focusedPane: second ? "right" : "left",
          };
        }),

      sidebarQuery: "",
      sidebarFilter: "all",
      collapsedProjects: {},
      pinnedSessions: {},
      setSidebarQuery: (sidebarQuery) => set({ sidebarQuery }),
      setSidebarFilter: (sidebarFilter) => set({ sidebarFilter }),
      toggleProjectCollapsed: (projectId) =>
        set((s) => ({
          collapsedProjects: { ...s.collapsedProjects, [projectId]: !s.collapsedProjects[projectId] },
        })),
      togglePinSession: (key) =>
        set((s) => {
          const next = { ...s.pinnedSessions };
          if (next[key]) delete next[key];
          else next[key] = true;
          return { pinnedSessions: next };
        }),

      workspaceByProject: {},
      setProjectWorkspace: (projectId, workspaceId) =>
        set((s) => ({
          workspaceByProject: { ...s.workspaceByProject, [projectId]: workspaceId },
        })),

      fileTarget: null,
      jumpToFile: (workspaceId, path, opts) =>
        set({
          fileTarget: { workspaceId, path, line: opts?.line, diff: opts?.diff, seq: ++jumpSeq },
          rightTab: opts?.diff ? "git" : "files",
          rightSidebarOpen: true,
          mobileToolsOpen: true,
        }),
      clearFileTarget: () => set({ fileTarget: null }),

      pendingQuote: null,
      insertQuote: (sessionKey, text) =>
        set({ pendingQuote: { sessionKey, text, seq: ++jumpSeq } }),
      clearQuote: () => set({ pendingQuote: null }),

      pendingTerminalCommand: null,
      runInTerminal: (workspaceId, command) =>
        set((s) => ({
          pendingTerminalCommand: { workspaceId, command, seq: ++jumpSeq },
          rightTab: s.terminalDockedBottom ? s.rightTab : "terminal",
          rightSidebarOpen: s.terminalDockedBottom ? s.rightSidebarOpen : true,
          mobileToolsOpen: true,
        })),
      clearTerminalCommand: () => set({ pendingTerminalCommand: null }),

      drafts: loadStoredDrafts(),
      setDraft: (sessionKey, text) =>
        set((s) => {
          const next = { ...s.drafts };
          // Always delete first so re-inserting refreshes MRU order (true LRU eviction).
          delete next[sessionKey];
          if (text) {
            next[sessionKey] = text;
            const keys = Object.keys(next);
            if (keys.length > 40) {
              delete next[keys[0]];
            }
          }
          scheduleSaveDrafts(next);
          return { drafts: next };
        }),
      clearDraft: (sessionKey) =>
        set((s) => {
          if (!(sessionKey in s.drafts)) return s;
          const next = { ...s.drafts };
          delete next[sessionKey];
          scheduleSaveDrafts(next);
          return { drafts: next };
        }),

      runningSendMode: "queue",
      setRunningSendMode: (runningSendMode) => set({ runningSendMode }),

      commandPaletteOpen: false,
      settingsOpen: false,
      attentionOpen: false,
      diffReviewOpen: false,
      newSessionProjectId: null,
      addProjectOpen: false,
      projectSettingsId: null,
      collaborateSessionKey: null,
      setCommandPaletteOpen: (commandPaletteOpen) => set({ commandPaletteOpen }),
      setSettingsOpen: (settingsOpen) => set({ settingsOpen }),
      setAttentionOpen: (attentionOpen) => set({ attentionOpen }),
      setDiffReviewOpen: (diffReviewOpen) => set({ diffReviewOpen }),
      openNewSessionModal: (projectId) => set({ newSessionProjectId: projectId ?? "" }),
      closeNewSessionModal: () => set({ newSessionProjectId: null }),
      setAddProjectOpen: (addProjectOpen) => set({ addProjectOpen }),
      setProjectSettingsId: (projectSettingsId) => set({ projectSettingsId }),
      setCollaborateSessionKey: (collaborateSessionKey) => set({ collaborateSessionKey }),
    }),
    {
      name: "ez-code-ui-v4",
      partialize: (s) => ({
        theme: s.theme,
        reducedMotion: s.reducedMotion,
        desktopNotifications: s.desktopNotifications,
        leftSidebarOpen: s.leftSidebarOpen,
        rightSidebarOpen: s.rightSidebarOpen,
        rightTab: s.rightTab,
        terminalDockedBottom: s.terminalDockedBottom,
        mainView: s.mainView === "session" ? "session" : "overview",
        openTabs: s.openTabs.slice(-12),
        splitMode: s.splitMode,
        focusedPane: s.focusedPane,
        activeSessionLeft: s.activeSessionLeft,
        activeSessionRight: s.activeSessionRight,
        collapsedProjects: s.collapsedProjects,
        pinnedSessions: s.pinnedSessions,
        workspaceByProject: s.workspaceByProject,
        runningSendMode: s.runningSendMode,
      }),
    },
  ),
);

export function getFocusedSessionKey(s: Pick<UIState, "mainView" | "splitMode" | "focusedPane" | "activeSessionLeft" | "activeSessionRight">): string {
  if (s.mainView !== "session") return "";
  if (s.splitMode && s.focusedPane === "right" && s.activeSessionRight) {
    return s.activeSessionRight;
  }
  return s.activeSessionLeft;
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
