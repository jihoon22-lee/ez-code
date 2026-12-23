// Everything on the day that is chosen in the calendar.
import { Plus } from "lucide-react";
import { buildTaskMenu } from "../../lib/menus/task-menus";
import { repeatText, type Schedule, type ZoneSpec } from "../../lib/schedules";
import { cn } from "../../lib/utils";
import { dayText, dueState } from "../../lib/work";
import type { CalendarItem } from "../../lib/work-calendar";
import type { ListedTask } from "../../store/work";
import { ContextMenuArea } from "../../ui/action-menu";
import { Button } from "../../ui/primitives";
import { RowBox } from "../SessionRow";
import { PriorityMark, StatusMark } from "./parts";
import { taskActions } from "./task-actions";
import { runTime } from "./use-scheduled-runs";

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
  return (
    <section aria-labelledby="calendar-day" className="space-y-2">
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
        <RowBox>
          {items.map((item) => {
            const row = <Row item={item} today={today} schedule={item.kind === "run" ? schedules.get(item.schedule) : undefined} zone={zone} placeOf={placeOf} open={item.kind !== "run" && item.task.id === open} onOpen={onOpen} />;
            return item.kind === "run" ? (
              <div key={item.id}>{row}</div>
            ) : (
              <ContextMenuArea key={item.id} items={() => buildTaskMenu(item.task, taskActions(item.task))} header={`#${item.task.number} ${item.task.title}`}>
                <div>{row}</div>
              </ContextMenuArea>
            );
          })}
        </RowBox>
      )}
    </section>
  );
}

function Row({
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
}
