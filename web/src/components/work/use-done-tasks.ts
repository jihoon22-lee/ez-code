import { useEffect, useMemo, useRef, useState } from "react";
import { fetchClosedTasks } from "../../lib/work";
import { refusalText } from "../../store/work-actions";
import { useWork, type ListedTask } from "../../store/work";
import { joinDone } from "./task-order";

/** What one call of fetchClosedTasks answers at most. */
const PAGE = 50;

/** The first `count` done tasks behind `before`, or all there are. */
async function readOlder(project: string, before: number, count: number, signal: AbortSignal): Promise<ListedTask[]> {
  const out: ListedTask[] = [];
  while (out.length < count) {
    const page = await fetchClosedTasks(project, out.at(-1)?.closed ?? before, signal);
    out.push(...page.map((task) => ({ ...task, project })));
    if (page.length < PAGE) break;
  }
  return out;
}

export interface DoneTasks {
  tasks: ListedTask[];
  /** How many there are in all. */
  total: number;
  more: boolean;
  reading: boolean;
  /** Why the older ones could not be read. */
  error: string;
  readMore: () => void;
}

/**
 * The done tasks among `tasks`, and the older ones the store does not keep.
 * Those are read again from their beginning each time, also when something of
 * the Project changed: one of them may have been opened again or deleted.
 */
export function useDoneTasks(tasks: readonly ListedTask[]): DoneTasks {
  const works = useWork((s) => s.projects);
  const [older, setOlder] = useState<Readonly<Record<string, readonly ListedTask[]>>>({});
  const [reading, setReading] = useState(false);
  const [error, setError] = useState("");
  const run = useRef<AbortController>(undefined);

  const joined = useMemo(() => joinDone(tasks, older, (id) => works[id]?.closed ?? 0), [tasks, older, works]);

  const read = async (wanted: Record<string, number>) => {
    run.current?.abort();
    const { signal } = (run.current = new AbortController());
    setReading(true);
    setError("");
    try {
      const lists = await Promise.all(
        Object.entries(wanted).map(async ([project, count]) => {
          const last = Math.min(...(works[project]?.tasks ?? []).flatMap((t) => (t.status === "done" && t.closed ? [t.closed] : [])));
          return [project, Number.isFinite(last) ? await readOlder(project, last, count, signal) : []] as const;
        }),
      );
      if (!signal.aborted) setOlder((now) => ({ ...now, ...Object.fromEntries(lists) }));
    } catch (err) {
      if (!signal.aborted) setError(refusalText(err));
    } finally {
      if (!signal.aborted) setReading(false);
    }
  };

  useEffect(() => () => run.current?.abort(), []);

  const seen = useRef(works);
  useEffect(() => {
    const changed = Object.entries(older).filter(([project, list]) => list.length > 0 && works[project] !== seen.current[project]);
    seen.current = works;
    if (changed.length) void read(Object.fromEntries(changed.map(([project, list]) => [project, list.length])));
    // Only a change of the store asks for this; what was read must not ask again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [works]);

  return {
    tasks: joined.tasks,
    total: joined.total,
    more: joined.more.length > 0,
    reading,
    error,
    readMore: () => void read(Object.fromEntries(joined.more.map((project) => [project, (older[project]?.length ?? 0) + PAGE]))),
  };
}
