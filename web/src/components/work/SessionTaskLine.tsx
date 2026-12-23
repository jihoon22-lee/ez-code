import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { finishTask } from "../../store/work-actions";
import { Button } from "../../ui/primitives";
import { CriteriaCount, StatusMark } from "./parts";

/** The task a session was given, on top of its bar: where it stands, the way to it, and 완료 when the user is to check it. */
export function SessionTaskLine({ task }: { task: ListedTask }) {
  return (
    <div data-session-task={task.number} className="flex items-center gap-1 pr-1.5 border-b border-border last:border-b-0">
      <button
        type="button"
        title="작업 열기"
        onClick={() => useUI.getState().openWork(undefined, { kind: "task", project: task.project, id: task.id })}
        className="flex-1 min-w-0 flex items-center gap-2 px-3 py-1.5 text-left cursor-pointer hover:bg-panel2/60 -outline-offset-2"
      >
        <StatusMark status={task.status} size={13} label className="gap-2 text-text" />
        <span className="min-w-0 truncate text-dim">
          <span className="tabular-nums">#{task.number}</span> {task.title}
        </span>
        <CriteriaCount task={task} className="ml-auto" />
      </button>
      {task.status === "review" && (
        <Button size="xs" className="touch-hit" aria-label={`#${task.number} 완료`} onClick={() => void finishTask(task)}>
          완료
        </Button>
      )}
    </div>
  );
}
