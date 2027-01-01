// How a Workspace, its Project, its task and its Worktree belong together.
import { useMemo } from "react";
import type { ProjectWorktree, WorkspaceFlow } from "../../lib/flow";
import type { Session, Workspace } from "../../lib/types";
import { assignedSession, isOpen, type TaskRow } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useWork, type ListedTask } from "../../store/work";

/** The Project a Workspace is registered in, and the Workspace. */
export function usePlace(workspace: string) {
  const project = useAppStore((s) => s.projects.find((p) => p.workspaces.some((w) => w.id === workspace)));
  return { project, place: project?.workspaces.find((w) => w.id === workspace) };
}

/** Where the work on a task is: at its session, else in the Workspace it was last tied to. "" when that is not registered. */
export function workspaceOfTask(task: Pick<TaskRow, "links">, workspaces: readonly Workspace[], sessions: Readonly<Record<string, Session>>): string {
  const at = sessions[assignedSession(task)?.target ?? ""]?.workspace;
  if (workspaces.some((w) => w.id === at)) return at!;
  const tied = task.links.flatMap((l) => (l.kind === "workspace" ? workspaces.filter((w) => w.directory === l.target) : []));
  return tied.at(-1)?.id ?? "";
}

/** The task with an ID, or else the one that is worked on in a Workspace: an open one, the latest first. */
export function useTaskOf(workspace: string, id?: string): ListedTask | undefined {
  const tasks = useWork((s) => s.tasks);
  const { project } = usePlace(workspace);
  const sessions = useAppStore((s) => s.sessionsByKey);
  return useMemo(() => {
    if (id) return tasks.find((t) => t.id === id);
    const here = tasks.filter((t) => t.project === project?.id && workspaceOfTask(t, project.workspaces, sessions) === workspace);
    return here.sort((a, b) => Number(isOpen(b)) - Number(isOpen(a)) || b.updated - a.updated)[0];
  }, [tasks, id, project, sessions, workspace]);
}

/** The Worktree ez-code made that a Workspace is, for the dialog that puts it away. */
export function useMadeWorktree(workspace: string, flow: WorkspaceFlow | undefined, task?: ListedTask): ProjectWorktree | undefined {
  const { place } = usePlace(workspace);
  if (!flow?.worktree || !place) return undefined;
  const { id, source, status } = flow.worktree;
  return { id, source, status: status as ProjectWorktree["status"], workspace, directory: place.directory, branch: flow.branch, task };
}
