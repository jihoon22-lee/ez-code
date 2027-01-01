// The parts that say what a session is at. Lists, tabs, chips and the
// conversation all draw a state with these, so it looks and reads the same
// wherever the user meets it. What they say comes from lib/progress.ts.
import {
  asksOf,
  askText,
  atWork,
  besidePlan,
  doingOf,
  endedAt,
  failureText,
  GROUP_LABEL,
  planStep,
  quietText,
  remarksOf,
  resultText,
  type Doing,
  type ProgressGroup,
  type Remark,
} from "../lib/progress";
import type { ProgressPlan, ProgressState, ProgressSummary } from "../lib/types";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useProgress } from "../store/progress";
import { Ago, Elapsed, useTimeText } from "../ui/elapsed";
import { Badge, CountBadge } from "../ui/primitives";

/** The look of each state. Beside it there is always its name. */
export const GROUP_DOT: Record<ProgressState, string> = {
  reply: "bg-status-input",
  failed: "bg-danger",
  working: "bg-status-running ez-living-dot",
  done: "bg-success",
  waiting: "border-2 border-status-running",
  idle: "bg-faint/60",
};

/** The word for a session's state. */
export function stateLabel(s: ProgressSummary): string {
  if (atWork(s)) return GROUP_LABEL.working;
  return s.state === "idle" ? "쉬는 중" : GROUP_LABEL[s.state];
}

/** The state as a dot. Its name is read out, so the colour is never the only sign. */
export function ProgressDot({ summary, className }: { summary: ProgressSummary; className?: string }) {
  const label = stateLabel(summary);
  return (
    <span
      role="img"
      aria-label={label}
      title={label}
      data-progress-state={summary.state}
      className={cn("inline-block h-2 w-2 rounded-full shrink-0", GROUP_DOT[atWork(summary) ? "working" : summary.state], className)}
    />
  );
}

/** The dot of a session, by its key. */
export function StateDot({ sessionKey, className }: { sessionKey: string; className?: string }) {
  return <ProgressDot summary={useProgress(sessionKey)} className={className} />;
}

/** How the last run of a session at rest ended. */
const ENDED: Record<string, { label: string; dot: string }> = {
  succeeded: { label: "완료", dot: "bg-success" },
  failed: { label: "실패", dot: "bg-danger" },
  error: { label: "실패", dot: "bg-danger" },
  cut: { label: "중단됨", dot: "bg-danger" },
  interrupted: { label: "중단됨", dot: "bg-faint/60" },
};

/**
 * The state on the conversation itself. Lists tell an end only until it was
 * seen; here it stays, for whoever comes back and asks how it went.
 */
export function StateBadge({ sessionKey, status }: { sessionKey: string; status: string }) {
  const summary = useProgress(sessionKey);
  // A session from before this release has no outcome of its own yet.
  const ended = summary.state === "idle" ? ENDED[summary.outcome ?? ""] ?? ENDED[status] : undefined;
  const group = atWork(summary) ? "working" : summary.state;
  return (
    <Badge className="text-text">
      <span data-progress-state={summary.state} className={cn("h-1.5 w-1.5 rounded-full", ended?.dot ?? GROUP_DOT[group])} />
      {ended?.label ?? stateLabel(summary)}
    </Badge>
  );
}

/** How many answers a session and its agents wait for, when there are at least `from`. */
export function AsksBadge({ sessionKey, from = 1 }: { sessionKey: string; from?: number }) {
  const count = asksOf(useProgress(sessionKey));
  return <CountBadge count={count < from ? 0 : count} tone="input" title={`응답 필요 ${count}건`} />;
}

/** How far the plan is. The figure beside it says the same in words. */
export function PlanMeter({ plan, className }: { plan: ProgressPlan; className?: string }) {
  return (
    <span aria-hidden className={cn("inline-block h-1.5 rounded-full bg-status-running/20 overflow-hidden shrink-0", className)}>
      <span className="block h-full rounded-full bg-status-running" style={{ width: `${(100 * plan.done) / Math.max(1, plan.total)}%` }} />
    </span>
  );
}

/** A command, a file or an address in one line. A long path loses its folders first, never the file's name. */
export function Target({ doing, className }: { doing: Partial<Doing>; className?: string }) {
  const text = doing.target;
  if (!text) return null;
  const name = doing.file ? text.lastIndexOf("/") + 1 : 0;
  if (name <= 0 || name === text.length) {
    return <span title={text} className={cn("font-mono truncate min-w-0", className)}>{text}</span>;
  }
  return (
    <span title={text} className={cn("font-mono inline-flex min-w-0", className)}>
      <span className="truncate">{text.slice(0, name)}</span>
      <span className="truncate shrink-0 max-w-full">{text.slice(name)}</span>
    </span>
  );
}

/** "명령 go test ./internal/auth 1분 12초" */
export function DoingLine({ summary, className }: { summary: ProgressSummary; className?: string }) {
  const doing = doingOf(summary);
  return (
    <span className={cn("flex items-baseline gap-2 min-w-0", className)}>
      <span className={doing.target ? "shrink-0" : "truncate"}>{doing.text}</span>
      <Target doing={doing} />
      {doing.since !== undefined && <Elapsed since={doing.since} className="shrink-0 tabular-nums" />}
      {summary.wait?.kind === "retry" && <RetryAt until={summary.wait.until} attempt={summary.wait.attempt} />}
      {summary.phase === "tool" && (summary.tools ?? 0) > 1 && <span className="shrink-0">외 {summary.tools! - 1}개</span>}
    </span>
  );
}

/** "3번째 시도, 12초 뒤" */
function RetryAt({ until, attempt }: { until?: number; attempt?: number }) {
  const left = useTimeText((now) => (until && until > now ? `${Math.ceil((until - now) / 1000)}초 뒤` : ""));
  const text = [attempt ? `${attempt}번째 시도` : "", left].filter(Boolean).join(", ");
  return text ? <span className="shrink-0 tabular-nums">{text}</span> : null;
}

/** The plan's bar, its count and the step it is at. */
export function PlanLine({ plan, meter = "w-[72px]", className }: { plan: ProgressPlan; meter?: string; className?: string }) {
  const step = planStep(plan);
  return (
    <span className={cn("flex items-center gap-2 min-w-0", className)}>
      <PlanMeter plan={plan} className={meter} />
      <span className="shrink-0 font-semibold tabular-nums">
        {plan.done}/{plan.total}
      </span>
      <span className="truncate">{step || "계획한 일을 모두 마침"}</span>
    </span>
  );
}

/**
 * Work that has given no sign for minutes. Only while the browser hears the
 * Daemon: without the stream it is the page that hears nothing.
 */
export function QuietNote({ summary, className }: { summary: ProgressSummary; className?: string }) {
  const live = useAppStore((s) => s.stream.status === "open");
  const text = useTimeText((now) => (live ? quietText(summary, now) : ""));
  return text ? <span className={cn("text-text", className)}>{text}</span> : null;
}

/** What else is worth knowing: agents at work, a call that repeats, prompts that wait, a warning. */
export function Remarks({ summary, without, className }: { summary: ProgressSummary; without?: Remark["id"]; className?: string }) {
  return (
    <>
      {remarksOf(summary).filter((remark) => remark.id !== without).map((remark) => (
        <span key={remark.id} data-progress-remark={remark.id} className={cn("truncate", remark.warn && "text-text", className)}>
          {remark.text}
        </span>
      ))}
    </>
  );
}

/** The time that belongs to a state: how long it works or waits, or when it ended. `short`: only the largest unit. */
export function StateTime({ summary, updated, short, className }: { summary: ProgressSummary; updated?: number; short?: boolean; className?: string }) {
  const classes = cn("tabular-nums whitespace-nowrap", className);
  if (atWork(summary)) return summary.started ? <Elapsed since={summary.started} short={short} className={classes} /> : null;
  switch (summary.state) {
    case "reply":
    case "waiting": {
      const since = summary.ask?.since ?? summary.since;
      return since ? <Elapsed since={since} short={short} className={classes} /> : null;
    }
    case "done":
    case "failed":
      return endedAt(summary) ? <Ago at={endedAt(summary)} className={classes} /> : null;
    default:
      return updated ? <Ago at={updated} className={classes} /> : null;
  }
}

/** The one sentence of a state that is not work. */
export function outcomeText(s: ProgressSummary): string {
  if (s.state === "reply") return s.ask ? askText(s.ask) : "응답 필요";
  if (s.state === "failed") return failureText(s);
  if (s.state === "done") return resultText(s);
  return "";
}

/** Everything a list says of a session below its title. Nothing for one at rest. */
export function ProgressLines({ summary }: { summary: ProgressSummary }) {
  if (summary.state === "idle") return null;
  const sentence = outcomeText(summary);
  if (sentence) return <span className="block text-text line-clamp-2 break-words">{sentence}</span>;
  const plan = besidePlan(summary) ? undefined : summary.plan;
  return (
    <>
      {plan && <PlanLine plan={plan} className="text-text" />}
      <DoingLine summary={summary} className="text-dim" />
      <span className="flex flex-wrap gap-x-3 text-dim empty:hidden">
        <Remarks summary={summary} />
        <QuietNote summary={summary} />
      </span>
    </>
  );
}

/** "실행 중 2" with its dot, for a card that counts sessions. */
export function GroupCount({ group, count }: { group: ProgressGroup; count: number }) {
  return (
    <span data-group-count={group} className="inline-flex items-center gap-1.5 whitespace-nowrap">
      <span aria-hidden className={cn("h-2 w-2 rounded-full shrink-0", GROUP_DOT[group])} />
      {GROUP_LABEL[group]} {count}
    </span>
  );
}
