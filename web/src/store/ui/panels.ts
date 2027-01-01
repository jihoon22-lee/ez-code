import { activeToolsScope, type ToolsScope } from "../../lib/tools-scope";
import { aimToolsAt, toolsPickKey, withToolsPick, type ToolsPlace, type ToolsWorkspaceInput } from "../../lib/tools-workspace";
import type { ToolId } from "../../lib/tools";
import { useAppStore } from "../app-store";
import { ATTENTION_CLOSED, type DialogsSlice } from "./dialogs";
import { getFocusedSessionKey } from "./focused-session";
import { rememberedWorkspace } from "./shared-preferences";
import type { UISlice, UIState } from "./state";

export type RightTab = ToolId;

/**
 * The shell around the conversation, for this tab: the sidebars, the phone
 * drawers, the tool shown, the terminal's dock, and the workspace the tools show.
 */
export interface PanelsSlice {
  // 3-pane shell geometry
  leftSidebarOpen: boolean;
  rightSidebarOpen: boolean;
  mobileNavOpen: boolean;
  mobileToolsOpen: boolean;
  rightTab: RightTab;
  /**
   * The tools seen before the one shown, the last one at the end, each once.
   * One of 더보기 keeps its name in the row for as long as it is here.
   */
  toolsBefore: RightTab[];
  terminalDockedBottom: boolean;
  /**
   * Project or workspace the tools were pointed at from a sidebar menu. It
   * holds only while the same session stays focused (see lib/tools-scope.ts).
   */
  toolsScope: ToolsScope | null;
  /**
   * Worktrees picked by hand in the tools, per project and focused
   * session (see lib/tools-workspace.ts). They belong to this tab.
   */
  toolsPicked: Record<string, string>;
  /** Where the tools were last: a screen without a session leaves them there. */
  toolsLast: ToolsPlace | null;
  /** The tools show this workspace now, whatever led them to it. */
  toolsWere: (projectId: string, workspaceId: string) => void;
  /** The worktree chosen in the tools, for the project they show. */
  pickToolsWorkspace: (projectId: string, workspaceId: string) => void;
  /** The tools go back to the workspace of the focused session. */
  toolsToSession: () => void;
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
  /** Takes a tool's name out of the row. The tool seen before it is shown again if it was the one shown. */
  closeTool: (tab: RightTab) => void;
  /**
   * Shows a tool where this screen has its tools: the right sidebar on
   * desktop, the full-screen sheet below the desktop breakpoint.
   */
  openTool: (tab: RightTab, desktop: boolean) => void;
  /** Opens or closes the tools this screen has (sidebar or sheet). */
  toggleTools: (desktop: boolean) => void;
  setTerminalDockedBottom: (docked: boolean) => void;
  toggleTerminalDockedBottom: () => void;
  /** Drops the tools scope (a sidebar menu pointed the tools somewhere else). */
  clearToolsScope: () => void;
}

export const createPanelsSlice: UISlice<PanelsSlice> = (set) => ({
  leftSidebarOpen: true,
  rightSidebarOpen: false,
  mobileNavOpen: false,
  mobileToolsOpen: false,
  rightTab: "files",
  toolsBefore: [],
  terminalDockedBottom: false,
  toolsScope: null,
  toolsPicked: {},
  toolsLast: null,
  toolsWere: (projectId, workspaceId) => set((s) => (s.toolsLast?.projectId === projectId && s.toolsLast.workspaceId === workspaceId ? s : { toolsLast: { projectId, workspaceId } })),
  pickToolsWorkspace: (projectId, workspaceId) =>
    set((s) => {
      const input = toolsWorkspaceInput(s);
      const scope = activeToolsScope(s.toolsScope, input.focusedKey);
      return {
        // A menu's pointer at this project wins over a pick, so it moves with the choice.
        toolsScope: scope && scope.projectId === projectId ? { ...scope, workspaceId } : s.toolsScope,
        toolsPicked: withToolsPick(s.toolsPicked, toolsPickKey(projectId, input.session?.key ?? ""), workspaceId),
        toolsLast: { projectId, workspaceId },
        // Crossing (shared preferences): the pick is remembered for the Project.
        ...rememberedWorkspace(s, projectId, workspaceId),
      };
    }),
  toolsToSession: () =>
    set((s) => {
      const { session } = toolsWorkspaceInput(s);
      return session ? aimedAt(s, session.workspace) : s;
    }),
  openToolFor: (projectId, workspaceId, tab) =>
    set((s) => ({
      toolsScope: { projectId, workspaceId, forKey: getFocusedSessionKey(s) },
      ...toolShown(s, tab),
      ...SESSION_COVERS_CLOSED,
    })),
  setLeftSidebarOpen: (leftSidebarOpen) => set({ leftSidebarOpen }),
  toggleLeftSidebar: () => set((s) => ({ leftSidebarOpen: !s.leftSidebarOpen })),
  setRightSidebarOpen: (rightSidebarOpen) => set({ rightSidebarOpen }),
  toggleRightSidebar: () => set((s) => ({ rightSidebarOpen: !s.rightSidebarOpen })),
  setMobileNavOpen: (mobileNavOpen) => set({ mobileNavOpen }),
  setMobileToolsOpen: (mobileToolsOpen) => set({ mobileToolsOpen }),
  openMobileTool: (tab) => set((s) => ({ ...showing(s, tab), mobileToolsOpen: true, mobileNavOpen: false })),
  setRightTab: (tab) => set((s) => ({ ...showing(s, tab), rightSidebarOpen: true })),
  closeTool: (tab) => set((s) => without(s, tab)),
  openTool: (tab, desktop) =>
    set((s) => {
      if (!desktop) return { ...showing(s, tab), mobileToolsOpen: true, mobileNavOpen: false };
      // The bottom dock is showing the terminal already.
      if (tab === "terminal" && s.terminalDockedBottom) return s;
      return { ...showing(s, tab), rightSidebarOpen: true };
    }),
  toggleTools: (desktop) =>
    set((s) => (desktop ? { rightSidebarOpen: !s.rightSidebarOpen } : { mobileToolsOpen: !s.mobileToolsOpen, mobileNavOpen: false })),
  setTerminalDockedBottom: (terminalDockedBottom) => set({ terminalDockedBottom }),
  toggleTerminalDockedBottom: () =>
    set((s) => {
      const dock = !s.terminalDockedBottom;
      return { terminalDockedBottom: dock, ...(dock ? without(s, "terminal") : showing(s, "terminal")) };
    }),
  clearToolsScope: () => set((s) => (s.toolsScope ? { toolsScope: null } : s)),
});

type Shown = Pick<PanelsSlice, "rightTab" | "toolsBefore">;

/** Tool `tab` is the one shown, and the one shown until now the last of those seen before. */
function showing(s: Shown, tab: RightTab): Shown {
  if (tab === s.rightTab) return { rightTab: tab, toolsBefore: s.toolsBefore };
  return { rightTab: tab, toolsBefore: [...s.toolsBefore.filter((t) => t !== tab), s.rightTab] };
}

/** Tool `tab` is gone from the row; where it was shown, the one seen before it is. */
function without(s: Shown, tab: RightTab): Shown {
  const before = s.toolsBefore.filter((t) => t !== tab);
  return tab === s.rightTab ? { rightTab: before.at(-1) ?? "files", toolsBefore: before.slice(0, -1) } : { rightTab: s.rightTab, toolsBefore: before };
}

/** What lib/tools-workspace.ts resolves from, as the two stores are now. */
export function toolsWorkspaceInput(
  s: Pick<UIState, "mainView" | "layout" | "toolsScope" | "toolsPicked" | "toolsLast" | "workspaceByProject">,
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
    last: s.toolsLast,
  };
}

// What other concerns change here, each inside their own single update.

type Covers = Pick<PanelsSlice, "mobileNavOpen" | "mobileToolsOpen"> & Pick<DialogsSlice, "attentionOpen">;

/** A change of the screen closes what would cover it: the phone's drawers and the dialog with the requests. */
export const COVERS_CLOSED = { mobileNavOpen: false, mobileToolsOpen: false, ...ATTENTION_CLOSED } as const satisfies Covers;
/** Opening a session leaves the phone's tools sheet as it is. */
export const SESSION_COVERS_CLOSED = { mobileNavOpen: false, ...ATTENTION_CLOSED } as const satisfies Partial<Covers>;

/** A row the sidebar is asked to show: the sidebar opens, and the drawer where there is one. */
export function sidebarShown(): Pick<PanelsSlice, "leftSidebarOpen" | "mobileNavOpen"> & Pick<DialogsSlice, "attentionOpen"> {
  return {
    ...ATTENTION_CLOSED,
    leftSidebarOpen: true,
    // The drawer exists only below the desktop breakpoint.
    mobileNavOpen: !wideScreen(),
  };
}

/** At or above the breakpoint, where there are sidebars and a bottom dock instead of drawers. */
function wideScreen(): boolean {
  return window.matchMedia("(min-width: 768px)").matches;
}

/**
 * Shows tool `tab` for a request (a file to show, a command to run): the
 * sidebar and the phone sheet open on it, except that a terminal docked at
 * the bottom serves the request where it is. A narrow screen has no dock.
 */
export function toolShown(s: PanelsSlice, tab: RightTab): Shown & Pick<PanelsSlice, "rightSidebarOpen" | "mobileToolsOpen"> & Pick<DialogsSlice, "attentionOpen"> {
  const docked = tab === "terminal" && s.terminalDockedBottom && wideScreen();
  return {
    ...ATTENTION_CLOSED,
    ...showing(s, docked ? s.rightTab : tab),
    rightSidebarOpen: docked ? s.rightSidebarOpen : true,
    mobileToolsOpen: true,
  };
}

/**
 * A panel ignores a request for a workspace it is not showing. This makes the
 * tools show the workspace the request is for.
 */
export function aimedAt(s: UIState, workspaceId: string): Pick<PanelsSlice, "toolsScope" | "toolsPicked"> {
  const aimed = aimToolsAt(toolsWorkspaceInput(s), workspaceId);
  return { toolsScope: aimed.toolsScope, toolsPicked: aimed.picked };
}

/**
 * Scopes the tools to `workspaceId` for a request for its terminal, so a
 * bottom dock that follows the focused session's workspace still serves it.
 */
export function scopedTo(s: UIState, workspaceId: string): Pick<PanelsSlice, "toolsScope"> {
  const project = useAppStore.getState().projects.find((p) => p.workspaces.some((w) => w.id === workspaceId));
  if (project) return { toolsScope: { projectId: project.id, workspaceId, forKey: getFocusedSessionKey(s) } };
  // The scope that survives a request aimed at `workspaceId`: its own, or none.
  return { toolsScope: s.toolsScope && s.toolsScope.workspaceId === workspaceId ? s.toolsScope : null };
}
