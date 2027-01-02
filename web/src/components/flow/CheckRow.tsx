// The checks the user registered, as last run in this Workspace.
import { Play, ScrollText } from "lucide-react";
import { isActive, isFailure, runCheck, type FlowCheck } from "../../lib/flow";
import { useUI } from "../../store/ui-store";
import { Ago, Elapsed } from "../../ui/elapsed";
import { FailureNote, FixButton } from "./FixButton";
import { checksText, runState, type Mark } from "./flow-words";
import { FlowRow, MarkIcon, StepButton } from "./FlowRow";
import { useStep } from "./use-step";

/** What the whole row stands at: the worst of its checks. */
function markOf(checks: readonly FlowCheck[]): Mark {
  const marks = checks.map((c) => runState(c.run).mark);
  if (marks.includes("run")) return "run";
  if (marks.includes("bad")) return "bad";
  return marks.length && marks.every((m) => m === "ok") && !checks.some((c) => c.stale) ? "ok" : "none";
}

export function CheckRow({ workspace, session, project, checks }: { workspace: string; session?: string; project: string; checks: readonly FlowCheck[] }) {
  const [busy, step] = useStep(workspace);
  const idle = checks.filter((c) => !c.run || !isActive(c.run));
  const run = (name: string, which: readonly FlowCheck[]) =>
    step(name, "검사를 실행하지 못했습니다", async () => {
      for (const { id } of which) await runCheck(workspace, id);
    });
  if (!checks.length) {
    return (
      <FlowRow name="검사" mark="none" actions={<StepButton onClick={() => useUI.getState().setFlowDialog({ kind: "commands", project })}>검사 등록</StepButton>}>
        시험이나 린트 명령을 등록하면 여기에서 실행하고 결과를 볼 수 있습니다.
      </FlowRow>
    );
  }
  return (
    <FlowRow
      name="검사"
      mark={markOf(checks)}
      actions={
        checks.length > 1 &&
        idle.length > 0 && (
          <StepButton disabled={Boolean(busy)} onClick={() => void run("all", idle)}>
            <Play size={11} aria-hidden /> 모두 실행
          </StepButton>
        )
      }
      list={
        <ul className="space-y-2 touch:space-y-[12px]">
          {checks.map((c) => (
            <CheckLine key={c.id} workspace={workspace} session={session} check={c} disabled={Boolean(busy)} onRun={() => void run(c.id, [c])} />
          ))}
        </ul>
      }
    >
      {checksText(checks)}
    </FlowRow>
  );
}

interface LineProps {
  workspace: string;
  session?: string;
  check: FlowCheck;
  disabled: boolean;
  onRun: () => void;
}

function CheckLine({ workspace, session, check: { name, run, stale, retry }, disabled, onRun }: LineProps) {
  const { mark, text } = runState(run);
  const active = run && isActive(run);
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1.5 touch:gap-y-[12px]">
      <div className="min-w-0 flex-1 basis-40">
        <span className="flex items-baseline gap-1.5">
          <MarkIcon mark={mark} size={12} className="translate-y-0.5" />
          <span className="min-w-0 break-words">
            <span className="text-text">{name}</span> {text}
            {run?.state === "running" && run.started ? (
              <>
                , <Elapsed since={run.started} className="tabular-nums" />
              </>
            ) : (
              !active &&
              run?.ended && (
                <>
                  , <Ago at={run.ended} />
                </>
              )
            )}
          </span>
        </span>
        {stale && run && !active && <p className="pl-4.5 text-12 text-warning">그 뒤로 파일이 바뀌었습니다.</p>}
      </div>
      <span className="flex gap-1.5">
        {run && (
          <StepButton aria-label={`${name} 출력 보기`} onClick={() => useUI.getState().setFlowDialog({ kind: "output", run: run.id, session })}>
            <ScrollText size={11} aria-hidden /> 출력
          </StepButton>
        )}
        {!active && (
          <StepButton aria-label={`${name} 실행`} disabled={disabled} onClick={onRun}>
            <Play size={11} aria-hidden /> 실행
          </StepButton>
        )}
      </span>
      {run && isFailure(run) && (
        <div className="flex basis-full flex-wrap items-center gap-x-3 gap-y-1.5 pl-4.5">
          <FailureNote failed={{ run }} retry={retry} className="text-12" />
          <FixButton workspace={workspace} session={session} failed={{ run }} retry={retry} />
        </div>
      )}
    </li>
  );
}
