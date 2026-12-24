// Whether failed checks go back to the session of an open task by themselves.
import { useProjectCommands } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { Switch } from "../../ui/primitives";
import { Trouble } from "./detail-parts";
import { RETRIES } from "./task-history";
import { useChoice, type FieldsProps } from "./TaskFields";

export function TaskRetry(props: FieldsProps) {
  const { task } = props;
  const [retry, setRetry] = useChoice(props, "retry", "검사 재시도 설정이");
  const { data } = useProjectCommands(task.project);
  const without = data && !data.commands.some((c) => c.kind === "check");
  if (task.status === "done" || (without && !retry)) return null;
  return (
    <div className="space-y-2">
      <Switch
        checked={retry}
        onChange={(on) => void setRetry(on)}
        label="검사가 실패하면 세션에 돌려보내기"
        description={`맡은 세션이 일을 마치면 등록한 검사를 실행하고, 실패하면 출력을 세션에 보내 고치게 합니다. 한 번 맡길 때 ${RETRIES}번까지 합니다.`}
      />
      {without && (
        <Trouble quiet text="이 프로젝트에 등록한 검사가 없어 실행할 것이 없습니다." action="검사 등록" onAction={() => useUI.getState().setFlowDialog({ kind: "commands", project: task.project })} />
      )}
    </div>
  );
}
