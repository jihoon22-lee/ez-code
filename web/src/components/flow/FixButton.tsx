// What can be done about a check that failed, and what becomes of it already.
import { Wrench } from "lucide-react";
import type { ComponentProps } from "react";
import type { FlowRetry } from "../../lib/flow";
import type { FailedCheck } from "../../store/ui/flow";
import { useUI } from "../../store/ui-store";
import { checkName, useFailureSent } from "./failed-check";
import { retryText } from "./flow-words";
import { StepButton } from "./FlowRow";

interface Props {
  failed: FailedCheck;
  retry?: FlowRetry;
}

/** That it went to a session or will; nothing of one that waits for the user. */
export function FailureNote({ failed, retry, className }: Props & { className?: string }) {
  const sent = useFailureSent(failed);
  if (!retry && !sent) return null;
  return <p className={className}>{retry ? retryText(retry) : "세션에 보냈습니다."}</p>;
}

/** Writes a message about it for a session, which the user reads first. Not there while the automatic retry sees to it: the session would get it twice. */
export function FixButton({ failed, retry, workspace, session, ...button }: Props & { workspace: string; session?: string } & Pick<ComponentProps<typeof StepButton>, "primary" | "size">) {
  const label = useFailureSent(failed) ? "다시 보내기" : "고치게 하기";
  if (retry) return null;
  return (
    <StepButton {...button} aria-label={`${checkName(failed)} ${label}`} onClick={() => useUI.getState().setFlowDialog({ kind: "failure", workspace, failed, session })}>
      <Wrench size={11} aria-hidden /> {label}
    </StepButton>
  );
}
