import { ApiError } from "../../lib/api";
import { openPull, workspaceFlow } from "../../store/flow";
import { overHooks } from "../../store/hook-runs";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { workspaceGit } from "../../store/workspace-git";
import { gitOperations } from "../tools/git-panel-state";
import { projectOfWorkspace, reportGitFailure } from "./git-failure";
import { pullNow } from "./use-step";

/**
 * Sends a request that pushes. Where the repository has a hook for that and the
 * Project runs none, the user says how it is to go on: nothing comes back when
 * it is not to.
 */
export async function overPushHooks<T>(workspace: string, path: string, body: object): Promise<T | undefined> {
  for (let skipHooks = false; ; ) {
    try {
      return await overHooks<T>(workspace, path, skipHooks ? { ...body, skipHooks } : body);
    } catch (err) {
      const project = projectOfWorkspace(workspace);
      if (!project || !(err instanceof ApiError) || err.code !== "push-hook") throw err;
      const answer = await new Promise<"on" | "skip" | "">((go) => useUI.getState().askHooks({ project, push: { workspace, go } }));
      if (!answer) return undefined;
      skipHooks = answer === "skip";
    }
  }
}

/** Sends the commits of a Workspace to its remote, wherever that was asked for; nothing while it exchanges something with it already. */
export async function pushCommits(workspace: string): Promise<void> {
  await gitOperations.run(workspace, "push", async () => {
    try {
      if (await overPushHooks(workspace, "git/remote", { action: "push" })) toast("푸시했습니다", "success");
    } catch (err) {
      reportGitFailure(workspace, "푸시하지 못했습니다", err);
    }
    // Before it is offered again: the answer may be all that got lost.
    await Promise.all([workspaceGit.reload(workspace), workspaceFlow.reload(workspace), openPull(workspaceFlow.get(workspace).data) && pullNow(workspace)]);
  });
}
