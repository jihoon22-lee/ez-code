// The line above the composer: how far the work of the session is. Opened, it
// shows the whole plan, the agents that work for the session, what runs in the
// background and the files it edited. At rest there is no line; the menu of
// the title line opens the same.
import { useEffect, useId, useMemo, useState, type ReactNode } from "react";
import { Check, ChevronDown } from "lucide-react";
import { api } from "../lib/api";
import { createCoalescedTask, createThrottle } from "../lib/coalesce";
import { agentsText, atWork, besidePlan, durationText, endedAt, failureText, isFileTool, lineShows, planLeft, runFailed, toolWords } from "../lib/progress";
import { protocolOf } from "../lib/provider-protocols";
import type { ProgressAgent, ProgressDetail, ProgressPlan, ProgressSummary, ProgressTool, Session } from "../lib/types";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useProgress } from "../store/progress";
import { useLacksTodoTool } from "../store/session-lists";
import { useUI } from "../store/ui-store";
import { Ago, Elapsed } from "../ui/elapsed";
import { DoingLine, outcomeText, PlanLine, QuietNote, Remarks, stateLabel, StateTime, Target } from "./SessionProgress";
import { AutoResumeSwitch, LimitLine } from "./SessionLimit";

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

export function ProgressLine({
  session,
  open,
  onOpenChange,
  children,
}: {
  session: Session;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Below the agent's plan: the list the user keeps. */
  children?: ReactNode;
}) {
  const summary = useProgress(session.key);
  const panel = useId();
  const line = open || lineShows(summary);
  if (!line && summary.limit === undefined) return null;
  return (
    <div data-progress-line={summary.state} className="max-w-3xl w-full mx-auto px-3 pt-1 text-12">
      {summary.limit !== undefined && <LimitLine sessionKey={session.key} summary={{ ...summary, limit: summary.limit }} />}
      {open && (
        <div id={panel} className="max-h-[45dvh] overflow-y-auto border-t border-border px-1.5 py-2.5 space-y-3">
          <Panel session={session} summary={summary}>{children}</Panel>
        </div>
      )}
      {line && (
        <>
          <span role="status" className="sr-only">{stateLabel(summary)}</span>
          <button
            type="button"
            aria-expanded={open}
            aria-controls={open ? panel : undefined}
            title={open ? "접기" : "계획과 자세한 진행 보기"}
            onClick={() => onOpenChange(!open)}
            className="touch-hit w-full min-h-24px touch:min-h-32px px-1.5 flex items-center gap-3 rounded-md text-left text-dim hover:bg-panel2/60 cursor-pointer"
          >
            <span className="flex-1 min-w-0">
              <Words summary={summary} />
            </span>
            <LineTime summary={summary} />
            <ChevronDown size={14} className={cn("shrink-0", open && "rotate-180")} />
          </button>
        </>
      )}
    </div>
  );
}

/** The plan as far as it is the plan of what goes on now. */
function planNow(s: ProgressSummary): ProgressPlan | undefined {
  return besidePlan(s) || runFailed(s) || (!atWork(s) && s.state !== "reply" && planLeft(s) === 0) ? undefined : s.plan;
}

function Words({ summary }: { summary: ProgressSummary }) {
  if (runFailed(summary)) {
    return (
      <span className="flex items-center gap-2 min-w-0 text-text">
        <span aria-hidden className="h-2 w-2 shrink-0 rounded-full bg-danger" />
        <span className="truncate" title={summary.note?.text}>{summary.note?.text ? `실패: ${summary.note.text}` : failureText(summary)}</span>
      </span>
    );
  }
  const plan = planNow(summary);
  const goesOn = atWork(summary) || summary.state === "waiting";
  // That its agents work is said where there is room for it on every screen.
  const agents = (plan || !goesOn) && summary.phase === "agents" ? agentsText(summary.agents) : "";
  return (
    <>
      <span className="flex items-baseline gap-3 min-w-0">
        {plan && <PlanLine plan={plan} bare className={cn("text-text", goesOn && "@lg/pane:max-w-[65%]")} />}
        {goesOn ? (
          !agents && (
            // The step of the plan is what a narrow pane has room for.
            <span className={cn("min-w-0", plan && "hidden @lg/pane:flex flex-1")}>
              <DoingLine summary={summary} />
            </span>
          )
        ) : (
          !plan && <span className="truncate">{summary.state === "reply" ? "응답을 기다리는 중" : outcomeText(summary) || stateLabel(summary)}</span>
        )}
      </span>
      {(goesOn || summary.state === "reply") && (
        <span className="flex flex-wrap gap-x-3 pb-0.5 empty:hidden">
          {agents && <span data-progress-remark="agents">{agents}</span>}
          {/* The prompts that wait are listed right below. */}
          <Remarks summary={summary} without="queued" />
          <QuietNote summary={summary} />
        </span>
      )}
    </>
  );
}

/** How long the work goes on, or the wait for an answer; of a run that failed, when that was. */
function LineTime({ summary }: { summary: ProgressSummary }) {
  if (runFailed(summary)) return endedAt(summary) ? <Ago at={endedAt(summary)} className="shrink-0 tabular-nums" /> : null;
  // A command that runs on by itself has its time beside its name.
  if (summary.state === "idle" || summary.wait?.kind === "job") return null;
  return (
    <span className="shrink-0">
      <StateTime summary={summary} />
      {summary.state === "reply" && planNow(summary) && "째 기다림"}
    </span>
  );
}

function Panel({ session, summary, children }: { session: Session; summary: ProgressSummary; children?: ReactNode }) {
  const detail = useDetail(session, summary);
  const plan = (detail?.plan ?? []).filter((item) => item.status !== "cancelled");
  // The one call it is at is in the line already, unless that says how far the plan is.
  const calls = detail && (detail.calls.length > 1 || planNow(summary)) ? detail.calls : [];
  const files = detail?.files ?? [];
  const planless = useLacksTodoTool(session.key);
  const tellsLimit = useAppStore((s) => protocolOf(s.providers.find((p) => p.id === session.provider)?.protocol).tellsLimit);
  return (
    <>
      {planless && detail && plan.length === 0 && (
        <p className="text-dim break-words">
          이 Provider는 할 일 도구가 꺼져 있어 진행 단계가 보이지 않습니다.{" "}
          <button type="button" className="text-accent hover:underline cursor-pointer" onClick={() => useUI.getState().openProviders(session.provider)}>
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
        <Section title={`이번 실행에서 고친 파일 ${summary.files ?? files.length}`}>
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
      <h2 className="font-semibold text-text tabular-nums">{title}</h2>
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
  running: { label: "실행 중", dot: "bg-status-running" },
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
      className="w-full touch:min-h-[44px] flex items-start gap-2 px-1.5 py-1 rounded-md text-left cursor-pointer hover:bg-panel2/60 -outline-offset-2"
    >
      {line}
    </button>
  );
}
