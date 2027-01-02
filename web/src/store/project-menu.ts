// What the menus of a Project and of its folders are made of, read from the
// stores when a menu opens.
import { copyText } from "../lib/clipboard";
import { buildProjectMenu, buildWorkspaceMenu, unregisterBlock, type WorkspaceMenuActions } from "../lib/menus/project-menus";
import { onlineProviders } from "../lib/session-choice";
import type { Project, Workspace } from "../lib/types";
import { primaryWorkspace } from "../lib/utils";
import type { MenuNode } from "../ui/menu-model";
import { useAppStore } from "./app-store";
import { setProjectFavorite } from "./project-actions";
import { useUI } from "./ui-store";

/** `unregister` asks first, in a dialog of whoever shows the menu. */
export function projectMenu(project: Project, unregister: (project: Project) => void): MenuNode[] {
  const { projects, providers, sessions } = useAppStore.getState();
  const ui = useUI.getState();
  const ids = projects.map((p) => p.id);
  const ws = primaryWorkspace(project);
  const tool = (tab: "terminal" | "files" | "git") => () => ws && ui.openToolFor(project.id, ws.id, tab);
  return buildProjectMenu(
    {
      project,
      canStartSession: onlineProviders(providers).length > 0,
      projectCount: projects.length,
      collapsedCount: ids.filter((id) => ui.collapsedProjects[id]).length,
      unregisterBlock: unregisterBlock(project, sessions, providers),
    },
    {
      newSession: () => ui.openDraftSession(project.id),
      openTerminal: tool("terminal"),
      openFiles: tool("files"),
      openGit: tool("git"),
      showWorktrees: () => ui.setFlowDialog({ kind: "worktrees", project: project.id }),
      toggleFavorite: () => void setProjectFavorite(project, !project.favorite),
      collapseAll: () => ui.setProjectsCollapsed(ids, true),
      expandAll: () => ui.setProjectsCollapsed(ids, false),
      copyPath: () => void copyText(project.directory, "경로를"),
      settings: () => ui.openProjectSettings(project.id),
      unregister: () => unregister(project),
    },
  );
}

/** What can be done in one folder of a Project. */
export function workspaceMenuActions(project: string, workspace: Workspace): WorkspaceMenuActions {
  const ui = useUI.getState();
  return {
    newSession: () => ui.openDraftSession(project, workspace.id),
    openTerminal: () => ui.openToolFor(project, workspace.id, "terminal"),
    openFiles: () => ui.openToolFor(project, workspace.id, "files"),
    copyPath: () => void copyText(workspace.directory, "경로를"),
    copyBranch: () => void copyText(workspace.branch ?? "", "브랜치 이름을"),
  };
}

/** The menu of a folder. In a dialog, `leave` closes that for what is shown behind it. */
export function workspaceMenu(project: string, workspace: Workspace, leave?: () => void): MenuNode[] {
  const actions = workspaceMenuActions(project, workspace);
  const away = (go: () => void) => () => {
    leave?.();
    go();
  };
  return buildWorkspaceMenu(
    { workspace, canStartSession: onlineProviders(useAppStore.getState().providers).length > 0 },
    { ...actions, newSession: away(actions.newSession), openTerminal: away(actions.openTerminal), openFiles: away(actions.openFiles) },
  );
}
