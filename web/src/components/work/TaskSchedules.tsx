// The schedules that give an open task to a session, with their next run.
import { useEffect, useMemo, useState } from "react";
import { CalendarClock } from "lucide-react";
import { retryingRead, transient } from "../../lib/retrying-read";
import { browserZone, daemonZone, fetchSchedules, nextRunText, repeatText, type ScheduleList } from "../../lib/schedules";
import { streamBus } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { Section, Trouble } from "./detail-parts";

export function TaskSchedules({ task }: { task: string }) {
  const { list, error, reload } = useSchedules();
  const own = useMemo(() => list?.schedules.filter((s) => s.task === task) ?? [], [list, task]);
  if (error && !list) return <Trouble text={`이 작업의 예약을 불러오지 못했습니다. ${error}`} action="다시 시도" onAction={reload} />;
  if (!list || own.length === 0) return null;
  const daemon = daemonZone(list);
  return (
    <Section title="예약">
      <ul>
        {own.map((s) => {
          const next = nextRunText(s.next, browserZone(), daemon, list.now);
          const when = s.attention?.message ?? (!s.enabled ? "꺼져 있습니다" : next ? `다음 실행 ${next.local}${next.daemon ? `, Daemon 시각 ${next.daemon}` : ""}` : "남은 실행이 없습니다");
          // The name of the task is above; one that runs once has said when.
          const more = [s.repeat !== "once" && repeatText(s, daemon, list.now), s.title.trim()].filter(Boolean).join(", ");
          return (
            <li key={s.id}>
              <button
                type="button"
                title="예약 편집"
                onClick={() => useUI.getState().editSchedule(s.id)}
                className="w-full flex items-center gap-2 rounded-md px-2 py-1.5 pointer-coarse:min-h-[44px] text-left text-13 hover:bg-panel2 cursor-pointer"
              >
                <CalendarClock size={14} className="shrink-0 text-faint" aria-hidden />
                <span className={s.attention ? "text-warning" : "text-text"}>{when}</span>
                {more && <span className="min-w-0 truncate text-dim">{more}</span>}
              </button>
            </li>
          );
        })}
      </ul>
    </Section>
  );
}

/** All schedules, read again when the Daemon says they changed and when a dialog that can make one closes. */
function useSchedules() {
  const [list, setList] = useState<ScheduleList>();
  const [error, setError] = useState("");
  const dialog = useUI((s) => s.workDialog?.kind === "schedule");
  const reader = useMemo(
    () =>
      retryingRead(
        async () => {
          try {
            setList(await fetchSchedules());
            setError("");
          } catch (err) {
            setError(refusalText(err));
            throw err;
          }
        },
        { again: transient },
      ),
    [],
  );
  useEffect(() => {
    if (dialog) return;
    const stops = [reader.start(), streamBus.onSchedules(() => void reader.run())];
    void reader.run();
    return () => {
      for (const stop of stops) stop();
    };
  }, [reader, dialog]);
  return { list, error, reload: () => void reader.run() };
}
