// Taking a Project off the list: what that leaves where it is, and what goes.
import { useState } from "react";
import { Trash2 } from "lucide-react";
import type { Project } from "../../lib/types";
import { workspaceLabel } from "../../lib/utils";
import { unsavedLossNotice, useDirtyEditors } from "../../store/editor-buffers";
import { unregisterProject } from "../../store/project-actions";
import { useRemovalImpact } from "../../store/removal-impact";
import { useUI } from "../../store/ui-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Button } from "../../ui/primitives";
import { Group, Row } from "./SettingsFrame";

export function ProjectRemoval({ project }: { project: Project }) {
  const [asking, setAsking] = useState(false);
  const impact = useRemovalImpact(asking ? { project: project.id } : null);
  const unsaved = useDirtyEditors();
  const label = (id: string) => {
    const ws = project.workspaces.find((w) => w.id === id);
    return ws ? workspaceLabel(ws) : id;
  };
  const loss = unsavedLossNotice(unsaved, project.workspaces.map((w) => w.id), project.workspaces.length > 1 ? label : undefined);

  async function unregister() {
    if (!(await unregisterProject(project))) return;
    const { mainView, projectShown, openOverview } = useUI.getState();
    if (mainView === "project" && projectShown.id === project.id) openOverview();
  }

  return (
    <Group>
      <Row
        title="남는 것"
        detail="로컬 폴더와 Git 저장소, 에이전트의 대화 기록. 작업과 메모는 같은 폴더를 다시 등록하면 다시 보입니다."
      />
      <Row
        title="없어지는 것"
        detail="목록의 이 프로젝트와 여기서 정한 것. 저장소 설정의 신뢰, 다른 프로젝트를 쓰도록 한 허락, 등록한 명령이 들어갑니다."
      />
      <Row detail="실행 중인 세션, 답을 기다리는 요청, 열린 터미널이 있으면 해제하지 않고 이유를 알립니다.">
        <Button variant="danger" size="32" className="touch-hit ml-auto" onClick={() => setAsking(true)}>
          <Trash2 size={13} aria-hidden /> 등록 해제
        </Button>
      </Row>
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        title="프로젝트 등록 해제"
        description={`"${project.name}" 프로젝트를 ez-code 목록에서 해제합니다.${loss ? `\n\n${loss}` : ""}${impact.note}`}
        disabled={impact.loading}
        confirmLabel="등록 해제"
        danger
        onConfirm={unregister}
      />
    </Group>
  );
}
