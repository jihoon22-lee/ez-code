import { CalendarClock, CalendarX, Pencil, Play, Trash2 } from "lucide-react";
import type { ReactNode } from "react";
import { SCHEDULE_NOTICE_HINT } from "../../lib/schedule-notices";
import {
  dateTimeText,
  endText,
  nextRunText,
  repeatText,
  scheduleName,
  statusLabel,
  statusTone,
  targetText,
  type Schedule,
  type ZoneSpec,
} from "../../lib/schedules";
import type { Project, Session } from "../../lib/types";
import { cn, workspaceLabel } from "../../lib/utils";
import { usePresets } from "../../store/presets";
import type { ListedTask } from "../../store/work";
import { Badge, Button } from "../../ui/primitives";
import { useSessionTitle } from "../SessionRow";
import { SessionLine, StatusMark } from "../work/parts";

const TONE: Record<ReturnType<typeof statusTone>, string> = {
  ok: "text-success border-success/35 bg-success/10",
  warn: "text-warning border-warning/35 bg-warning/10",
  danger: "text-danger border-danger/35 bg-danger/10",
  none: "",
};

export interface SchedulesListProps {
  schedules: Schedule[];
  daemon: ZoneSpec;
  browser: ZoneSpec;
  /** The Daemon's clock. */
  now: number;
  sessionsByKey: Record<string, Session>;
  projects: Project[];
  /** The tasks the page knows. */
  tasks: readonly ListedTask[];
  /** The schedule an action is running for ("" none). */
  busy: string;
  onToggle: (sc: Schedule, enabled: boolean) => void;
  onRun: (sc: Schedule) => void;
  onEdit: (sc: Schedule) => void;
  onDelete: (sc: Schedule) => void;
  onOpenSession: (key: string) => void;
  onOpenTask: (task: ListedTask) => void;
}

/** The schedules as cards: one column on a phone, the same cards wider on a desktop. */
export function SchedulesList(props: SchedulesListProps) {
  const { schedules } = props;
  if (schedules.length === 0) {
    return (
      <div className="flex flex-col items-center justify-center gap-2 rounded-xl border border-border bg-panel px-6 py-12 text-center">
        <div className="flex h-10 w-10 items-center justify-center rounded-lg border border-border bg-panel2 text-faint">
          <CalendarClock size={18} />
        </div>
        <div className="text-14 font-semibold text-text">예약이 없습니다</div>
        <p className="max-w-sm text-13 text-dim">
          정한 시각에 보낼 메시지나 맡길 작업을 예약하세요. 세션 메뉴의 <b>예약 만들기</b>와 작업의 <b>예약하기</b>로도 만들 수 있습니다.
        </p>
      </div>
    );
  }
  return (
    <ul className="space-y-2" aria-label="예약 목록">
      {schedules.map((sc) => (
        <ScheduleCard key={sc.id} sc={sc} {...props} />
      ))}
    </ul>
  );
}

/** A phone gives what can be pressed a line that a finger hits. */
const PRESSED = "max-md:min-h-[44px] pointer-coarse:min-h-[44px]";
const ACTION = "touch-hit max-md:h-32px pointer-coarse:h-32px";

/** A line of a card. */
function Line({ label, field, className, children }: { label: string; field: string; className?: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-faint">{label}</dt>
      <dd data-schedule-field={field} className={cn("min-w-0 break-words text-text", className)}>
        {children}
      </dd>
    </>
  );
}

/** A session by its name and what it is at now; pressed, it opens. */
function SessionButton({ sessionKey, onOpen }: { sessionKey: string; onOpen: (key: string) => void }) {
  const title = useSessionTitle(sessionKey);
  return (
    <button
      type="button"
      onClick={() => onOpen(sessionKey)}
      className={cn("group/session flex w-full cursor-pointer flex-wrap content-center items-center gap-x-3 gap-y-0.5 text-left", PRESSED)}
    >
      <span className="max-w-full truncate text-accent group-hover/session:underline" title={title}>
        {title}
      </span>
      <SessionLine sessionKey={sessionKey} className="flex-[1_1_14rem]" />
    </button>
  );
}

function ScheduleCard({
  sc,
  daemon,
  browser,
  now,
  sessionsByKey,
  projects,
  tasks,
  busy,
  onToggle,
  onRun,
  onEdit,
  onDelete,
  onOpenSession,
  onOpenTask,
}: SchedulesListProps & { sc: Schedule }) {
  const project = projects.find((p) => p.id === sc.project);
  const workspace = project?.workspaces.find((w) => w.id === sc.workspace);
  const { data: roles } = usePresets();
  const target = targetText(sc, {
    sessionListed: Boolean(sessionsByKey[sc.session]),
    projectName: project?.name,
    workspaceName: workspace ? workspaceLabel(workspace) : undefined,
    roleName: roles?.find((r) => r.id === sc.preset)?.name,
  });
  const next = sc.enabled ? nextRunText(sc.next, browser, daemon, now) : null;
  const tone = statusTone(sc.lastStatus);
  const task = tasks.find((t) => t.id === sc.task);
  const name = scheduleName(sc, task);
  const end = endText(sc, daemon, now);
  const working = busy === sc.id;
  const manual = sc.session
    ? "지금 실행은 세션이 실행 중이어도 대기열에 넣습니다."
    : "지금 실행은 이전 실행이 끝나기 전에도 새 세션을 엽니다.";
  return (
    <li className="min-w-0 rounded-xl border border-border bg-panel p-3 sm:p-4" aria-label={name}>
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h2 className={cn("min-w-0 truncate text-14 font-semibold", sc.enabled ? "text-text" : "text-dim")} title={name}>
              {name}
            </h2>
            <span data-schedule-field="repeat" className="inline-flex">
              <Badge>{repeatText(sc, daemon, now)}</Badge>
            </span>
          </div>
          <p data-schedule-field="target" className="mt-0.5 truncate text-12 text-dim" title={target}>
            {target}
          </p>
          {sc.attention && (
            <p data-schedule-field="attention" className="mt-2 flex items-start gap-1.5 text-12 text-warning break-words">
              <CalendarX size={13} className="mt-0.5 shrink-0" aria-hidden />
              <span className="min-w-0">
                {sc.attention.message} {SCHEDULE_NOTICE_HINT}
              </span>
            </p>
          )}
        </div>
        <button
          type="button"
          role="switch"
          aria-checked={sc.enabled}
          aria-label={sc.enabled ? "예약 끄기" : "예약 켜기"}
          title={sc.enabled ? "켜짐" : "꺼짐"}
          disabled={working}
          onClick={() => onToggle(sc, !sc.enabled)}
          className={cn(
            "touch-hit relative mt-0.5 inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors disabled:cursor-not-allowed disabled:opacity-50",
            sc.enabled ? "border-accent bg-accent" : "border-border2 bg-panel3",
          )}
        >
          <span className={cn("inline-block h-3.5 w-3.5 rounded-full bg-white transition-transform", sc.enabled ? "translate-x-4" : "translate-x-0.5")} />
        </button>
      </div>
      <dl className="mt-2 grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-4 gap-y-1 text-12">
        {task && (
          <Line label="맡길 작업" field="task" className="flex items-center gap-2">
            <button type="button" className={cn("min-w-0 cursor-pointer truncate text-accent hover:underline", PRESSED)} onClick={() => onOpenTask(task)}>
              #{task.number} {task.title}
            </button>
            <StatusMark status={task.status} label size={13} className="text-dim" />
          </Line>
        )}
        {sessionsByKey[sc.session] && (
          <Line label="대상 세션" field="session">
            <SessionButton sessionKey={sc.session} onOpen={onOpenSession} />
          </Line>
        )}
        <Line label="다음 실행" field="next">
          {next ? (
            <>
              <time dateTime={new Date(sc.next).toISOString()}>{next.local}</time>
              {next.daemon && <span className="ml-1.5 text-faint">· Daemon 시간 {next.daemon}</span>}
            </>
          ) : (
            <span className="text-faint">{sc.enabled ? "—" : end?.over ? "끝남" : "꺼짐"}</span>
          )}
        </Line>
        {end && (
          <Line label="기한" field="end">
            {end.text}
          </Line>
        )}
        <Line label="마지막 결과" field="last">
          {sc.lastStatus ? (
            <span className="inline-flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
              <Badge className={TONE[tone]}>{statusLabel(sc.lastStatus)}</Badge>
              {sc.lastAt > 0 && <span className="text-faint tabular-nums">{dateTimeText(sc.lastAt, browser, now)}</span>}
              {sc.lastDetail && <span className="text-dim">{sc.lastDetail}</span>}
            </span>
          ) : (
            <span className="text-faint">{statusLabel("")}</span>
          )}
        </Line>
        {/* A run may also have been left out for another session that has the task. */}
        {sc.lastSession !== sc.session && sessionsByKey[sc.lastSession] && (
          <Line label="마지막 세션" field="last-session">
            <SessionButton sessionKey={sc.lastSession} onOpen={onOpenSession} />
          </Line>
        )}
      </dl>
      {sc.repeat !== "once" && (sc.task || sc.repeat === "interval") && <p className="mt-2 text-12 text-dim">{manual}</p>}
      <div className="mt-3 flex flex-wrap items-center justify-end gap-1.5">
        <Button size="24" className={ACTION} aria-label="지금 실행" title={manual} disabled={working} onClick={() => onRun(sc)}>
          <Play size={12} /> 지금 실행
        </Button>
        <Button size="24" className={ACTION} disabled={working} onClick={() => onEdit(sc)}>
          <Pencil size={12} /> 편집
        </Button>
        <Button size="24" variant="ghost" className={ACTION} disabled={working} onClick={() => onDelete(sc)}>
          <Trash2 size={12} /> 삭제
        </Button>
      </div>
    </li>
  );
}
