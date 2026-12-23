import { useState } from "react";
import { reportFailure } from "../../lib/refusal";
import { fetchPull, type PullRequest } from "../../lib/flow";
import { askPull, pullsArrived, workspaceFlow } from "../../store/flow";

/** What the page shows of a Workspace, read again; of GitHub too when `pull`. */
export async function readAgain(workspace: string, pull = false) {
  await Promise.all([workspaceFlow.reload(workspace), pull && askPull(workspace, true).catch(() => {})]);
}

/** The pull request of the branch as GitHub has it now, for a step nobody knows the end of; nothing when that cannot be read. */
export async function pullNow(workspace: string): Promise<PullRequest | undefined> {
  try {
    const update = await fetchPull(workspace, true);
    pullsArrived(update);
    return update.pulls[0]?.pull;
  } catch {
    return undefined;
  }
}

/**
 * One step at a time. Whatever became of it (an answer can get lost after the
 * step was done), the state is read again before it is offered once more.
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
      await readAgain(workspace, pull);
      setBusy("");
    },
  ];
}
