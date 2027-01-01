import { useContext } from "react";
import { FileDiff } from "lucide-react";
import type { WorkspaceFlow } from "../../lib/flow";
import { useUI } from "../../store/ui-store";
import type { FlowAct } from "./flow-step";
import { filesText, onDefault } from "./flow-words";
import { FlowRow, StepButton } from "./FlowRow";
import { LineCounts } from "./LineCounts";
import { ActButton, CardOf } from "./NextStep";

export function ChangeRow({ workspace, session, flow, next }: { workspace: string; session?: string; flow: WorkspaceFlow; next?: FlowAct }) {
  const { changed, open, ahead = 0, commits, baseBranch } = flow;
  const some = Boolean(changed.files || ahead);
  // Elsewhere the row of the pull request has it: there a push is a step to one.
  const push = onDefault(flow) && Boolean(flow.pushed && flow.unpushed);
  const card = useContext(CardOf);
  const review = (since?: "open") => useUI.getState().setFlowDialog({ kind: "review", workspace, session, since, card });
  return (
    <FlowRow
      name="변경"
      mark={some ? "ok" : "none"}
      actions={
        (some || push) && (
          <>
            {some && (
              <StepButton onClick={() => review()}>
                <FileDiff size={12} aria-hidden /> 검토
              </StepButton>
            )}
            {push && <ActButton act="push" workspace={workspace} next={next === "push"} />}
          </>
        )
      }
    >
      {some ? (
        <>
          <p className="text-text">
            {filesText(changed)}
            <LineCounts of={changed} className="ml-1.5 empty:hidden" />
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
