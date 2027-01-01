import { activeToolsScope, type ToolsScope } from "../../lib/tools-scope";
import { aimToolsAt, toolsPickKey, withToolsPick, type ToolsWorkspaceInput } from "../../lib/tools-workspace";
import { useAppStore } from "../app-store";
import { ATTENTION_CLOSED, type DialogsSlice } from "./dialogs";
import { getFocusedSessionKey } from "./focused-session";
import { rememberedWorkspace } from "./shared-preferences";
import type { UISlice, UIState } from "./state";

export type RightTab = "files" | "git" | "github" | "usage" | "extensions" | "terminal" | "surfaces" | "media";

/**
 * The shell around the conversation, for this tab: the sidebars, the phone
 * drawers, the tools' tab and dock, and the workspace the tools show.
 */
export interface PanelsSlice {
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
  /** Drops the tools scope (a sidebar menu pointed the tools somewhere else). */
  clearToolsScope: () => void;
}

export const createPanelsSlice: UISlice<PanelsSlice> = (set) => ({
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
        // Crossing (shared preferences): the pick is remembered for the Project.
        ...rememberedWorkspace(s, projectId, workspaceId),
      };
    }),
  openToolFor: (projectId, workspaceId, tab) =>
    set((s) => ({
      toolsScope: { projectId, workspaceId, forKey: getFocusedSessionKey(s) },
      rightTab: s.terminalDockedBottom && tab === "terminal" ? s.rightTab : tab,
      rightSidebarOpen: s.terminalDockedBottom && tab === "terminal" ? s.rightSidebarOpen : true,
      mobileToolsOpen: true,
      ...SESSION_COVERS_CLOSED,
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
  clearToolsScope: () => set((s) => (s.toolsScope ? { toolsScope: null } : s)),
});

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
    mobileNavOpen: !window.matchMedia("(min-width: 768px)").matches,
  };
}

/**
 * Shows tool `tab` for a request (a file to show, a command to run): the
 * sidebar and the phone sheet open on it, except that a terminal docked at
 * the bottom serves the request where it is.
 */
export function toolShown(s: PanelsSlice, tab: RightTab): Pick<PanelsSlice, "rightTab" | "rightSidebarOpen" | "mobileToolsOpen"> & Pick<DialogsSlice, "attentionOpen"> {
  const docked = tab === "terminal" && s.terminalDockedBottom;
  return {
    ...ATTENTION_CLOSED,
    rightTab: docked ? s.rightTab : tab,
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
