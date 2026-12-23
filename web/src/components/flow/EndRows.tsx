// The end of a flow: the merge, and putting away what was made for the work.
import { FolderArchive, GitMerge } from "lucide-react";
import type { PullRepository, PullRequest, WorkspaceFlow } from "../../lib/flow";
import { isOpen } from "../../lib/work";
import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { finishTask } from "../../store/work-actions";
import { goneOn, mergeState } from "./flow-words";
import { FlowRow, StepButton } from "./FlowRow";
import { useMadeWorktree } from "./workspace-of";

export function MergeRow({ workspace, pull, repository }: { workspace: string; pull: PullRequest; repository?: PullRepository }) {
  const { can, mark, text } = mergeState(pull, repository);
  return (
    <FlowRow
      name="병합"
      mark={mark}
      actions={
        can && (
          <StepButton primary={mark === "ok"} onClick={() => useUI.getState().setFlowDialog({ kind: "merge", workspace })}>
            <GitMerge size={12} aria-hidden /> 병합
          </StepButton>
        )
      }
    >
      {text}
    </FlowRow>
  );
}

/** After the merge: the task is done when the user says so, and the Worktree has served. */
export function CleanRow({ workspace, flow, pull, task }: { workspace: string; flow: WorkspaceFlow; pull: PullRequest; task?: ListedTask }) {
  const worktree = useMadeWorktree(workspace, flow, task);
  const unfinished = task && isOpen(task);
  const left = [unfinished && `#${task.number} 작업이 아직 열려 있습니다.`, worktree && (goneOn(flow, pull) ? "이 Worktree에 병합하지 않은 내용이 있습니다." : "이 Worktree는 이제 정리해도 됩니다.")].filter(Boolean);
  return (
    <FlowRow
      name="정리"
      mark={left.length ? "look" : "ok"}
      actions={
        <>
          {unfinished && (
            <StepButton primary onClick={() => void finishTask(task)}>
              작업 완료
            </StepButton>
          )}
          {worktree && (
            <StepButton onClick={() => useUI.getState().setFlowDialog({ kind: "reclaim", worktree })}>
              <FolderArchive size={12} aria-hidden /> Worktree 정리
            </StepButton>
          )}
        </>
      }
    >
      {left.join(" ") || "모두 마쳤습니다."}
    </FlowRow>
  );
}
