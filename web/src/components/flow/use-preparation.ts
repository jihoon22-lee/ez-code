import { useEffect, useState } from "react";
import type { CommandRun } from "../../lib/flow";
import { streamBus } from "../../store/app-store";
import { useProjectCommands, useWorkspaceFlow } from "../../store/flow";

/**
 * The last preparation of a Worktree while its prompts wait for it: it runs,
 * or it did not work out. Nothing for any other Workspace.
 *
 * A flow is read again with every change of the files, which takes Git a
 * moment, and this is asked for beside every conversation. So it listens only
 * where a preparation is registered, and no longer once that is settled.
 */
export function usePreparation(project: string, workspace: string): CommandRun | undefined {
  const registered = useProjectCommands(project).data?.commands.some((c) => c.kind === "prepare") ?? false;
  const [settled, setSettled] = useState("");
  const flow = useWorkspaceFlow(registered && settled !== workspace ? workspace : "").data;
  const run = flow?.worktree && flow.prepare;
  const open = !run || run.state === "passed" || run.state === "skipped";
  useEffect(() => {
    if (flow && open) setSettled(workspace);
  }, [flow, open, workspace]);
  useEffect(() => {
    const stops = [
      streamBus.onCommandRun((now) => now.kind === "prepare" && now.workspace === workspace && setSettled("")),
      // One may have begun while nobody could tell.
      streamBus.onResync(() => setSettled("")),
    ];
    return () => {
      for (const stop of stops) stop();
    };
  }, [workspace]);
  return open ? undefined : run;
}
