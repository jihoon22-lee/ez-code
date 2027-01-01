// The parts that say what a task is at. The lists, the board, the calendar and
// a task's detail all draw a state, a due day and a criterion count with
// these, so they look and read the same everywhere.
import { ChevronDown, ChevronsUp, Circle, CircleAlert, CircleCheck, CirclePause, CirclePlay, ListChecks, Sparkles, type LucideIcon } from "lucide-react";
import { dayOf, dueState, dueText, STATUS_LABEL, type TaskPriority, type TaskRow, type TaskStatus } from "../../lib/work";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useProgress } from "../../store/progress";
import { useTimeText } from "../../ui/elapsed";
import { DoingLine, outcomeText, ProgressDot, stateLabel } from "../SessionProgress";

/** Each state has a shape of its own: the colour is never the only sign. */
const STATUS_LOOK: Record<TaskStatus, { icon: LucideIcon; tone: string }> = {
  proposed: { icon: Sparkles, tone: "text-violet" },
  todo: { icon: Circle, tone: "text-faint" },
  doing: { icon: CirclePlay, tone: "text-status-running" },
  review: { icon: CircleAlert, tone: "text-status-input" },
  done: { icon: CircleCheck, tone: "text-success" },
  held: { icon: CirclePause, tone: "text-faint" },
};

/** The state of a task. With `label` its name stands beside it; without, it is read out. */
export function StatusMark({ status, label = false, size = 14, className }: { status: TaskStatus; label?: boolean; size?: number; className?: string }) {
  const { icon: Icon, tone } = STATUS_LOOK[status];
  const name = STATUS_LABEL[status];
  return (
    <span className={cn("inline-flex items-center gap-1.5 shrink-0 whitespace-nowrap", className)} title={label ? undefined : name} data-task-status={status}>
      <Icon size={size} className={cn("shrink-0", tone)} role={label ? undefined : "img"} aria-label={label ? undefined : name} aria-hidden={label || undefined} />
      {label && name}
    </span>
  );
}

/** Today on this browser's calendar; draws again when the day changes. */
export function useToday(): string {
  return useTimeText(dayOf);
}

const DUE_TONE = { late: "text-danger font-medium", today: "text-warning font-medium", soon: "text-text", later: "text-dim" } as const;

/** When a task is due, near days in words. Nothing for one that is done or has no due day. */
export function DueLabel({ task, className }: { task: Pick<TaskRow, "due" | "status">; className?: string }) {
  const today = useToday();
  const state = dueState(task, today);
  if (!state || !task.due) return null;
  return (
    <time dateTime={task.due} title={`마감일 ${task.due}`} data-task-due={state} className={cn("shrink-0 whitespace-nowrap tabular-nums", DUE_TONE[state], className)}>
      {dueText(task.due, today)}
    </time>
  );
}

/** The same in words; nothing for a task without any. */
export function criteriaText({ met = 0, total }: Pick<TaskRow, "met" | "total">): string {
  return total ? `완료 조건 ${total}개 중 ${met}개 충족` : "";
}

/** "2/3": how many acceptance criteria are met. */
export function CriteriaCount({ task, className }: { task: Pick<TaskRow, "met" | "total">; className?: string }) {
  if (!task.total) return null;
  const met = task.met ?? 0;
  const text = criteriaText(task);
  return (
    <span className={cn("inline-flex items-center gap-1 shrink-0 tabular-nums", met === task.total ? "text-success" : "text-dim", className)} title={text}>
      <ListChecks size={13} aria-hidden />
      <span className="sr-only">{text}</span>
      <span aria-hidden>
        {met}/{task.total}
      </span>
    </span>
  );
}

/** Only for a priority that is not the usual one. */
export function PriorityMark({ priority, className }: { priority: TaskPriority; className?: string }) {
  if (priority === 0) return null;
  const high = priority === 1;
  const Icon = high ? ChevronsUp : ChevronDown;
  return (
    <span className={cn("inline-flex items-center gap-0.5 shrink-0 whitespace-nowrap", high ? "text-text font-medium" : "text-faint", className)}>
      <Icon size={13} aria-hidden className={high ? "text-danger" : undefined} />
      {high ? "높음" : "낮음"}
    </span>
  );
}

/**
 * What the session that has a task is at, in the words of the session lists.
 * `null` when the page does not know the session: it was deleted, or its
 * Provider is not running.
 */
export function SessionLine({ sessionKey, className }: { sessionKey: string; className?: string }) {
  const known = useAppStore((s) => Boolean(s.sessionsByKey[sessionKey]));
  const summary = useProgress(sessionKey);
  if (!known) return null;
  const sentence = outcomeText(summary);
  // A task that was just given waits in the queue until its session can take it.
  const queued = summary.state === "idle" && summary.queued ? `대기열 ${summary.queued}` : "";
  const said = sentence || queued;
  const more = said ? <span className="truncate min-w-0">{said}</span> : summary.state === "idle" ? null : <DoingLine summary={summary} className="min-w-0" />;
  return (
    <span className={cn("@container/line block min-w-0 text-dim", className)}>
      <span className="flex items-center gap-2">
        <ProgressDot summary={summary} />
        {/* Where there is little room the dot stands for it, as in the sidebar. */}
        <span className={cn("shrink-0", more && "hidden @2xs/line:inline")}>{stateLabel(summary)}</span>
        {more}
      </span>
    </span>
  );
}
