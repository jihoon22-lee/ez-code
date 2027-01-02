// Taking a Project off the list: what that leaves where it is, and what goes.
import { Unplug } from "lucide-react";
import type { Project } from "../../lib/types";
import { useUI } from "../../store/ui-store";
import { Button } from "../../ui/primitives";
import { Group, Row } from "./SettingsFrame";

export function ProjectRemoval({ project }: { project: Project }) {
  return (
    <Group>
      <Row
        title="남는 것"
        detail="로컬 폴더와 Git 저장소, 에이전트의 대화 기록. 작업과 메모는 같은 폴더를 다시 등록하면 다시 보입니다."
      />
      <Row
        title="없어지는 것"
        detail="목록의 이 프로젝트와 여기서 정한 것. 저장소 설정의 신뢰, 다른 프로젝트를 쓰도록 한 허락, 등록한 명령이 들어갑니다. 예약과 보내지 않은 메시지는 지우고, 열린 터미널은 닫습니다."
      />
      <Row detail="실행 중인 세션이나 답을 기다리는 요청이 있으면 먼저 끝내야 합니다. 누르면 남은 것을 모두 보여 주고, 확인한 뒤에 해제합니다.">
        <Button variant="danger" className="ml-auto" onClick={() => useUI.getState().setFlowDialog({ kind: "removal", project: project.id })}>
          <Unplug size={13} aria-hidden /> 등록 해제
        </Button>
      </Row>
    </Group>
  );
}
