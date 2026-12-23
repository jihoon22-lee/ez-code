// How far the work in a Workspace is, with the next step of each part. A part
// that is not reached yet is not there, or says so quietly.
import { useWorkspaceFlow, usePull, workspaceFlow } from "../../store/flow";
import { refusalText } from "../../store/work-actions";
import { Trouble } from "../work/detail-parts";
import { ChangeRow } from "./ChangeRow";
import { CheckRow } from "./CheckRow";
import { CiRow } from "./CiRow";
import { CleanRow, MergeRow } from "./EndRows";
import { onDefault } from "./flow-words";
import { PullRow } from "./PullRow";
import { useAskedPull } from "./use-asked-pull";
import { usePlace, useTaskOf } from "./workspace-of";

export function FlowCard({ workspace, session, task: id }: { workspace: string; session?: string; task?: string }) {
  const { data: flow, error, loading } = useWorkspaceFlow(workspace);
  const { repository, view } = usePull(flow);
  const asking = useAskedPull(workspace, flow);
  const { project } = usePlace(workspace);
  const task = useTaskOf(workspace, id);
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
    <div className="space-y-2">
      {error !== undefined && <Trouble text={`새로 읽지 못해 이전 상태를 보여 줍니다. ${refusalText(error)}`} action="다시 시도" onAction={again} />}
      <ul className="rounded-lg border border-border bg-bg">
        {flow.git && <ChangeRow workspace={workspace} session={session} flow={flow} />}
        <CheckRow workspace={workspace} project={project.id} checks={flow.checks} />
        {flow.git && !onDefault(flow) && (
          <PullRow workspace={workspace} project={project.id} task={task?.id} flow={flow} repository={repository} view={view} asking={asking} />
        )}
        {pull?.state === "open" && <CiRow workspace={workspace} session={session} pull={pull} />}
        {pull?.state === "open" && <MergeRow workspace={workspace} pull={pull} repository={repository} />}
        {pull?.state === "merged" && <CleanRow workspace={workspace} flow={flow} pull={pull} task={task} />}
      </ul>
    </div>
  );
}
