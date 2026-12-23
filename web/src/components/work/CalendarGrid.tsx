// The month as a grid of days. One day is chosen and has the focus of the
// keyboard; what stands on it is listed below the grid. Where there is no
// room for titles a day shows only how much there is.
import { memo, useCallback, useEffect, useRef } from "react";
import { Clock } from "lucide-react";
import { dayName, WEEK_ORDER, type ZoneSpec } from "../../lib/schedules";
import { dayText, dueState } from "../../lib/work";
import { dayAfterKey, itemsText, monthOf, type CalendarItem } from "../../lib/work-calendar";
import { cn } from "../../lib/utils";
import type { ListedTask } from "../../store/work";
import { StatusMark } from "./parts";
import { runTime } from "./use-scheduled-runs";

const SHOWN = 3;
const NOTHING: readonly never[] = [];

export function CalendarGrid({
  label,
  weeks,
  month,
  day: chosen,
  today,
  items,
  zone,
  onDay,
  onOpen,
}: {
  /** ID of the heading. */
  label: string;
  weeks: readonly string[][];
  month: string;
  day: string;
  today: string;
  items: ReadonlyMap<string, readonly CalendarItem<ListedTask>[]>;
  /** The Daemon's: a run's time is told in it. */
  zone?: ZoneSpec;
  onDay: (day: string) => void;
  onOpen: (item: CalendarItem<ListedTask>) => void;
}) {
  const grid = useRef<HTMLDivElement>(null);
  // The focus goes with the day, also into another month.
  const follow = useRef(false);
  useEffect(() => {
    if (!follow.current) return;
    follow.current = false;
    grid.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus();
  }, [chosen]);
  const go = useCallback(
    (day: string) => {
      follow.current = true;
      onDay(day);
    },
    [onDay],
  );
  return (
    <div
      ref={grid}
      role="grid"
      aria-labelledby={label}
      onKeyDown={(e) => {
        if (e.ctrlKey || e.metaKey || e.altKey) return;
        const next = dayAfterKey(chosen, e.key);
        if (!next) return;
        e.preventDefault();
        go(next);
      }}
      className="rounded-lg border border-border bg-border overflow-hidden grid gap-px"
    >
      <div role="row" className="grid grid-cols-7 gap-px">
        {WEEK_ORDER.map((weekday) => (
          <div key={weekday} role="columnheader" className={cn("bg-panel py-1.5 text-center text-[12px]", weekday === 0 ? "text-danger" : "text-dim")}>
            {dayName(weekday)}
          </div>
        ))}
      </div>
      {weeks.map((week) => (
        <div key={week[0]} role="row" className="grid grid-cols-7 gap-px">
          {week.map((day) => (
            <Day
              key={day}
              day={day}
              today={today}
              outside={monthOf(day) !== month}
              chosen={day === chosen}
              items={items.get(day) ?? NOTHING}
              zone={zone}
              onChoose={go}
              onOpen={onOpen}
            />
          ))}
        </div>
      ))}
    </div>
  );
}

/** Memoised: another day is chosen without drawing the whole month again. */
const Day = memo(function Day({
  day,
  today,
  outside,
  chosen,
  items,
  zone,
  onChoose,
  onOpen,
}: {
  day: string;
  today: string;
  outside: boolean;
  chosen: boolean;
  items: readonly CalendarItem<ListedTask>[];
  zone?: ZoneSpec;
  onChoose: (day: string) => void;
  onOpen: (item: CalendarItem<ListedTask>) => void;
}) {
  const isToday = day === today;
  const more = items.length - SHOWN;
  return (
    <div
      role="gridcell"
      tabIndex={chosen ? 0 : -1}
      data-day={day}
      aria-selected={chosen}
      aria-current={isToday ? "date" : undefined}
      aria-label={[dayText(day, today), isToday && "오늘", itemsText(items) || "일정 없음"].filter(Boolean).join(", ")}
      onClick={() => onChoose(day)}
      className={cn(
        "min-w-0 min-h-12 @2xl/calendar:min-h-[6.75rem] flex flex-col items-center @2xl/calendar:items-stretch gap-0.5 p-1 cursor-pointer -outline-offset-2 transition-colors",
        chosen ? "bg-panel3" : outside ? "bg-bg" : "bg-panel hover:bg-panel2",
      )}
    >
      <span
        className={cn(
          "inline-flex items-center justify-center min-w-[1.375rem] h-[1.375rem] px-1 rounded-full text-[12px] tabular-nums @2xl/calendar:self-start",
          isToday ? "bg-accent text-accent-fg font-semibold" : outside ? "text-faint" : "text-text",
        )}
      >
        {Number(day.slice(8))}
      </span>
      {items.length > 0 && (
        <>
          <span className="@2xl/calendar:hidden min-w-[1.125rem] px-1 rounded bg-panel3 text-center text-[12px] leading-[1.125rem] tabular-nums text-dim">{items.length}</span>
          <span className="hidden @2xl/calendar:flex flex-col gap-0.5 min-w-0">
            {items.slice(0, SHOWN).map((item) => (
              <Line key={item.id} item={item} today={today} zone={zone} onOpen={onOpen} />
            ))}
            {more > 0 && <span className="px-1 text-[12px] leading-[1.25rem] text-dim tabular-nums">+{more}</span>}
          </span>
        </>
      )}
    </div>
  );
});

/** One line of a day. The pointer opens it from here, the keyboard from the list below. */
function Line({ item, today, zone, onOpen }: { item: CalendarItem<ListedTask>; today: string; zone?: ZoneSpec; onOpen: (item: CalendarItem<ListedTask>) => void }) {
  const run = item.kind === "run" ? item : undefined;
  const task = item.kind === "run" ? undefined : item.task;
  const title = run ? run.name : task!.title;
  const late = item.kind === "due" && dueState(item.task, today) === "late";
  return (
    <span
      title={run ? [zone && runTime(run, zone), title, run.count > 1 && `${run.count}회`].filter(Boolean).join(" ") : title}
      onClick={() => onOpen(item)}
      className={cn("flex items-center gap-1 min-w-0 px-1 rounded text-[12px] leading-[1.25rem] hover:bg-panel3", task?.status === "done" ? "text-faint" : late ? "text-danger" : "text-text")}
    >
      {item.kind === "due" && <StatusMark status={item.task.status} size={12} />}
      {item.kind === "start" && <span className="shrink-0 text-dim">시작</span>}
      {run && <Clock size={12} aria-hidden className="shrink-0 text-dim" />}
      {/* A narrow day keeps the room for the name. */}
      {run && zone && <span className="hidden @5xl/calendar:inline shrink-0 text-dim tabular-nums">{runTime(run, zone)}</span>}
      <span className="truncate min-w-0">{title}</span>
      {run && run.count > 1 && <span className="hidden @5xl/calendar:inline ml-auto shrink-0 text-dim tabular-nums">{run.count}회</span>}
    </span>
  );
}
