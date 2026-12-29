import { CalendarClock, CalendarX, Pencil, Play, Trash2 } from "lucide-react";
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
import { StatusMark } from "../work/parts";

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
        <div className="text-[14px] font-semibold text-text">예약이 없습니다</div>
        <p className="max-w-sm text-[12.5px] text-dim">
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
    sessionTitle: sessionsByKey[sc.session]?.title,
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
    ? "지금 실행은 세션이 작업 중이어도 대기열에 넣습니다."
    : "지금 실행은 이전 실행이 끝나기 전에도 새 세션을 엽니다.";
  const lastSession = sc.lastSession && sessionsByKey[sc.lastSession] ? sc.lastSession : "";
  return (
    <li className={cn("min-w-0 rounded-xl border border-border bg-panel p-3 sm:p-4", !sc.enabled && "opacity-80")} aria-label={name}>
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h2 className="min-w-0 truncate text-[13.5px] font-semibold text-text" title={name}>
              {name}
            </h2>
            <span data-schedule-field="repeat" className="inline-flex">
              <Badge className="text-cyan border-cyan/35 bg-cyan/10">{repeatText(sc, daemon, now)}</Badge>
            </span>
          </div>
          <p data-schedule-field="target" className="mt-0.5 truncate text-[12px] text-dim" title={target}>
            {target}
          </p>
          {sc.attention && (
            <p
              data-schedule-field="attention"
              className="mt-2 flex items-start gap-1.5 rounded-md border border-warning/35 bg-warning/10 px-2.5 py-1.5 text-[12px] text-warning break-words"
            >
              <CalendarX size={13} className="mt-px shrink-0" aria-hidden />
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
            "relative mt-0.5 inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors disabled:cursor-not-allowed disabled:opacity-50",
            sc.enabled ? "border-accent bg-accent" : "border-border2 bg-panel3",
          )}
        >
          <span className={cn("inline-block h-3.5 w-3.5 rounded-full bg-white transition-transform", sc.enabled ? "translate-x-4" : "translate-x-0.5")} />
        </button>
      </div>
      <dl className="mt-2 grid gap-x-4 gap-y-1 text-[12px] sm:grid-cols-[auto_1fr]">
        {task && (
          <>
            <dt className="text-faint">맡길 작업</dt>
            <dd data-schedule-field="task" className="flex min-w-0 items-center gap-2">
              <button type="button" className="min-w-0 cursor-pointer truncate text-accent hover:underline" onClick={() => onOpenTask(task)}>
                #{task.number} {task.title}
              </button>
              <StatusMark status={task.status} label size={13} className="text-dim" />
            </dd>
          </>
        )}
        <dt className="text-faint">다음 실행</dt>
        <dd data-schedule-field="next" className="min-w-0 break-words text-text">
          {next ? (
            <>
              <time dateTime={new Date(sc.next).toISOString()}>{next.local}</time>
              {next.daemon && <span className="ml-1.5 text-faint">· Daemon 시간 {next.daemon}</span>}
            </>
          ) : (
            <span className="text-faint">{sc.enabled ? "—" : end?.over ? "끝남" : "꺼짐"}</span>
          )}
        </dd>
        {end && (
          <>
            <dt className="text-faint">기한</dt>
            <dd data-schedule-field="end" className="min-w-0 break-words text-text">
              {end.text}
            </dd>
          </>
        )}
        <dt className="text-faint">마지막 결과</dt>
        <dd data-schedule-field="last" className="min-w-0 break-words">
          {sc.lastStatus ? (
            <span className="inline-flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
              <Badge className={TONE[tone]}>{statusLabel(sc.lastStatus)}</Badge>
              {sc.lastAt > 0 && <span className="text-faint tabular-nums">{dateTimeText(sc.lastAt, browser, now)}</span>}
              {sc.lastDetail && <span className="text-dim">{sc.lastDetail}</span>}
              {lastSession && (
                <button type="button" className="cursor-pointer text-accent hover:underline" onClick={() => onOpenSession(lastSession)}>
                  세션 열기
                </button>
              )}
            </span>
          ) : (
            <span className="text-faint">{statusLabel("")}</span>
          )}
        </dd>
      </dl>
      {sc.repeat !== "once" && (sc.task || sc.repeat === "interval") && (
        <p className="mt-2 text-[12px] text-dim">{manual}</p>
      )}
      <div className="mt-3 flex flex-wrap items-center justify-end gap-1.5">
        <Button size="xs" variant="secondary" aria-label="지금 실행" title={manual} disabled={working} onClick={() => onRun(sc)}>
          <Play size={12} /> 지금 실행
        </Button>
        <Button size="xs" variant="secondary" disabled={working} onClick={() => onEdit(sc)}>
          <Pencil size={12} /> 편집
        </Button>
        <Button size="xs" variant="danger" disabled={working} onClick={() => onDelete(sc)}>
          <Trash2 size={12} /> 삭제
        </Button>
      </div>
    </li>
  );
}
