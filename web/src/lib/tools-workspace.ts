// Which project and workspace the workspace tools work in. The right sidebar
// (files, Git, GitHub, extensions, terminal), the bottom-docked terminal and
// the command palette's file search all ask here, so they can never disagree
// about it.
//
// In order: a project or workspace a sidebar menu pointed the tools at (it
// holds while the same session stays focused), the worktree picked by hand in
// the tools header for the focused session, the focused session's own
// workspace. A screen without a session leaves the tools where they were: a
// session that goes with its Worktree must not turn them to another project.
// Then the worktree last picked for the project, the first one.

import { activeToolsScope, type ToolsScope } from "./tools-scope";
import type { Project, Session, Workspace } from "./types";

/** A workspace the tools show, with its project. */
export interface ToolsPlace {
  projectId: string;
  workspaceId: string;
}

export interface ToolsWorkspaceInput {
  projects: Project[];
  /** Key of the session shown in the focused pane ("" when none). */
  focusedKey: string;
  /** That session's row, when it is known. */
  session?: Pick<Session, "key" | "project" | "workspace">;
  toolsScope: ToolsScope | null;
  /** Worktrees picked by hand in the tools header, by `toolsPickKey`. */
  picked: Record<string, string>;
  /** The worktree last picked for each project (kept across reloads). */
  workspaceByProject: Record<string, string>;
  /** Where the tools were last; null on a page that has just been opened. */
  last?: ToolsPlace | null;
}

export interface ToolsWorkspace {
  project?: Project;
  workspace?: Workspace;
}

export const TOOLS_PICK_LIMIT = 100;

/**
 * A hand-picked worktree belongs to the project and the focused session it
 * was picked under, so focusing a session on another worktree is never stuck
 * with the previous session's choice.
 */
export function toolsPickKey(projectId: string, sessionKey: string): string {
  return `${projectId}::${sessionKey}`;
}

export function resolveToolsWorkspace(input: ToolsWorkspaceInput): ToolsWorkspace {
  const { projects, session, last } = input;
  const scope = activeToolsScope(input.toolsScope, input.focusedKey);
  const scoped = scope ? projects.find((p) => p.id === scope.projectId) : undefined;
  const project = scoped ?? (session ? projects.find((p) => p.id === session.project) : (projects.find((p) => p.id === last?.projectId) ?? projects[0]));
  if (!project) return {};
  const own = (id: string | undefined) => (id ? project.workspaces.find((w) => w.id === id) : undefined);
  const workspace =
    (scoped && scope ? own(scope.workspaceId) : undefined) ??
    (session ? undefined : own(last?.workspaceId)) ??
    own(input.picked[toolsPickKey(project.id, session?.key ?? "")]) ??
    (session && session.project === project.id
      ? (own(session.workspace) ?? project.workspaces[0])
      : (own(input.workspaceByProject[project.id]) ?? project.workspaces[0]));
  return { project, workspace };
}

/** Records a hand-picked worktree (bounded: the oldest pick goes first). */
export function withToolsPick(picked: Record<string, string>, key: string, workspaceId: string): Record<string, string> {
  const next = { ...picked };
  delete next[key];
  next[key] = workspaceId;
  const keys = Object.keys(next);
  for (const old of keys.slice(0, Math.max(0, keys.length - TOOLS_PICK_LIMIT))) delete next[old];
  return next;
}

/**
 * A request aimed at one workspace ("open this file", "run this there") is
 * served by the panel showing that workspace and ignored by any other, so
 * it would wait until the tools happen to show it. This returns the pointers
 * that make the tools show `workspaceId` now: a menu's scope or a hand-picked
 * worktree that points elsewhere is dropped (the tools go back to the focused
 * session), and when that is still another workspace the tools are pointed at
 * the requested one.
 */
export function aimToolsAt(
  input: ToolsWorkspaceInput,
  workspaceId: string,
): { toolsScope: ToolsScope | null; picked: Record<string, string> } {
  let toolsScope = input.toolsScope && input.toolsScope.workspaceId === workspaceId ? input.toolsScope : null;
  let picked = input.picked;
  const shown = () => resolveToolsWorkspace({ ...input, toolsScope, picked });
  let now = shown();
  if (now.workspace?.id === workspaceId) return { toolsScope, picked };
  const key = now.project ? toolsPickKey(now.project.id, input.session?.key ?? "") : "";
  if (key && key in picked) {
    picked = { ...picked };
    delete picked[key];
    now = shown();
    if (now.workspace?.id === workspaceId) return { toolsScope, picked };
  }
  const owner = input.projects.find((p) => p.workspaces.some((w) => w.id === workspaceId));
  if (owner) toolsScope = { projectId: owner.id, workspaceId, forKey: input.focusedKey };
  return { toolsScope, picked };
}
