import { useState } from "react";
import { fetchPull, type PullRequest } from "../../lib/flow";
import { reportFailure } from "../../lib/refusal";
import { pullsArrived, workspaceFlow } from "../../store/flow";

/** The pull request of the branch as GitHub has it now, for a step nobody knows the end of; nothing when that cannot be read. */
export async function pullNow(workspace: string, repository = workspaceFlow.get(workspace).data?.repository): Promise<PullRequest | undefined> {
  try {
    const update = await fetchPull(workspace, true, undefined, repository);
    pullsArrived(update);
    return update.pulls[0]?.pull;
  } catch {
    return undefined;
  }
}

/**
 * One step at a time, with `pull` one that changes something on GitHub.
 * Whatever became of it (an answer can get lost after the step was done), the
 * state is read again before it is offered once more.
 */
export function useStep(workspace: string, pull = false): [busy: string, run: (name: string, trouble: string, step: () => Promise<unknown>) => Promise<void>] {
  const [busy, setBusy] = useState("");
  return [
    busy,
    async (name, trouble, step) => {
      if (busy) return;
      setBusy(name);
      try {
        await step();
      } catch (err) {
        reportFailure(trouble, err);
      }
      await Promise.all([workspaceFlow.reload(workspace), pull && pullNow(workspace)]);
      setBusy("");
    },
  ];
}
