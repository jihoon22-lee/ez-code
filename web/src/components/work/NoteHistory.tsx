// What happened to a note, the last first, one line each.
import { useMemo, useState } from "react";
import type { TaskEntry } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { Ago } from "../../ui/elapsed";
import { Button } from "../../ui/primitives";
import { noteEntryText, WRITERS } from "./note-words";

const SHOWN = 5;

export function NoteHistory({ history }: { history: readonly TaskEntry[] }) {
  const [all, setAll] = useState(false);
  const newest = useMemo(() => [...history].reverse(), [history]);
  return (
    <section aria-label="기록" className="space-y-1.5">
      <h3 className="text-[12.5px] font-semibold text-text">기록</h3>
      <ul className="space-y-1 text-[12.5px] text-dim">
        {(all ? newest : newest.slice(0, SHOWN)).map((entry) => (
          <li key={entry.id} className="flex items-baseline gap-3">
            <span className="flex-1 min-w-0 break-words">
              {WRITERS[entry.actor]}
              {entry.label && <Session entry={entry} />} {noteEntryText(entry)}
            </span>
            <Ago at={entry.at} className="shrink-0 text-faint" />
          </li>
        ))}
      </ul>
      {!all && newest.length > SHOWN && (
        <Button variant="ghost" size="xs" className="-ml-2" onClick={() => setAll(true)}>
          이전 기록 보기
        </Button>
      )}
    </section>
  );
}

/** The agent's session: a way to it while the page knows it. */
function Session({ entry }: { entry: TaskEntry }) {
  const known = useAppStore((s) => Boolean(entry.session && s.sessionsByKey[entry.session]));
  if (!known) return <> ({entry.label})</>;
  return (
    <>
      {" "}
      (
      <button type="button" onClick={() => useUI.getState().openSession(entry.session!)} className="text-accent hover:underline cursor-pointer text-left">
        {entry.label}
      </button>
      )
    </>
  );
}
