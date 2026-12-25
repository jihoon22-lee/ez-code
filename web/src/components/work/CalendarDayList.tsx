// Everything on the day that is chosen in the calendar.
import { memo, useEffect, useRef, useState } from "react";
import { Plus } from "lucide-react";
import { repeatText, type Schedule, type ZoneSpec } from "../../lib/schedules";
import { cn } from "../../lib/utils";
import { dayText, dueState } from "../../lib/work";
import type { CalendarItem } from "../../lib/work-calendar";
import type { ListedTask } from "../../store/work";
import { Button } from "../../ui/primitives";
import { RowBox } from "../SessionRow";
import { PriorityMark, StatusMark } from "./parts";
import { TaskMenuArea } from "./TaskMenuArea";
import { runTime } from "./use-scheduled-runs";

const PAGE = 24;

export function CalendarDayList({
  day,
  today,
  items,
  schedules,
  zone,
  placeOf,
  open,
  onOpen,
  onAdd,
}: {
  day: string;
  today: string;
  items: readonly CalendarItem<ListedTask>[];
  schedules: ReadonlyMap<string, Schedule>;
  zone?: ZoneSpec;
  /** The names of the Projects where all are shown. */
  placeOf?: ReadonlyMap<string, string>;
  /** ID of the task that is open beside. */
  open?: string;
  onOpen: (item: CalendarItem<ListedTask>) => void;
  onAdd: () => void;
}) {
  const [shown, setShown] = useState(PAGE);
  const section = useRef<HTMLElement>(null);
  const edge = useRef<HTMLDivElement>(null);
  const focusNext = useRef(false);
  const more = items.length > shown;
  useEffect(() => {
    // Keyboard users can request another page and continue at its first row.
    if (focusNext.current) {
      focusNext.current = false;
      section.current?.querySelectorAll<HTMLElement>("[data-calendar-item]")[shown - PAGE]?.focus();
    }
    const target = edge.current;
    if (!target || !more || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting && !target.contains(document.activeElement)) setShown(shown + PAGE);
    }, { root: target.closest("[data-work-scroll]"), rootMargin: "0px 0px 240px" });
    observer.observe(target);
    return () => observer.disconnect();
  }, [more, shown]);

  const rows = items.slice(0, shown);
  return (
    <section ref={section} aria-labelledby="calendar-day" className="space-y-2">
      <div className="flex items-center justify-between gap-3">
        <h3 id="calendar-day" className="text-[13.5px] font-semibold text-text">
          {dayText(day, today)}
          {day === today && <span className="ml-1.5 font-normal text-dim">오늘</span>}
        </h3>
        <Button aria-label={`마감일이 ${dayText(day, today)}인 작업 추가`} onClick={onAdd}>
          <Plus size={13} /> 작업 추가
        </Button>
      </div>
      {items.length === 0 ? (
        <p className="py-2 text-[12.5px] text-dim">이날은 마감이나 예약이 없습니다.</p>
      ) : (
        <TaskMenuArea find={(id) => {
          const item = rows.find((entry) => entry.kind !== "run" && entry.task.id === id);
          return item && item.kind !== "run" ? item.task : undefined;
        }}>
          <RowBox>
            {rows.map((item) => (
              <Row key={item.id} item={item} today={today} schedule={item.kind === "run" ? schedules.get(item.schedule) : undefined} zone={zone} placeOf={placeOf} open={item.kind !== "run" && item.task.id === open} onOpen={onOpen} />
            ))}
          </RowBox>
          {more && (
            <div ref={edge} className="flex justify-center pt-2">
              <Button onClick={() => {
                focusNext.current = true;
                setShown(shown + PAGE);
              }}>더 보기 · {items.length - shown}개 남음</Button>
            </div>
          )}
        </TaskMenuArea>
      )}
    </section>
  );
}

const Row = memo(function Row({
  item,
  today,
  schedule,
  zone,
  placeOf,
  open,
  onOpen,
}: {
  item: CalendarItem<ListedTask>;
  today: string;
  schedule?: Schedule;
  zone?: ZoneSpec;
  placeOf?: ReadonlyMap<string, string>;
  open: boolean;
  onOpen: (item: CalendarItem<ListedTask>) => void;
}) {
  const task = item.kind === "run" ? undefined : item.task;
  const title = item.kind === "run" ? item.name : item.task.title;
  const late = item.kind === "due" && dueState(item.task, today) === "late";
  const place = placeOf?.get((task ?? schedule)?.project ?? "");
  return (
    <button
      type="button"
      data-calendar-item={item.id}
      data-calendar-task={task?.id}
      aria-current={open || undefined}
      onClick={() => onOpen(item)}
      className={cn("w-full flex items-start gap-2.5 px-3.5 py-2.5 text-left text-[12.5px] leading-[1.45] cursor-pointer transition-colors -outline-offset-2", open ? "bg-panel2" : "hover:bg-panel2/60")}
    >
      <span className={cn("w-10 shrink-0 tabular-nums", late ? "text-danger" : "text-dim")}>{item.kind === "run" ? zone && runTime(item, zone) : item.kind === "due" ? "마감" : "시작"}</span>
      <span className="flex-1 min-w-0 flex flex-col gap-0.5">
        <span title={title} className={cn("line-clamp-2 break-words text-[13px]", task?.status === "done" ? "text-dim" : "font-medium text-text")}>
          {task && <span className="mr-1.5 font-normal text-dim tabular-nums">#{task.number}</span>}
          {title}
        </span>
        <span className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[12px] text-dim">
          {task && <StatusMark status={task.status} label size={12} />}
          {task && <PriorityMark priority={task.priority} />}
          {item.kind === "run" && item.count > 1 && <span>이날 {item.count}회</span>}
          {schedule && zone && <span>{repeatText(schedule, zone, item.kind === "run" ? item.at : 0)}</span>}
          {place && <span className="text-faint truncate min-w-0">{place}</span>}
        </span>
      </span>
    </button>
  );
});
