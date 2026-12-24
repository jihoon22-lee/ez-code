// The dialogs about a task or a note, over whatever screen opened them.
import type { WorkDialog } from "../../store/ui/work";
import { useUI } from "../../store/ui-store";
import { removeNote, removeTask } from "../../store/work-actions";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { AssignDialog } from "./AssignDialog";
import { HandoffDialog } from "./HandoffDialog";
import { NewTaskDialog } from "./NewTaskDialog";
import { TaskReviewDialog } from "./TaskReviewDialog";
import { TaskScheduleDialog } from "./TaskScheduleDialog";

export function WorkDialogs() {
  const dialog = useUI((s) => s.workDialog);
  const close = () => useUI.getState().setWorkDialog(null);
  switch (dialog?.kind) {
    case "new":
      return <NewTaskDialog project={dialog.project} draft={dialog.draft} onClose={close} />;
    case "assign":
      return <AssignDialog task={dialog.task} fresh={dialog.fresh} onClose={close} />;
    case "review":
      return <TaskReviewDialog task={dialog.task} onClose={close} />;
    case "handoff":
      return <HandoffDialog session={dialog.session} onClose={close} />;
    case "schedule":
      return <TaskScheduleDialog task={dialog.task} onClose={close} />;
    case "remove":
    case "remove-note":
      return <RemoveDialog dialog={dialog} onClose={close} />;
  }
  return null;
}

function RemoveDialog({ dialog, onClose }: { dialog: Extract<WorkDialog, { kind: "remove" | "remove-note" }>; onClose: () => void }) {
  const item = dialog.kind === "remove" ? dialog.task : dialog.note;
  return (
    <ConfirmDialog
      open
      onOpenChange={onClose}
      danger
      {...removeWords(dialog)}
      onConfirm={async () => {
        const gone = dialog.kind === "remove" ? await removeTask(dialog.task) : await removeNote(dialog.note);
        const ui = useUI.getState();
        if (gone && ui.workItem?.id === item.id) ui.showWorkItem(null);
      }}
    />
  );
}

function removeWords(dialog: Extract<WorkDialog, { kind: "remove" | "remove-note" }>) {
  if (dialog.kind === "remove-note") {
    return { title: "메모 삭제", confirmLabel: "삭제", description: `‘${dialog.note.title}’ 메모를 삭제합니다. 삭제한 메모는 되돌릴 수 없습니다.` };
  }
  const name = `#${dialog.task.number} ${dialog.task.title}`;
  if (dialog.task.status === "proposed") {
    return { title: "제안 거절", confirmLabel: "거절", description: `에이전트가 제안한 ‘${name}’ 작업을 목록에서 지웁니다. 지운 제안은 되돌릴 수 없습니다.` };
  }
  return {
    title: "작업 삭제",
    confirmLabel: "삭제",
    description: `‘${name}’ 작업을 댓글, 기록과 함께 삭제합니다. 맡은 세션의 대화는 그대로 남습니다. 삭제한 작업은 되돌릴 수 없습니다.`,
  };
}
