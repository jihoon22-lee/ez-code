import { Check } from "lucide-react";
import { STATUS_LABEL } from "../../lib/work";
import { useUI } from "../../store/ui-store";
import { useSessionTasks, type ListedTask } from "../../store/work";
import { finishTask } from "../../store/work-actions";
import { ActionMenu } from "../../ui/action-menu";
import type { MenuNode } from "../../ui/menu-model";
import { Button } from "../../ui/primitives";
import { TITLE_CHIP } from "../title-chip";
import { CriteriaCount, criteriaText, StatusMark } from "./parts";

const openTask = ({ project, id }: ListedTask) => useUI.getState().openWork(undefined, { kind: "task", project, id });

/** The same in the menu of a phone, whose line has no room for them. */
export function taskEntries(tasks: readonly ListedTask[]): MenuNode[] {
  return tasks.flatMap((task) => {
    const open: MenuNode = {
      id: `task-${task.number}`,
      label: `#${task.number} ${task.title}`,
      icon: <StatusMark status={task.status} size={13} />,
      detail: [STATUS_LABEL[task.status], criteriaText(task)].filter(Boolean).join(" · "),
      onSelect: () => openTask(task),
    };
    return task.status === "review" ? [open, { id: `task-done-${task.number}`, label: `#${task.number} 완료`, icon: <Check size={13} />, onSelect: () => void finishTask(task) }] : [open];
  });
}

/** The task a session was given: where it stands, the way to it, and 완료 when the user is to check it. */
export function SessionTaskChip({ sessionKey }: { sessionKey: string }) {
  const [task, ...others] = useSessionTasks(sessionKey);
  if (!task) return null;
  return (
    // Only the title can give way, and a narrow pane does not show it.
    <div data-session-task={task.number} className="flex items-center justify-end gap-1 touch:gap-[12px] min-w-0 max-w-[60%] shrink-0 @lg/pane:shrink">
      <button type="button" title={`#${task.number} ${task.title}\n작업 열기`} onClick={() => openTask(task)} className={`${TITLE_CHIP} min-w-0 shrink-0 @lg/pane:shrink gap-1.5 px-2`}>
        <StatusMark status={task.status} size={13} />
        <span className="shrink-0 tabular-nums">#{task.number}</span>
        {/* A narrow pane has room for the number only. */}
        <span className="sr-only @lg/pane:not-sr-only @lg/pane:truncate">{task.title}</span>
        <CriteriaCount task={task} />
      </button>
      {others.length > 0 && (
        <ActionMenu
          header="이 세션이 맡은 다른 작업"
          items={others.map((t) => ({ id: `task-${t.number}`, label: `#${t.number} ${t.title}`, icon: <StatusMark status={t.status} size={13} />, onSelect: () => openTask(t) }))}
          trigger={
            <button type="button" aria-label={`맡은 다른 작업 ${others.length}개`} title={`맡은 다른 작업 ${others.length}개`} className={`${TITLE_CHIP} shrink-0 justify-center px-1.5 touch:min-w-[32px] tabular-nums`}>
              +{others.length}
            </button>
          }
        />
      )}
      {task.status === "review" && (
        <Button size="24" className="shrink-0" aria-label={`#${task.number} 완료`} onClick={() => void finishTask(task)}>
          완료
        </Button>
      )}
    </div>
  );
}
