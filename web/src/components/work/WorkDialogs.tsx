// The dialogs about a task or a note, over whatever screen opened them.
import type { WorkDialog } from "../../store/ui/work";
import { useUI } from "../../store/ui-store";
import { removeNote, removeTask } from "../../store/work-actions";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { AssignDialog } from "./AssignDialog";
import { NewTaskDialog } from "./NewTaskDialog";
import { TaskScheduleDialog } from "./TaskScheduleDialog";

export function WorkDialogs() {
  const dialog = useUI((s) => s.workDialog);
  const close = () => useUI.getState().setWorkDialog(null);
  switch (dialog?.kind) {
    case "new":
      return <NewTaskDialog project={dialog.project} draft={dialog.draft} onClose={close} />;
    case "assign":
      return <AssignDialog task={dialog.task} onClose={close} />;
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
  const name = dialog.kind === "remove" ? `#${dialog.task.number} ${dialog.task.title}` : dialog.note.title;
  return (
    <ConfirmDialog
      open
      onOpenChange={onClose}
      danger
      title={dialog.kind === "remove" ? "작업 삭제" : "메모 삭제"}
      description={
        dialog.kind === "remove"
          ? `‘${name}’ 작업을 댓글, 기록과 함께 삭제합니다. 맡은 세션의 대화는 그대로 남습니다. 삭제한 작업은 되돌릴 수 없습니다.`
          : `‘${name}’ 메모를 삭제합니다. 삭제한 메모는 되돌릴 수 없습니다.`
      }
      confirmLabel="삭제"
      onConfirm={async () => {
        const gone = dialog.kind === "remove" ? await removeTask(dialog.task) : await removeNote(dialog.note);
        const ui = useUI.getState();
        if (gone && ui.workItem?.id === item.id) ui.showWorkItem(null);
      }}
    />
  );
}
