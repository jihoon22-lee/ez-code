import { api } from "../../lib/api";
import { reportFailure } from "../../lib/refusal";
import { openPull, workspaceFlow } from "../../store/flow";
import { toast } from "../../store/toast-store";
import { workspaceGit } from "../../store/workspace-git";
import { gitOperations } from "../tools/git-panel-state";
import { pullNow } from "./use-step";

/** Sends the commits of a Workspace to its remote, wherever that was asked for; nothing while it exchanges something with it already. */
export async function pushCommits(workspace: string): Promise<void> {
  await gitOperations.run(workspace, "push", async () => {
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspace)}/git/remote`, { method: "POST", body: { action: "push" } });
      toast("푸시했습니다", "success");
    } catch (err) {
      reportFailure("푸시하지 못했습니다", err);
    }
    // Before it is offered again: the answer may be all that got lost.
    await Promise.all([workspaceGit.reload(workspace), workspaceFlow.reload(workspace), openPull(workspaceFlow.get(workspace).data) && pullNow(workspace)]);
  });
}
