// The end of a flow: the merge, and putting away what was made for the work.
import type { PullRepository, PullRequest, WorkspaceFlow } from "../../lib/flow";
import { isOpen } from "../../lib/work";
import type { ListedTask } from "../../store/work";
import { finishTask } from "../../store/work-actions";
import type { FlowAct } from "./flow-step";
import { goneOn, mergeState } from "./flow-words";
import { FlowRow, StepButton } from "./FlowRow";
import { ActButton } from "./NextStep";
import { useMadeWorktree } from "./workspace-of";

export function MergeRow({ workspace, task, pull, repository, next }: { workspace: string; task?: string; pull: PullRequest; repository?: PullRepository; next?: FlowAct }) {
  const { can, mark, text } = mergeState(pull, repository);
  return (
    // What is only here is pushed first: the merge would go without it.
    <FlowRow name="병합" mark={mark} actions={can && <ActButton act="merge" workspace={workspace} task={task} next={next === "merge" && mark === "ok"} />}>
      {text}
    </FlowRow>
  );
}

/** What a merge leaves to do: the task is done when the user says so, and the Worktree has served. */
export function useLeftovers(workspace: string, flow: WorkspaceFlow | undefined, pull: PullRequest, task?: ListedTask) {
  const worktree = useMadeWorktree(workspace, flow, task);
  const unfinished = task && isOpen(task) ? task : undefined;
  const gone = flow && worktree && goneOn(flow, pull);
  const words = [
    unfinished && `#${unfinished.number} 작업이 아직 열려 있습니다.`,
    worktree && (gone ? "이 Worktree에 병합하지 않은 내용이 있습니다." : "이 Worktree는 이제 정리해도 됩니다."),
  ].filter((text) => typeof text === "string");
  return { text: words.join(" "), unfinished, worktree, gone };
}

/** `dialog`: at the end of one, where the main button comes last. */
export function LeftoverSteps({ workspace, left: { unfinished, worktree, gone }, dialog }: { workspace: string; left: ReturnType<typeof useLeftovers>; dialog?: boolean }) {
  const size = dialog ? "md" : undefined;
  const finish = unfinished && (
    <StepButton key="finish" primary size={size} onClick={() => void finishTask(unfinished)}>
      작업 완료
    </StepButton>
  );
  const clean = worktree && <ActButton key="clean" act="clean" workspace={workspace} worktree={worktree} next={!unfinished && !gone} size={size} />;
  return dialog ? [clean, finish] : [finish, clean];
}

export function CleanRow({ workspace, flow, pull, task }: { workspace: string; flow: WorkspaceFlow; pull: PullRequest; task?: ListedTask }) {
  const left = useLeftovers(workspace, flow, pull, task);
  return (
    <FlowRow name="정리" mark={left.text ? "look" : "ok"} actions={left.text && <LeftoverSteps workspace={workspace} left={left} />}>
      {left.text || "모두 마쳤습니다."}
    </FlowRow>
  );
}
