// A month of what is due, what starts and what the schedules will run, and
// the list of the day that is chosen. Days are the browser's; the runs come
// by the days and the clock of the Daemon, which is said when they differ.
import { useMemo, useState } from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { scheduleName } from "../../lib/schedules";
import { addMonths, itemsByDay, monthOf, weeksOf, type CalendarItem } from "../../lib/work-calendar";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWork, type ListedTask } from "../../store/work";
import { Button, IconButton } from "../../ui/primitives";
import { CalendarDayList } from "./CalendarDayList";
import { CalendarGrid } from "./CalendarGrid";
import { useToday } from "./parts";
import { useScheduledRuns } from "./use-scheduled-runs";

export function WorkCalendar({ project }: { project: string }) {
  const today = useToday();
  const [day, setDay] = useState(today);
  const month = monthOf(day);
  const weeks = useMemo(() => weeksOf(month), [month]);
  const { days, schedules, zone, otherZone, error, retry } = useScheduledRuns(weeks[0][0], weeks[weeks.length - 1][6]);
  const tasks = useWork((s) => s.tasks);
  const projects = useAppStore((s) => s.projects);
  const open = useUI((s) => (s.workItem?.kind === "task" ? s.workItem.id : undefined));

  const items = useMemo(() => {
    const titles = new Map(tasks.map((t) => [t.id, t.title]));
    const names = new Map(
      [...schedules.values()].filter((sc) => !project || sc.project === project).map((sc) => [sc.id, (sc.task && titles.get(sc.task)) || scheduleName(sc)]),
    );
    return itemsByDay(project ? tasks.filter((t) => t.project === project) : tasks, days, names);
  }, [tasks, days, schedules, project]);
  const placeOf = useMemo(() => (project ? undefined : new Map(projects.map((p) => [p.id, p.name]))), [projects, project]);

  const openItem = (item: CalendarItem<ListedTask>) => {
    const ui = useUI.getState();
    if (item.kind === "run") ui.editSchedule(item.schedule);
    else ui.showWorkItem({ kind: "task", project: item.task.project, id: item.task.id });
  };

  return (
    <div className="@container/calendar">
      <div className="px-4 @2xl/calendar:px-6 py-4 space-y-3">
        <div className="flex items-center gap-1">
          <h2 id="calendar-month" aria-live="polite" className="mr-auto text-[15px] font-semibold text-text tabular-nums">
            {Number(month.slice(0, 4))}년 {Number(month.slice(5))}월
          </h2>
          <IconButton aria-label="이전 달" onClick={() => setDay(addMonths(day, -1))}>
            <ChevronLeft size={16} />
          </IconButton>
          <Button onClick={() => setDay(today)}>오늘</Button>
          <IconButton aria-label="다음 달" onClick={() => setDay(addMonths(day, 1))}>
            <ChevronRight size={16} />
          </IconButton>
        </div>
        {error && (
          <div role="alert" className="flex items-center gap-3 rounded-lg border border-warning/40 bg-warning/8 px-3 py-2 text-[12.5px] text-text">
            <span className="flex-1 min-w-0 break-words">예약을 불러오지 못했습니다. {error}</span>
            <Button size="xs" onClick={retry}>
              다시 시도
            </Button>
          </div>
        )}
        <CalendarGrid label="calendar-month" weeks={weeks} month={month} day={day} today={today} items={items} zone={zone} onDay={setDay} onOpen={openItem} />
        {otherZone && <p className="text-[12px] text-dim">예약의 날짜와 시각은 ez-code가 실행되는 컴퓨터의 시간대({otherZone})를 따릅니다.</p>}
        <CalendarDayList
          day={day}
          today={today}
          items={items.get(day) ?? []}
          schedules={schedules}
          zone={zone}
          placeOf={placeOf}
          open={open}
          onOpen={openItem}
          onAdd={() => useUI.getState().setWorkDialog({ kind: "new", project, draft: { due: day } })}
        />
      </div>
    </div>
  );
}
