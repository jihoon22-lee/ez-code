// "예약하기" of a task: the dialog of the 예약 screen, filled for that task.
import { useCallback, useEffect, useMemo, useState } from "react";
import { ApiError } from "../../lib/api";
import { onlineProviders, settleChoice } from "../../lib/session-choice";
import { blankForm, browserZone, daemonZone, fetchSchedules, repeatText, zonesDiffer, type ScheduleList } from "../../lib/schedules";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import type { ListedTask } from "../../store/work";
import { Modal } from "../../ui/dialog";
import { FormError } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { ScheduleDialog } from "../schedules/ScheduleDialog";

export function TaskScheduleDialog({ task, onClose }: { task: ListedTask; onClose: () => void }) {
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => s.sessions);
  const online = useMemo(() => onlineProviders(providers), [providers]);
  // The times are the Daemon's: its zone and clock come with the schedules.
  const [read, setRead] = useState<{ list: ScheduleList; now: number } | null>(null);
  const [error, setError] = useState("");
  const load = useCallback((signal?: AbortSignal) => {
    fetchSchedules(signal).then(
      (list) => setRead({ list, now: Number.isFinite(list.now) ? list.now : Date.now() }),
      (err) => !signal?.aborted && setError(err instanceof ApiError ? err.message : "예약을 불러오지 못했습니다."),
    );
  }, []);
  useEffect(() => {
    const ac = new AbortController();
    load(ac.signal);
    return () => ac.abort();
  }, [load]);

  const initial = useMemo(() => {
    if (!read) return null;
    // Later changes of the lists do not reset what is being filled in.
    const { projects, providers } = useAppStore.getState();
    const project = projects.find((p) => p.id === task.project);
    const choice = project && settleChoice(project, onlineProviders(providers), {});
    return blankForm(daemonZone(read.list), read.now, { task: task.id, project: task.project, repeat: "once", ...choice });
  }, [read, task.id, task.project]);

  if (!read || !initial) {
    return (
      <Modal open onOpenChange={onClose} title="예약 만들기" description={`#${task.number} ${task.title}`} className="max-w-xl">
        {error ? (
          <div className="space-y-3">
            <FormError>{error}</FormError>
            <Button
              onClick={() => {
                setError("");
                load();
              }}
            >
              다시 시도
            </Button>
          </div>
        ) : (
          <p role="status" className="py-6 text-center text-[12.5px] text-faint">
            불러오는 중…
          </p>
        )}
      </Modal>
    );
  }
  const daemon = daemonZone(read.list);
  const same = read.list.schedules.filter((sc) => sc.task === task.id && sc.enabled);
  return (
    <ScheduleDialog
      open
      onOpenChange={(open) => !open && onClose()}
      editing=""
      initial={initial}
      daemon={daemon}
      zoneDiffers={zonesDiffer(browserZone(), daemon, read.now)}
      now={read.now}
      projects={projects}
      providers={online}
      registered={providers}
      sessions={sessions}
      note={
        same.length > 0 && (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md border border-border bg-panel2 px-2.5 py-2 text-[12px] text-dim">
            <span className="min-w-0 flex-1">이 작업은 이미 예약되어 있습니다: {same.map((sc) => repeatText(sc, daemon, read.now)).join(", ")}</span>
            <Button
              size="xs"
              variant="ghost"
              onClick={() => {
                onClose();
                useUI.getState().editSchedule(same[0].id);
              }}
            >
              기존 예약 편집
            </Button>
          </div>
        )
      }
      onSaved={() => toast(`#${task.number} 작업을 예약했습니다`, "success", undefined, { label: "예약 보기", run: () => useUI.getState().openSchedules() })}
    />
  );
}
