import { ApiError } from "../../lib/api";
import { reportFailure } from "../../lib/refusal";
import { useAppStore } from "../../store/app-store";
import { hookRunShown } from "../../store/hook-runs";
import { toast, useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";

export const projectOfWorkspace = (workspace: string) => useAppStore.getState().projects.find((p) => p.workspaces.some((w) => w.id === workspace))?.id;

/** Whether it ran hooks and did not get through: Git or a hook ended it, or the user did. */
export const endedWithHooks = (err: unknown): err is ApiError => err instanceof ApiError && (err.code === "hook-failed" || err.code === "hook-stopped");

/** Says why a commit, a push or a pull request did not come about. What its hooks printed is in the box of the run (HookRunBox): where none is on the screen, there is the way to one. */
export function reportGitFailure(workspace: string, title: string, err: unknown): void {
  if (!endedWithHooks(err)) return reportFailure(title, err);
  if (err.code === "hook-stopped") return toast(err.message, "info");
  const project = projectOfWorkspace(workspace);
  if (!project || hookRunShown(workspace)) return;
  const action = { label: "출력 보기", run: () => useUI.getState().openToolFor(project, workspace, "git") };
  useToasts.getState().push({ kind: "error", title, detail: err.message, action }, true);
}
