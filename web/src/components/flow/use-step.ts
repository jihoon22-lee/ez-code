import { useState } from "react";
import { reportFailure } from "../../lib/refusal";
import { askPull, workspaceFlow } from "../../store/flow";

/** What the page shows of a Workspace, read again; of GitHub too when `pull`. */
export async function readAgain(workspace: string, pull = false) {
  await Promise.all([workspaceFlow.reload(workspace), pull && askPull(workspace, true).catch(() => {})]);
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
