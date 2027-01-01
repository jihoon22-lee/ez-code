// What is registered to run in a Project.
import { projectCommands, useProjectCommands } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { Button } from "../../ui/primitives";
import { Group, Row, UnreadRow } from "./SettingsFrame";

export function ProjectCommands({ project }: { project: string }) {
  const { data, error, loading } = useProjectCommands(project);
  const prepare = data?.commands.find((c) => c.kind === "prepare");
  const checks = data?.commands.filter((c) => c.kind === "check") ?? [];
  return (
    <Group
      title="등록한 명령"
      note="여기에 등록한 것만 실행합니다. 저장소의 파일이나 에이전트는 바꿀 수 없습니다."
      action={data && (
        <Button size="24" className="touch-hit" onClick={() => useUI.getState().setFlowDialog({ kind: "commands", project })}>
          {prepare || checks.length ? "명령 고치기" : "명령 등록"}
        </Button>
      )}
    >
      {!data ? (
        error ? <UnreadRow text={refusalText(error)} busy={loading} onRetry={() => void projectCommands.reload(project)} /> : <Row detail="읽는 중…" />
      ) : (
        <>
          <Row title="준비 명령" detail={prepare ? <span className="font-mono">{prepare.script.trim().split("\n")[0]}</span> : "없음 · 새 Worktree에서 먼저 실행할 명령입니다."} />
          <Row title="검사" detail={checks.length ? checks.map((c) => c.name).join(", ") : "없음 · 변경을 확인하는 명령입니다."} />
        </>
      )}
    </Group>
  );
}
