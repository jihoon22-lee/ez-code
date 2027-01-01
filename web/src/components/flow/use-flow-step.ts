import { useMemo } from "react";
import { usePull, useWorkspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { useChangeCount } from "../../store/workspace-git";
import { flowStep, type FlowStep } from "./flow-step";

/** Where the work in a Workspace is; nothing where there is none, and for an empty ID. */
export function useFlowStep(workspace: string): FlowStep | undefined {
  const changes = useChangeCount(workspace);
  const { data: flow } = useWorkspaceFlow(workspace);
  const { repository, view } = usePull(flow);
  return useMemo(() => flowStep(changes, flow, view, repository), [changes, flow, view, repository]);
}

/** The change tool on that Workspace, with the row that has more of the step. */
export function showStep({ project, workspace }: { project: string; workspace: string }, { row }: FlowStep) {
  const ui = useUI.getState();
  if (row) ui.showFlowRow(workspace, row);
  else ui.openToolFor(project, workspace, "git");
}
