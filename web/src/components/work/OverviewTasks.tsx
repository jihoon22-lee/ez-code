// The tasks that ask something of the user, on the overview: work that is done
// but for the user's word, tasks an agent proposes, and what is due.
import { useMemo } from "react";
import { assignedSession, dueNow, type TaskRow } from "../../lib/work";
import { useUI } from "../../store/ui-store";
import { useWork, type ListedTask } from "../../store/work";
import { Heading, MoreRows } from "../overview-parts";
import { useToday } from "./parts";
import { TaskListRow } from "./TaskListRow";
import { TaskMenuArea } from "./TaskMenuArea";
import { usePlaces } from "./use-places";

const ROWS = 5;

/** `told` are the sessions the overview shows above: one whose end was not looked at yet says what there is to check. */
export function overviewTasks<T extends TaskRow>(tasks: readonly T[], told: ReadonlySet<string>, today: string): { answer: T[]; due: T[] } {
  const review = tasks.filter((t) => t.status === "review" && !told.has(assignedSession(t)?.target ?? ""));
  return {
    answer: [...review, ...tasks.filter((t) => t.status === "proposed")],
    due: dueNow(tasks, today).filter((t) => t.status !== "review"),
  };
}

export function OverviewTasks({ told }: { told: ReadonlySet<string> }) {
  const tasks = useWork((s) => s.tasks);
  const today = useToday();
  const places = usePlaces("");
  const { answer, due } = useMemo(() => overviewTasks(tasks, told, today), [tasks, told, today]);
  if (answer.length + due.length === 0) return null;
  return (
    <TaskMenuArea find={(id) => tasks.find((t) => t.id === id)} className="@container/list space-y-6">
      <Part label="확인할 작업" tasks={answer} places={places} />
      <Part label="오늘과 지난 마감" tasks={due} places={places} />
    </TaskMenuArea>
  );
}

function Part({ label, tasks, places }: { label: string; tasks: readonly ListedTask[]; places: ReadonlyMap<string, string> }) {
  if (tasks.length === 0) return null;
  const rest = tasks.length - ROWS;
  return (
    <section aria-label={label} className="space-y-2">
      <Heading label={label} />
      <div className="rounded-lg border border-border bg-panel divide-y divide-border overflow-hidden">
        <ul className="divide-y divide-border">
          {tasks.slice(0, ROWS).map((t) => (
            <TaskListRow key={t.id} task={t} place={places.get(t.project) ?? ""} />
          ))}
        </ul>
        {rest > 0 && <MoreRows rest={rest} onClick={() => useUI.getState().openWork("list")} />}
      </div>
    </section>
  );
}
