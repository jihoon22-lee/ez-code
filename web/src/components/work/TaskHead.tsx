// The line on top of an open task: what it is, its state, and the one step
// that comes next.
import { ChevronDown, MoreHorizontal, X } from "lucide-react";
import { buildTaskMenu } from "../../lib/menus/task-menus";
import { assignedSession, STATUS_LABEL, statusChoices, type TaskPriority, type TaskStatus } from "../../lib/work";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { ActionMenu, type MenuNode } from "../../ui/action-menu";
import { Button, IconButton } from "../../ui/primitives";
import { StatusMark } from "./parts";
import { taskActions } from "./task-actions";
import type { TaskEditor } from "./task-editor";

export function TaskHead({ task, editor, onTrouble, onClose }: { task: ListedTask; editor: TaskEditor; onTrouble: (text: string) => void; onClose: () => void }) {
  const project = useAppStore((s) => s.projects.find((p) => p.id === task.project)?.name ?? "");
  const setStatus = async (status: TaskStatus) => {
    const outcome = await editor.set("status", status, task.status);
    // The header shows by now what the others made of it.
    onTrouble(outcome.ok ? "" : "problem" in outcome ? outcome.problem : `그사이 다른 곳에서 ‘${STATUS_LABEL[outcome.theirs]}’ 상태가 되었습니다. 확인한 뒤 다시 바꾸세요.`);
  };
  const setPriority = async (priority: TaskPriority) => {
    const outcome = await editor.set("priority", priority, task.priority);
    onTrouble(outcome.ok ? "" : "problem" in outcome ? outcome.problem : "그사이 다른 곳에서 우선순위가 바뀌었습니다. 확인한 뒤 다시 바꾸세요.");
  };
  const menu = () => buildTaskMenu(task, { ...taskActions(task, { open: false }), setStatus: (s) => void setStatus(s), setPriority: (p) => void setPriority(p) });
  const states = (): MenuNode[] =>
    statusChoices(task.status).map((status) => ({ id: status, label: STATUS_LABEL[status], icon: <StatusMark status={status} />, onSelect: () => void setStatus(status) }));

  return (
    <header className="sticky top-0 z-10 flex flex-wrap items-center gap-x-1.5 gap-y-2 touch:gap-y-[12px] border-b border-border bg-bg @4xl/work:bg-panel px-4 @2xl/work:px-5 py-2">
      <span className="text-13 font-mono text-dim tabular-nums">#{task.number}</span>
      <ActionMenu
        align="start"
        header="상태 바꾸기"
        items={states}
        trigger={
          <button
            type="button"
            aria-label={`상태 ${STATUS_LABEL[task.status]}, 바꾸기`}
            className="touch-hit inline-flex items-center gap-1 h-32px px-2 rounded-md text-13 font-medium text-text hover:bg-panel2 cursor-pointer"
          >
            <StatusMark status={task.status} label />
            <ChevronDown size={12} className="text-faint" aria-hidden />
          </button>
        }
      />
      <span className="flex-1 min-w-0 truncate text-13 text-dim" title={project}>
        {project}
      </span>
      {/* Two steps get a row of their own where the panel is narrow. */}
      <div className={cn("flex gap-1.5", (task.status === "review" || task.status === "proposed") && "order-last w-full *:flex-1 @md/task:order-none @md/task:w-auto @md/task:*:flex-none")}>
        <NextStep task={task} setStatus={setStatus} />
      </div>
      <div className="flex items-center touch:gap-[12px]">
        <ActionMenu
          header={`#${task.number} ${task.title}`}
          items={menu}
          trigger={
            <IconButton aria-label="작업 메뉴">
              <MoreHorizontal size={15} />
            </IconButton>
          }
        />
        <IconButton aria-label="작업 닫기" onClick={onClose}>
          <X size={16} />
        </IconButton>
      </div>
    </header>
  );
}

/** The step that brings the task on, by where it stands. */
function NextStep({ task, setStatus }: { task: ListedTask; setStatus: (status: TaskStatus) => Promise<void> }) {
  const session = assignedSession(task)?.target;
  const known = useAppStore((s) => Boolean(session && s.sessionsByKey[session]));
  const { setWorkDialog, openSession } = useUI.getState();
  const assign = () => setWorkDialog({ kind: "assign", task });
  switch (task.status) {
    case "proposed":
      return (
        <>
          <Button variant="primary" onClick={() => void setStatus("todo")}>
            받아들이기
          </Button>
          <Button onClick={() => setWorkDialog({ kind: "remove", task })}>거절</Button>
        </>
      );
    case "review":
      return (
        <>
          <Button variant="primary" onClick={() => void setStatus("done")}>
            완료
          </Button>
          <Button onClick={assign}>{session ? "다시 맡기기" : "맡기기"}</Button>
        </>
      );
    case "done":
      return <Button onClick={() => void setStatus("todo")}>다시 열기</Button>;
    case "doing":
      if (session && known) {
        return (
          <Button variant="primary" onClick={() => openSession(session)}>
            세션 열기
          </Button>
        );
      }
  }
  return (
    <Button variant="primary" onClick={assign}>
      {session ? "다시 맡기기" : "맡기기"}
    </Button>
  );
}
