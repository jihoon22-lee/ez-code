// The notes as cards. A card says how the note begins, whose it is and when
// it was changed last; pressing it opens the note beside the list.
import { memo, startTransition, useEffect, useMemo, useState } from "react";
import { Bot, NotebookPen, Pin, StickyNote, UserRound } from "lucide-react";
import { excerptText } from "../../lib/note-text";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWork, type ListedNote } from "../../store/work";
import { Ago } from "../../ui/elapsed";
import { Button, EmptyState } from "../../ui/primitives";

const STEP = 50;

export function NoteList({ project }: { project: string }) {
  const all = useWork((s) => s.notes);
  const projects = useAppStore((s) => s.projects);
  const open = useUI((s) => (s.workItem?.kind === "note" ? s.workItem.id : ""));
  // The store has them in this order for each Project; here it is one for all.
  const notes = useMemo(
    () => all.filter((n) => !project || n.project === project).sort((a, b) => Number(b.pinned ?? false) - Number(a.pinned ?? false) || b.updated - a.updated),
    [all, project],
  );
  // A Project can have 500: the ones below the first screens follow while the page stays free.
  const [shown, setShown] = useState(STEP);
  useEffect(() => {
    if (shown < notes.length) startTransition(() => setShown(shown + STEP));
  }, [shown, notes.length]);
  const names = useMemo(() => new Map(projects.map((p) => [p.id, p.name])), [projects]);

  if (notes.length === 0) {
    return (
      <EmptyState
        icon={<StickyNote size={18} />}
        title="메모가 없습니다"
        description="프로젝트의 규칙이나 결정한 내용을 적어 두세요. 에이전트가 일을 시작하기 전에 읽고, 일하면서 알아낸 것도 메모로 남깁니다."
        action={
          <Button variant="primary" onClick={() => useUI.getState().showWorkItem({ kind: "note", project: project || projects[0].id, id: "" })}>
            <NotebookPen size={14} /> 메모 쓰기
          </Button>
        }
      />
    );
  }
  return (
    <ul aria-label="메모" className="grid gap-2.5 grid-cols-[repeat(auto-fill,minmax(min(100%,15rem),1fr))] px-4 @2xl/work:px-6 py-4">
      {notes.slice(0, shown).map((note) => (
        <NoteCard key={note.id} note={note} place={project ? undefined : names.get(note.project)} open={note.id === open} />
      ))}
    </ul>
  );
}

interface CardProps {
  note: ListedNote;
  /** Its Project, where all are shown. */
  place?: string;
  open: boolean;
}

const NoteCard = memo(function NoteCard({ note, place, open }: CardProps) {
  // Not who wrote last: an agent that adds to the user's note leaves it the user's.
  const own = note.editor === "user";
  const Owner = own ? UserRound : Bot;
  return (
    // Hundreds of cards: the ones out of sight are not laid out.
    <li className="[content-visibility:auto] [contain-intrinsic-size:auto_8.5rem]">
      <button
        type="button"
        aria-current={open || undefined}
        data-note={note.id}
        onClick={() => useUI.getState().showWorkItem({ kind: "note", project: note.project, id: note.id })}
        className={cn(
          "h-full w-full min-h-[8rem] flex flex-col gap-1.5 rounded-lg border px-3.5 py-3 text-left cursor-pointer transition-colors -outline-offset-2",
          open ? "border-accent bg-panel2" : "border-border bg-panel hover:bg-panel2/60",
        )}
      >
        <span className="flex items-start gap-2 w-full">
          <span title={note.title} className="flex-1 min-w-0 line-clamp-2 break-words text-[13.5px] font-semibold text-text">
            {note.title}
          </span>
          {note.pinned && <Pin size={13} role="img" aria-label="고정한 메모" className="mt-[3px] shrink-0 text-accent" />}
        </span>
        <span className="flex-1 w-full line-clamp-3 break-words text-[12.5px] leading-[1.5] text-dim">{excerptText(note)}</span>
        <span className="flex items-center gap-1.5 w-full min-w-0 text-[12px] text-faint">
          <Owner size={12} aria-hidden className="shrink-0" />
          <span className="shrink-0">{own ? "내 메모" : "에이전트 메모"}</span>
          <Ago at={note.updated} className="shrink-0" />
          {place && (
            <span title={place} className="ml-auto min-w-0 truncate">
              {place}
            </span>
          )}
        </span>
      </button>
    </li>
  );
}, sameCard);

/** The store makes its rows anew with every change in any Project. */
function sameCard(a: CardProps, b: CardProps): boolean {
  return a.note.id === b.note.id && a.note.revision === b.note.revision && a.note.updated === b.note.updated && a.place === b.place && a.open === b.open;
}
