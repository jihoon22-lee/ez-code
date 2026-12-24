// The line above the composer: what the session is at and what it changed, and
// the task it was given on top. Opened, it shows the whole plan, the agents that work for the session, what
// runs in the background and the files it edited.
import { useEffect, useId, useMemo, useState, type ReactNode } from "react";
import { Check, ChevronDown, ChevronUp, FileDiff } from "lucide-react";
import { api } from "../lib/api";
import { createCoalescedTask, createThrottle } from "../lib/coalesce";
import { atWork, besidePlan, durationText, isFileTool, toolWords } from "../lib/progress";
import { protocolOf } from "../lib/provider-protocols";
import type { ProgressAgent, ProgressDetail, ProgressSummary, ProgressTool, Session } from "../lib/types";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useProgress } from "../store/progress";
import { useLacksTodoTool } from "../store/session-lists";
import { useUI } from "../store/ui-store";
import { useSessionTask } from "../store/work";
import { Elapsed } from "../ui/elapsed";
import { DoingLine, outcomeText, PlanLine, ProgressDot, QuietNote, Remarks, stateLabel, StateTime, Target } from "./SessionProgress";
import { AutoResumeSwitch, LimitLine } from "./SessionLimit";
import { SessionTaskLine } from "./work/SessionTaskLine";

export interface WorkspaceChanges {
  total: number;
  staged: number;
  branch?: string;
}

/** Files shown before "외 N개". */
const FILES = 12;

/** Read while the panel is open, and again when the session's progress changes: at most once a second. */
function useDetail(session: Session, summary: ProgressSummary): ProgressDetail | null {
  const { key, storageScope = "" } = session;
  const [detail, setDetail] = useState<ProgressDetail | null>(null);
  const reads = useMemo(() => {
    const task = createCoalescedTask(async (signal) => {
      const next = await api<ProgressDetail>(`/api/sessions/${encodeURIComponent(key)}/progress`, { signal, sessionStore: storageScope });
      if (!signal.aborted) setDetail(next);
    });
    const paced = createThrottle(() => task.request(), 1000);
    return { again: paced.call, stop: () => { paced.cancel(); task.dispose(); } };
  }, [key, storageScope]);
  useEffect(() => reads.again(), [reads, summary]);
  useEffect(() => () => reads.stop(), [reads]);
  return detail;
}

export function SessionBar({
  session,
  open,
  onOpenChange,
  changes,
  onReview,
  children,
}: {
  session: Session;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Uncommitted changes of the Workspace; none when there is nothing to review. */
  changes?: WorkspaceChanges;
  onReview: () => void;
  /** Below the agent's plan: the list the user keeps. */
  children?: ReactNode;
}) {
  const summary = useProgress(session.key);
  const task = useSessionTask(session.key);
  const panel = useId();
  const told = tells(summary);
  const line = told || open || Boolean(changes);
  if (!line && !task && summary.limit === undefined) return null;
  return (
    <div className="max-w-3xl w-full mx-auto px-3 pt-1">
      <div data-session-bar={summary.state} className="rounded-lg bg-panel border border-border text-[12px] overflow-hidden">
        {task && <SessionTaskLine task={task} />}
        {summary.limit !== undefined && <LimitLine sessionKey={session.key} summary={{ ...summary, limit: summary.limit }} />}
        {open && (
          <div id={panel} className="max-h-[45dvh] overflow-y-auto px-3 py-2.5 space-y-3 border-b border-border">
            <Panel session={session} summary={summary}>{children}</Panel>
          </div>
        )}
        {line && (
          <div className="flex items-stretch divide-x divide-border">
            {(told || open) && (
              <button
                type="button"
                aria-expanded={open}
                aria-controls={open ? panel : undefined}
                title={open ? "접기" : "계획과 자세한 진행 보기"}
                onClick={() => onOpenChange(!open)}
                className="flex-1 min-w-0 px-3 py-1.5 text-left cursor-pointer hover:bg-panel2/60 -outline-offset-2"
              >
                <Line summary={summary} open={open} />
              </button>
            )}
            {changes && <ReviewButton changes={changes} alone={!told && !open} onReview={onReview} />}
          </div>
        )}
      </div>
    </div>
  );
}

/** Whether the line has more to say than that the session is at rest. */
function tells(s: ProgressSummary): boolean {
  return s.state !== "idle" || Boolean(s.plan && s.plan.done < s.plan.total);
}

function Line({ summary, open }: { summary: ProgressSummary; open: boolean }) {
  const rest = summary.state === "idle";
  const sentence = outcomeText(summary);
  // A plan that is done says nothing about a session at rest.
  const plan = besidePlan(summary) || (rest && !tells(summary)) ? undefined : summary.plan;
  const doing = atWork(summary) || summary.state === "waiting";
  return (
    <span className="flex flex-col gap-0.5">
      <span className="flex items-center gap-2 min-w-0 min-h-5">
        <ProgressDot summary={summary} />
        <span role="status" className="shrink-0 font-semibold text-text">{rest && plan ? "남은 계획" : stateLabel(summary)}</span>
        <span className="flex-1 min-w-0 flex text-text">
          {sentence ? (
            <span className="truncate">{sentence}</span>
          ) : plan ? (
            <PlanLine plan={plan} meter="w-12 @lg/pane:w-[72px]" />
          ) : (
            doing && <DoingLine summary={summary} className="text-dim" />
          )}
        </span>
        {!rest && (
          <span className="shrink-0 text-dim">
            <StateTime summary={summary} />
            {summary.state === "reply" && "째 기다림"}
          </span>
        )}
        {open ? <ChevronDown size={14} className="shrink-0 text-dim" /> : <ChevronUp size={14} className="shrink-0 text-dim" />}
      </span>
      {doing && (
        <span className="flex flex-wrap gap-x-3 pl-4 text-dim empty:hidden">
          {plan && <DoingLine summary={summary} className="max-w-full" />}
          {/* The prompts that wait are listed right below. */}
          <Remarks summary={summary} without="queued" />
          <QuietNote summary={summary} />
        </span>
      )}
    </span>
  );
}

function ReviewButton({ changes, alone, onReview }: { changes: WorkspaceChanges; alone: boolean; onReview: () => void }) {
  return (
    <button
      type="button"
      onClick={onReview}
      className={cn("flex items-center justify-between gap-2 px-3 py-1.5 cursor-pointer hover:bg-panel2/60 -outline-offset-2", alone ? "flex-1 min-w-0" : "shrink-0")}
    >
      <span className="flex items-center gap-2 min-w-0">
        <FileDiff size={13} className="text-accent shrink-0" />
        <span className="font-medium text-text tabular-nums whitespace-nowrap">
          {changes.total}개<span className={cn(!alone && "sr-only @lg/pane:not-sr-only")}> 파일 변경됨</span>
        </span>
        {alone && changes.staged > 0 && <span className="text-dim tabular-nums whitespace-nowrap">스테이지 {changes.staged}</span>}
        {alone && changes.branch && <span className="hidden @lg/pane:inline font-mono text-faint truncate">{changes.branch}</span>}
      </span>
      <span className={cn("font-medium text-accent shrink-0", !alone && "sr-only @lg/pane:not-sr-only")}>Diff 리뷰</span>
    </button>
  );
}

function Panel({ session, summary, children }: { session: Session; summary: ProgressSummary; children?: ReactNode }) {
  const detail = useDetail(session, summary);
  const plan = (detail?.plan ?? []).filter((item) => item.status !== "cancelled");
  const calls = detail && detail.calls.length > 1 ? detail.calls : [];
  const files = detail?.files ?? [];
  const planless = useLacksTodoTool(session.key);
  const tellsLimit = useAppStore((s) => protocolOf(s.providers.find((p) => p.id === session.provider)?.protocol).tellsLimit);
  return (
    <>
      {planless && detail && plan.length === 0 && (
        <p className="text-dim break-words">
          이 Provider는 할 일 도구가 꺼져 있어 진행 단계가 보이지 않습니다.{" "}
          <button type="button" className="text-accent hover:underline cursor-pointer" onClick={() => useUI.getState().openProviders()}>
            Provider 관리에서 켜기
          </button>
        </p>
      )}
      {plan.length > 0 && (
        <Section title={`에이전트의 계획 (${plan.filter((i) => i.status === "completed").length}/${plan.length})`}>
          <ol className="space-y-1">
            {plan.map((item, i) => (
              <PlanItem key={i} item={item} />
            ))}
          </ol>
        </Section>
      )}
      {children}
      {detail && detail.agents.length > 0 && (
        <Section title={`서브에이전트 ${detail.agents.length}`}>
          {detail.agents.map((agent) => (
            <AgentRow key={agent.id} agent={agent} provider={session.provider} />
          ))}
        </Section>
      )}
      {calls.length > 0 && (
        <Section title={`지금 하는 일 ${calls.length}`}>
          {calls.map((call, i) => (
            <CallLine key={i} call={call} />
          ))}
        </Section>
      )}
      {detail && detail.jobs.length > 0 && (
        <Section title={`백그라운드 명령 ${detail.jobs.length}`}>
          {detail.jobs.map((job) => (
            <div key={job.id} className="flex items-baseline gap-2 text-dim">
              <span className="font-mono truncate min-w-0 text-text" title={job.text}>{job.text || "명령"}</span>
              {job.started ? <Elapsed since={job.started} className="shrink-0 tabular-nums" /> : null}
            </div>
          ))}
        </Section>
      )}
      {files.length > 0 && (
        <Section title={`이번 작업이 고친 파일 ${summary.files ?? files.length}`}>
          {files.slice(0, FILES).map((file) => (
            <div key={file} className="flex text-dim">
              <Target doing={{ target: file, file: true }} />
            </div>
          ))}
          {(summary.files ?? files.length) > FILES && <div className="text-dim">외 {(summary.files ?? files.length) - FILES}개</div>}
        </Section>
      )}
      {detail?.texts.map((line) => (
        <p key={line.key} className="text-dim break-words">{line.text}</p>
      ))}
      {tellsLimit && summary.limit === undefined && !session.readOnlyReview && !session.parentNative && <AutoResumeSwitch sessionKey={session.key} />}
    </>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="space-y-1">
      <h3 className="font-semibold text-text tabular-nums">{title}</h3>
      {children}
    </section>
  );
}

const ITEM_STATES: Record<string, string> = { completed: "마침", in_progress: "하는 중" };

function PlanItem({ item }: { item: ProgressDetail["plan"][number] }) {
  const now = item.status === "in_progress";
  const done = item.status === "completed";
  return (
    <li data-plan-item={item.status} className="flex items-start gap-2">
      <span role="img" aria-label={ITEM_STATES[item.status] ?? "남음"} className="mt-[3px] h-3 w-3 shrink-0 inline-flex items-center justify-center">
        {done ? <Check size={12} className="text-success" /> : <span className={cn("h-2 w-2 rounded-full", now ? "bg-status-running" : "border border-faint")} />}
      </span>
      <span className={cn("min-w-0 break-words", now ? "text-text font-medium" : done ? "text-dim" : "text-text")}>{item.text}</span>
    </li>
  );
}

function CallLine({ call }: { call: ProgressTool }) {
  const { verb, target } = toolWords(call);
  return (
    <div className="flex items-baseline gap-2 text-dim">
      <span className="shrink-0">{verb}</span>
      <Target doing={{ target, file: isFileTool(call) }} />
      {call.started ? <Elapsed since={call.started} className="shrink-0 tabular-nums" /> : null}
    </div>
  );
}

const AGENT_STATES: Record<string, { label: string; dot: string }> = {
  queued: { label: "대기", dot: "border-2 border-status-running" },
  running: { label: "작업 중", dot: "bg-status-running" },
  retry: { label: "다시 시도 중", dot: "bg-status-running" },
  succeeded: { label: "완료", dot: "bg-success" },
  failed: { label: "실패", dot: "bg-danger" },
  interrupted: { label: "중단됨", dot: "bg-faint/60" },
};

function AgentRow({ agent, provider }: { agent: ProgressAgent; provider: string }) {
  const key = agent.session ? `${provider}~${agent.session}` : "";
  const known = useAppStore((s) => Boolean(key && s.sessionsByKey[key]));
  const title = useAppStore((s) => s.sessionsByKey[key]?.title) || agent.task || agent.name || agent.kind || "서브에이전트";
  const own = useProgress(key);
  const state = AGENT_STATES[agent.status] ?? AGENT_STATES.running;
  const running = !agent.ended && agent.status !== "queued";
  // One with a conversation of its own has a progress of its own as well.
  const asks = own.state === "reply";
  const line = (
    <>
      <span aria-hidden className={cn("mt-[5px] h-2 w-2 rounded-full shrink-0", asks ? "bg-status-input" : state.dot)} />
      <span className="flex-1 min-w-0">
        <span className="flex items-baseline gap-2">
          <span className="min-w-0 truncate text-text">{title}</span>
          {agent.kind && agent.kind !== title && <span className="shrink-0 text-dim">{agent.kind}</span>}
          <span className="ml-auto shrink-0 text-dim tabular-nums">
            {asks ? "응답 필요" : state.label}
            {agent.started ? <> {running ? <Elapsed since={agent.started} /> : agent.ended ? durationText(agent.ended - agent.started) : null}</> : null}
          </span>
        </span>
        {running && (asks ? <span className="block truncate text-text">{outcomeText(own)}</span> : atWork(own) ? <DoingLine summary={own} className="text-dim" /> : agent.tool ? <CallLine call={agent.tool} /> : null)}
        {agent.note && <span className="block truncate text-dim" title={agent.note}>{agent.note}</span>}
      </span>
    </>
  );
  if (!known) return <div data-progress-agent={agent.id} className="flex items-start gap-2 px-1.5 py-1">{line}</div>;
  return (
    <button
      type="button"
      data-progress-agent={agent.id}
      title="대화 열기"
      onClick={() => useUI.getState().openSession(key)}
      className="w-full flex items-start gap-2 px-1.5 py-1 rounded-md text-left cursor-pointer hover:bg-panel2/60 -outline-offset-2"
    >
      {line}
    </button>
  );
}
