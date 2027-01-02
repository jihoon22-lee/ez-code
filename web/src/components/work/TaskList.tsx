import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { ChevronDown, ChevronRight, ListTodo } from "lucide-react";
import { groupTasks, type TaskStatus } from "../../lib/work";
import { useListedTasks, type ListedTask } from "../../store/work";
import { EmptyState } from "../../ui/primitives";
import { OlderDone } from "./OlderDone";
import { StatusMark } from "./parts";
import { QuickAdd } from "./QuickAdd";
import { TaskListRow } from "./TaskListRow";
import { TaskMenuArea } from "./TaskMenuArea";
import { useDoneTasks } from "./use-done-tasks";
import { useFold } from "./use-folds";
import { useGrowing } from "./use-growing";
import { usePlaces } from "./use-places";

/** The tasks of a Project, or of all, by their state. */
export function TaskList({ project }: { project: string }) {
  const tasks = useListedTasks(project);
  const groups = useMemo(() => groupTasks(tasks).filter((g) => g.status !== "done"), [tasks]);
  const done = useDoneTasks(tasks);
  const places = usePlaces(project);
  const [, foldTodo] = useFold("list:todo");
  const list = useRef<HTMLDivElement>(null);

  // One that was just added comes into view, wherever its group is.
  const [added, setAdded] = useState("");
  useEffect(() => {
    if (added) list.current?.querySelector(`[data-task-row="${added}"]`)?.scrollIntoView({ block: "nearest" });
  }, [added]);

  return (
    <div ref={list} className="@container/list" onKeyDown={goToRow}>
      <div className="sticky top-0 z-[5] bg-bg px-4 @2xl/lists:px-6 py-3">
        <QuickAdd
          project={project}
          onAdded={(id) => {
            foldTodo(false);
            setAdded(id);
          }}
        />
      </div>
      <TaskMenuArea find={(id) => tasks.find((t) => t.id === id) ?? done.tasks.find((t) => t.id === id)} className="px-4 @2xl/lists:px-6 pb-8 space-y-4 touch:-mt-2 touch:space-y-0">
        {tasks.length === 0 && (
          <EmptyState
            icon={<ListTodo size={18} />}
            title="아직 작업이 없습니다"
            description="위에 할 일을 한 줄로 적어 보세요. 추가한 작업은 에이전트에게 맡기고, 어디까지 되었는지 여기에서 볼 수 있습니다."
          />
        )}
        {groups.map((group) => (
          <Group key={group.status} status={group.status} count={group.tasks.length}>
            <Rows tasks={group.tasks} places={places} />
          </Group>
        ))}
        {done.total > 0 && (
          <Group status="done" count={done.total} folded>
            <Rows tasks={done.tasks} places={places} />
            <OlderDone done={done} />
          </Group>
        )}
      </TaskMenuArea>
    </div>
  );
}

function Rows({ tasks, places }: { tasks: readonly ListedTask[]; places: ReadonlyMap<string, string> }) {
  const shown = useGrowing(tasks.length);
  return (
    <ul className="rounded-lg border border-border bg-panel divide-y divide-border overflow-hidden">
      {tasks.slice(0, shown).map((t) => (
        <TaskListRow key={t.id} task={t} place={places.get(t.project) ?? ""} />
      ))}
    </ul>
  );
}

function Group({ status, count, folded, children }: { status: TaskStatus; count: number; folded?: boolean; children: ReactNode }) {
  const [closed, setClosed] = useFold(`list:${status}`, folded);
  const Chevron = closed ? ChevronRight : ChevronDown;
  return (
    <section data-task-group={status} className="space-y-1.5">
      <h2>
        <button
          type="button"
          data-list-stop
          aria-expanded={!closed}
          onClick={() => setClosed(!closed)}
          // A touch has the room above the name for it, not that of the first row below.
          className="-ml-1 h-24px touch:h-[44px] pr-2 inline-flex items-center touch:items-end touch:pb-[3px] gap-1.5 rounded-md text-14 font-semibold text-text cursor-pointer scroll-mt-20"
        >
          <Chevron size={14} className="text-faint" aria-hidden />
          <StatusMark status={status} label className="gap-1.5" />
          <span className="font-normal text-dim tabular-nums">{count}</span>
        </button>
      </h2>
      {!closed && children}
    </section>
  );
}

/** ↑ and ↓ go from row to row, and over the names of the groups. */
function goToRow(e: KeyboardEvent<HTMLElement>) {
  if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || (e.key !== "ArrowDown" && e.key !== "ArrowUp")) return;
  // A menu of a row is elsewhere on the page and has arrows of its own.
  if (!(e.target instanceof HTMLElement) || !e.currentTarget.contains(e.target) || e.target.closest("input, select")) return;
  const stops = [...e.currentTarget.querySelectorAll<HTMLElement>("[data-list-stop]")];
  const row = e.target.closest("[data-task-row]") ?? e.target;
  const at = stops.findIndex((stop) => row.contains(stop));
  const next = stops[at + (e.key === "ArrowDown" ? 1 : -1)];
  if (at < 0) return;
  e.preventDefault();
  next?.focus();
}
