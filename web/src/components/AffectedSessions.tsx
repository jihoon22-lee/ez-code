import type { ImpactItem } from "../lib/extensions";

/** The sessions, and the commands without one, that an action would cut off. */
export function AffectedSessions({ rows }: { rows: Partial<ImpactItem>[] }) {
  return (
    <ul className="max-h-[40dvh] divide-y divide-border overflow-y-auto border-t border-border" aria-label="영향을 받는 세션">
      {rows.map((item, i) => (
        <li key={`${item.key ?? item.title}-${i}`} className="flex items-baseline justify-between gap-3 py-2">
          <span className="min-w-0">
            <span className="block truncate text-13 font-medium text-text">{item.title || (item.key ? "제목 없는 세션" : "실행 중인 명령")}</span>
            {item.project && <span className="block truncate text-12 text-dim">{item.project}</span>}
          </span>
          <span className="shrink-0 text-12 text-warning">{item.reason || "진행 중"}</span>
        </li>
      ))}
    </ul>
  );
}
