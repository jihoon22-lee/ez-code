import { AlertTriangle, CalendarClock, Plus, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ApiError } from "../../lib/api";
import { hasSchedules } from "../../lib/schedule-features";
import {
  blankForm,
  browserZone,
  daemonZone,
  daemonZoneLabel,
  deleteSchedule,
  fetchSchedules,
  formFromSchedule,
  runSchedule,
  SCHEDULE_LIMIT,
  scheduleName,
  updateSchedule,
  zonesDiffer,
  type Schedule,
  type ScheduleForm,
  type ScheduleList,
} from "../../lib/schedules";
import { streamBus, useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Button, EmptyState, IconButton } from "../../ui/primitives";
import { ScheduleDialog } from "./ScheduleDialog";
import { SchedulesList } from "./SchedulesList";

/** How often the open screen reads the schedules again (their results change on their own). */
const REFRESH_MS = 15_000;

function message(err: unknown, fallback: string): string {
  return err instanceof ApiError && err.message ? err.message : fallback;
}

export function SchedulesView() {
  const features = useAppStore((s) => s.features);
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => s.sessions);
  const sessionsByKey = useAppStore((s) => s.sessionsByKey);
  const openSession = useUI((s) => s.openSession);
  const openOverview = useUI((s) => s.openOverview);
  const scheduleFor = useUI((s) => s.scheduleFor);
  const clearScheduleFor = useUI((s) => s.clearScheduleFor);
  const scheduleEdit = useUI((s) => s.scheduleEdit);
  const clearScheduleEdit = useUI((s) => s.clearScheduleEdit);
  const supported = hasSchedules(features);

  const [list, setList] = useState<ScheduleList | null>(null);
  // The Daemon's clock minus this browser's when the list arrived.
  const [skew, setSkew] = useState(0);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState("");
  const [dialog, setDialog] = useState<{ editing: string; form: ScheduleForm } | null>(null);
  const [removing, setRemoving] = useState<Schedule | null>(null);
  const inflight = useRef<AbortController | null>(null);

  const reload = useCallback(async () => {
    inflight.current?.abort();
    const controller = new AbortController();
    inflight.current = controller;
    setLoading(true);
    try {
      const next = await fetchSchedules(controller.signal);
      if (controller.signal.aborted) return;
      setList(next);
      setSkew(Number.isFinite(next.now) ? next.now - Date.now() : 0);
      setError("");
    } catch (err) {
      if (controller.signal.aborted) return;
      setError(message(err, "예약을 불러오지 못했습니다."));
    } finally {
      if (inflight.current === controller) {
        inflight.current = null;
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!supported) return;
    void reload();
    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") void reload();
    }, REFRESH_MS);
    // A schedule's target went or came back: its card says so at once.
    const stop = streamBus.onSchedules(() => void reload());
    return () => {
      window.clearInterval(timer);
      stop();
      inflight.current?.abort();
    };
  }, [supported, reload]);

  const now = Date.now() + skew;
  const daemon = useMemo(() => (list ? daemonZone(list) : { name: "", offset: 0 }), [list]);
  const browser = useMemo(() => browserZone(), []);
  const online = useMemo(() => providers.filter((p) => p.lifecycle === "running" && p.health?.api), [providers]);
  const differs = list ? zonesDiffer(browser, daemon, now) : false;

  const openNew = useCallback(
    (sessionKey = "") => {
      const session = sessionKey ? useAppStore.getState().sessionsByKey[sessionKey] : undefined;
      const form = blankForm(daemon, Date.now() + skew, session ? { target: "session", session: session.key, project: session.project, workspace: session.workspace } : {});
      setDialog({ editing: "", form });
    },
    [daemon, skew],
  );

  // "예약 만들기" from a session's menu: the dialog for that session, once the list is in.
  useEffect(() => {
    if (!scheduleFor || !list) return;
    openNew(scheduleFor);
    clearScheduleFor();
  }, [scheduleFor, list, openNew, clearScheduleFor]);

  // "예약 편집" from a schedule's notice: its edit dialog, once the list is in.
  useEffect(() => {
    if (!scheduleEdit || !list) return;
    const sc = list.schedules.find((x) => x.id === scheduleEdit);
    if (sc) setDialog({ editing: sc.id, form: formFromSchedule(sc, daemon, Date.now() + skew) });
    else toast("예약을 찾을 수 없습니다", "error", "이미 삭제된 예약입니다.");
    clearScheduleEdit();
  }, [scheduleEdit, list, daemon, skew, clearScheduleEdit]);

  async function act(sc: Schedule, work: () => Promise<unknown>, fail: string, done?: string) {
    setBusy(sc.id);
    try {
      await work();
      if (done) toast(done, "success");
    } catch (err) {
      toast(fail, "error", message(err, ""));
    } finally {
      setBusy("");
      void reload();
    }
  }

  const count = list?.schedules.length ?? 0;
  let body: ReactNode;
  if (!supported) {
    body = (
      <div className="rounded-xl border border-border bg-panel">
        <EmptyState
          icon={<CalendarClock size={18} />}
          title="이 Daemon은 예약 실행을 지원하지 않습니다"
          description="실행 중인 작업이 끝난 뒤 Daemon을 업데이트하면 예약을 만들 수 있습니다."
          action={
            <Button variant="primary" onClick={openOverview}>
              전체 프로젝트로 이동
            </Button>
          }
        />
      </div>
    );
  } else if (!list) {
    body = error ? (
      <div className="rounded-xl border border-border bg-panel">
        <EmptyState
          icon={<AlertTriangle size={18} />}
          title="예약을 불러오지 못했습니다"
          description={error}
          action={
            <Button variant="primary" onClick={() => void reload()} disabled={loading}>
              <RefreshCw size={13} /> 다시 시도
            </Button>
          }
        />
      </div>
    ) : (
      <div className="flex h-[240px] items-center justify-center rounded-xl border border-border bg-panel text-[12.5px] text-faint" role="status">
        예약을 불러오는 중…
      </div>
    );
  } else {
    body = (
      <div className="space-y-3">
        {error && (
          <div role="alert" className="rounded-lg border border-warning/35 bg-warning/10 px-3 py-2 text-[12px] text-warning break-words">
            새로 읽지 못해 이전에 받은 목록을 표시합니다. {error}
          </div>
        )}
        <SchedulesList
          schedules={list.schedules}
          daemon={daemon}
          browser={browser}
          now={now}
          sessionsByKey={sessionsByKey}
          projects={projects}
          busy={busy}
          onToggle={(sc, enabled) => void act(sc, () => updateSchedule(sc.id, { enabled }), enabled ? "예약을 켜지 못했습니다" : "예약을 끄지 못했습니다")}
          onRun={(sc) => void act(sc, () => runSchedule(sc.id), "예약을 실행하지 못했습니다", "실행 대기열에 넣었습니다")}
          onEdit={(sc) => setDialog({ editing: sc.id, form: formFromSchedule(sc, daemon, now) })}
          onDelete={setRemoving}
          onOpenSession={(key) => openSession(key)}
        />
      </div>
    );
  }

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-[960px] space-y-4 px-4 py-5 sm:px-6 lg:px-8 lg:py-7">
        <header className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h1 className="text-[22px] font-bold tracking-tight text-text">예약</h1>
            <p className="mt-1 text-[12.5px] text-dim break-words">
              정한 시각에 프롬프트를 세션의 대기열에 넣습니다. 시각은 Daemon 시간대
              {list ? ` ${daemonZoneLabel(daemon)}` : ""} 기준입니다.
              {differs && " 이 브라우저와 시간대가 다릅니다."}
            </p>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <IconButton aria-label="새로고침" title="새로고침" onClick={() => void reload()} disabled={!supported}>
              <RefreshCw size={14} className={loading ? "animate-spin" : ""} />
            </IconButton>
            <Button
              variant="primary"
              disabled={!supported || !list || count >= SCHEDULE_LIMIT || projects.length === 0}
              title={count >= SCHEDULE_LIMIT ? `예약은 ${SCHEDULE_LIMIT}개까지 만들 수 있습니다.` : undefined}
              onClick={() => openNew()}
            >
              <Plus size={14} /> 예약 만들기
            </Button>
          </div>
        </header>
        {body}
      </div>
      {dialog && (
        <ScheduleDialog
          open
          onOpenChange={(open) => !open && setDialog(null)}
          editing={dialog.editing}
          initial={dialog.form}
          daemon={daemon}
          zoneDiffers={differs}
          now={now}
          projects={projects}
          providers={online}
          registered={providers}
          sessions={sessions}
          notice={dialog.editing ? list?.schedules.find((x) => x.id === dialog.editing)?.attention : undefined}
          onSaved={() => void reload()}
        />
      )}
      <ConfirmDialog
        open={Boolean(removing)}
        onOpenChange={(open) => !open && setRemoving(null)}
        title="예약 삭제"
        description={removing ? `"${scheduleName(removing)}" 예약을 지웁니다. 이미 대기열에 넣은 프롬프트는 그대로 남습니다.` : ""}
        confirmLabel="삭제"
        danger
        onConfirm={async () => {
          if (removing) await act(removing, () => deleteSchedule(removing.id), "예약을 지우지 못했습니다");
        }}
      />
    </div>
  );
}
