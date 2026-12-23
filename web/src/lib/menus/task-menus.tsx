// The menu of a task: in the lists, on the board and in its detail.
import { CalendarPlus, CircleCheck, Flag, ListTree, MessageSquare, Send, Trash2 } from "lucide-react";
import type { MenuNode } from "../../ui/menu-model";
import { assignedSession, PRIORITY_LABEL, STATUS_LABEL, statusChoices, type TaskPriority, type TaskRow, type TaskStatus } from "../work";

const ICON = 13;

export interface TaskMenuActions {
  /** Left out where the task is already open. */
  open?: () => void;
  assign: () => void;
  schedule: () => void;
  openSession: (key: string) => void;
  setStatus: (status: TaskStatus) => void;
  setPriority: (priority: TaskPriority) => void;
  /** Asks first. */
  remove: () => void;
}

export function buildTaskMenu(task: Pick<TaskRow, "status" | "priority" | "links">, a: TaskMenuActions): MenuNode[] {
  const done = task.status === "done";
  const session = assignedSession(task)?.target;
  const finished = "완료한 작업입니다. 상태를 먼저 바꾸세요";
  return [
    ...(a.open ? [{ id: "open", label: "열기", icon: <ListTree size={ICON} />, onSelect: a.open }] : []),
    ...(session ? [{ id: "session", label: "맡은 세션 열기", icon: <MessageSquare size={ICON} />, onSelect: () => a.openSession(session) }] : []),
    { id: "assign", label: session ? "다시 맡기기…" : "맡기기…", icon: <Send size={ICON} />, disabled: done, reason: finished, onSelect: a.assign },
    { id: "schedule", label: "예약하기…", icon: <CalendarPlus size={ICON} />, disabled: done, reason: finished, onSelect: a.schedule },
    "separator",
    {
      id: "status",
      label: "상태 바꾸기",
      icon: <CircleCheck size={ICON} />,
      items: statusChoices(task.status).map((status) => ({ id: `status-${status}`, label: STATUS_LABEL[status], onSelect: () => a.setStatus(status) })),
    },
    {
      id: "priority",
      label: "우선순위",
      icon: <Flag size={ICON} />,
      items: ([1, 0, -1] as const).map((p) => ({ id: `priority-${p}`, label: PRIORITY_LABEL[p], checked: p === task.priority, onSelect: () => a.setPriority(p) })),
    },
    "separator",
    { id: "remove", label: "삭제…", icon: <Trash2 size={ICON} />, danger: true, onSelect: a.remove },
  ];
}
