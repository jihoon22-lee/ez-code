import { FileDiff } from "lucide-react";
import type { FlowNumbers, WorkspaceFlow } from "../../lib/flow";
import { useUI } from "../../store/ui-store";
import { filesText } from "./flow-words";
import { FlowRow, StepButton } from "./FlowRow";

export function ChangeRow({ workspace, session, flow }: { workspace: string; session?: string; flow: WorkspaceFlow }) {
  const { changed, open, ahead = 0, commits, baseBranch } = flow;
  const some = Boolean(changed.files || ahead);
  const review = (since?: "open") => useUI.getState().setFlowDialog({ kind: "review", workspace, session, since });
  return (
    <FlowRow
      name="변경"
      mark={some ? "ok" : "none"}
      actions={
        some && (
          <StepButton onClick={() => review()}>
            <FileDiff size={12} aria-hidden /> 검토
          </StepButton>
        )
      }
    >
      {some ? (
        <>
          <p className="text-text">
            <Numbers of={changed} />
            {ahead > 0 && `, 커밋 ${ahead}개`}
          </p>
          {commits?.[0] && (
            <p className="truncate" title={commits[0].subject}>
              마지막 커밋: {commits[0].subject}
            </p>
          )}
          {open.files ? (
            <p>
              {ahead ? (
                // The review begins with the commits. This is the way to the rest.
                <button type="button" title="커밋하지 않은 변경만 검토" onClick={() => review("open")} className="touch-hit underline underline-offset-2 hover:text-text cursor-pointer">
                  커밋하지 않은 {filesText(open)}
                </button>
              ) : (
                "아직 커밋하지 않았습니다."
              )}
            </p>
          ) : null}
        </>
      ) : (
        <p>{baseBranch ? `${baseBranch} 브랜치와 다른 내용이 없습니다.` : "커밋하지 않은 변경이 없습니다."}</p>
      )}
    </FlowRow>
  );
}

function Numbers({ of }: { of: FlowNumbers }) {
  return (
    <>
      {filesText(of)}
      {of.added || of.deleted ? (
        <span className="ml-1.5 tabular-nums">
          <span className="text-success">+{(of.added ?? 0).toLocaleString("ko-KR")}</span> <span className="text-danger">−{(of.deleted ?? 0).toLocaleString("ko-KR")}</span>
        </span>
      ) : null}
    </>
  );
}
