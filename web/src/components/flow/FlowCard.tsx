// How far the work in a Workspace is, with the next step of each part. A part
// that is not reached yet is not there, or says so quietly.
import { useEffect, useRef } from "react";
import { useWorkspaceFlow, usePull, workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { Trouble } from "../work/detail-parts";
import { ChangeRow } from "./ChangeRow";
import { CheckRow } from "./CheckRow";
import { CiRow } from "./CiRow";
import { CleanRow, MergeRow } from "./EndRows";
import { onDefault } from "./flow-words";
import { CardOf } from "./NextStep";
import { PullRow } from "./PullRow";
import { useAskedPull } from "./use-asked-pull";
import { useFlowStep } from "./use-flow-step";
import { usePlace, useTaskOf } from "./workspace-of";

/** `task`: the one in whose details the card is. */
export function FlowCard({ workspace, session, task: id }: { workspace: string; session?: string; task?: string }) {
  const { data: flow, error, loading } = useWorkspaceFlow(workspace);
  const { repository, view } = usePull(flow);
  const asking = useAskedPull(workspace, flow);
  const { project } = usePlace(workspace);
  const task = useTaskOf(workspace, id);
  const next = useFlowStep(workspace)?.act;
  const list = useRef<HTMLUListElement>(null);
  const target = useUI((s) => (s.flowTarget?.workspace === workspace && s.flowTarget.card === id ? s.flowTarget : null));
  useEffect(() => {
    if (!target || !flow) return;
    const row = (name: string) => list.current?.querySelector<HTMLElement>(`[data-flow-row="${name}"]`);
    const at = row(target.row);
    // What a pull request that was just made brings comes with the read that is on its way.
    if (!at && loading) return;
    useUI.getState().clearFlowTarget();
    const shown = at ?? row("PR");
    if (shown) pointOut(shown);
  }, [target, flow, loading]);
  const again = () => void workspaceFlow.reload(workspace);

  if (!project) return null;
  if (!flow) {
    return error && !loading ? (
      <Trouble text={`변경과 검사를 읽지 못했습니다. ${refusalText(error)}`} action="다시 시도" onAction={again} />
    ) : (
      <p role="status" className="text-[12.5px] text-faint">
        변경과 검사를 확인하는 중…
      </p>
    );
  }
  const pull = flow.login && !onDefault(flow) ? view?.pull : undefined;
  return (
    <CardOf value={id}>
      <div className="space-y-2">
        {error !== undefined && <Trouble text={`새로 읽지 못해 이전 상태를 보여 줍니다. ${refusalText(error)}`} action="다시 시도" onAction={again} />}
        <ul ref={list} className="rounded-lg border border-border bg-bg">
          {flow.git && <ChangeRow workspace={workspace} session={session} flow={flow} next={next} />}
          <CheckRow workspace={workspace} session={session} project={project.id} checks={flow.checks} />
          {flow.git && !onDefault(flow) && (
            <PullRow workspace={workspace} project={project.id} task={task?.id} flow={flow} repository={repository} view={view} asking={asking} next={next} />
          )}
          {pull?.state === "open" && <CiRow workspace={workspace} session={session} pull={pull} />}
          {pull?.state === "open" && <MergeRow workspace={workspace} task={task?.id} pull={pull} repository={repository} next={next} />}
          {pull?.state === "merged" && <CleanRow workspace={workspace} flow={flow} pull={pull} task={task} />}
        </ul>
      </div>
    </CardOf>
  );
}

/** Brings a row in sight, has it stand out for a moment and gives it the focus: its buttons come next. */
function pointOut(row: HTMLElement) {
  row.scrollIntoView({ block: "nearest" });
  row.dataset.found = "";
  setTimeout(() => delete row.dataset.found, 1800);
  // After the sheet of a phone has taken it, or a dialog that closes has given it back.
  requestAnimationFrame(() => setTimeout(() => row.focus({ preventScroll: true })));
}
