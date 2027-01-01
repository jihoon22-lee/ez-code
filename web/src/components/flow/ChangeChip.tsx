import type { Session } from "../../lib/types";
import { cn } from "../../lib/utils";
import { TITLE_CHIP } from "../title-chip";
import { actLabel, type FlowStep } from "./flow-step";
import { LineCounts } from "./LineCounts";
import { showStep, useFlowStep } from "./use-flow-step";

const TONE: Record<NonNullable<FlowStep["tone"]>, string> = { ok: "text-success", bad: "text-danger", run: "text-status-running" };

/**
 * How far the work is where the session works, and the way to it. It is told
 * of the Workspace: two sessions in one folder have the same.
 */
export function ChangeChip({ session }: { session: Pick<Session, "project" | "workspace"> }) {
  const step = useFlowStep(session.workspace);
  if (!step) return null;
  const next = actLabel(step);
  return (
    <button
      type="button"
      data-change-chip
      title={`${step.says}\n변경 도구에서 보기`}
      onClick={() => showStep(session, step)}
      className={`${TITLE_CHIP} shrink-0 whitespace-pre px-2 tabular-nums`}
    >
      {step.pull && <span className={cn(step.text && "text-dim")}>{`PR #${step.pull}${step.text ? " · " : ""}`}</span>}
      <span className={step.tone && TONE[step.tone]}>{step.text}</span>
      {/* A narrow pane has the state. The rest is in the change tool. */}
      {step.lines && (
        <span className="hidden @md/pane:inline">
          {" "}
          <LineCounts of={step.lines} />
        </span>
      )}
      {next && <span className="hidden @md/pane:inline">{` · ${next}`}</span>}
    </button>
  );
}
