// What takes the work on. It has one name and does one thing wherever it is
// offered: in the row it belongs to, in the heading of the folded card, and
// where the step before it ended.
import { createContext, useContext, useSyncExternalStore, type MouseEvent } from "react";
import { FolderArchive, GitMerge, GitPullRequest, Upload, type LucideIcon } from "lucide-react";
import type { ProjectWorktree } from "../../lib/flow";
import { useWorkspaceFlow } from "../../store/flow";
import { useHookRun } from "../../store/hook-runs";
import { useUI } from "../../store/ui-store";
import { gitOperations } from "../tools/git-panel-state";
import { ACT_LABEL, type FlowAct } from "./flow-step";
import { StepButton } from "./FlowRow";
import { focusNext } from "./next-focus";
import { pushCommits } from "./push";
import { useFlowStep } from "./use-flow-step";
import { useMadeWorktree, useTaskOf } from "./workspace-of";

const ICON: Record<FlowAct, LucideIcon> = { push: Upload, pull: GitPullRequest, merge: GitMerge, clean: FolderArchive };

/** The task in whose details the card is; nothing for the card of the change tool. */
export const CardOf = createContext<string | undefined>(undefined);

interface Props {
  act: FlowAct;
  workspace: string;
  /** What a pull request begins with. */
  task?: string;
  /** What "clean" puts away. */
  worktree?: ProjectWorktree;
  /** It is the one thing to do now. */
  next?: boolean;
  /** It takes the whole work on, if not as the next thing. */
  primary?: boolean;
  size?: "32";
}

export function ActButton({ act, workspace, task, worktree, next = false, primary = next, size }: Props) {
  const card = useContext(CardOf);
  const remote = useSyncExternalStore(gitOperations.subscribe, () => gitOperations.get(workspace).remote);
  // One that another page began, or a commit, has the working tree.
  const hooked = useHookRun(act === "push" ? workspace : "")?.state === "running";
  const Icon = ICON[act];
  const run = (e: MouseEvent<HTMLElement>) => {
    const show = useUI.getState().setFlowDialog;
    const place = e.currentTarget.closest<HTMLElement>("[tabindex='-1']");
    if (act === "push") void pushCommits(workspace).then(() => focusNext(place));
    else if (act === "pull") show({ kind: "pull", workspace, task, card });
    else if (act === "merge") show({ kind: "merge", workspace, task });
    else if (worktree) show({ kind: "reclaim", worktree });
  };
  return (
    <StepButton primary={primary} size={size} data-next-step={next || undefined} disabled={act === "push" && (remote !== "" || hooked)} onClick={run}>
      <Icon size={12} aria-hidden /> {act === "push" && remote === "push" ? "푸시하는 중…" : ACT_LABEL[act]}
    </StepButton>
  );
}

/** The button for what comes next, for where the card with all of its rows is not. Nothing where that is not one thing to press. */
export function NextStep({ workspace }: { workspace: string }) {
  const act = useFlowStep(workspace)?.act;
  const { data: flow } = useWorkspaceFlow(workspace);
  const task = useTaskOf(workspace);
  const worktree = useMadeWorktree(workspace, flow, task);
  if (!act || (act === "clean" && !worktree)) return null;
  // Another button for another step: the focus must not stay on one that does something else now.
  return <ActButton key={act} act={act} workspace={workspace} task={task?.id} worktree={worktree} next />;
}
