// What a search finds in the tasks and notes, in all of their texts. The
// Daemon searches; the results stay while one of them is open beside.
import { useEffect, useMemo, useState, type KeyboardEvent } from "react";
import { AlertTriangle, RefreshCw, SearchX, StickyNote } from "lucide-react";
import { markWords } from "../../lib/marked-words";
import { excerptText } from "../../lib/note-text";
import { cn } from "../../lib/utils";
import { searchWork, type WorkHit } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWork } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { Button, EmptyState } from "../../ui/primitives";
import { RowBox } from "../SessionRow";
import { StatusMark } from "./parts";

const TYPING_MS = 250;
/** As many as the Daemon answers with. */
const LIMIT = 50;

interface Asked {
  query: string;
  project: string;
}

export function WorkSearch({ query, project }: { query: string; project: string }) {
  // Searched again when something changed: a result can be done or gone by now.
  const tasks = useWork((s) => s.tasks);
  const notes = useWork((s) => s.notes);
  const [found, setFound] = useState<Asked & { hits: WorkHit[] }>();
  const [failed, setFailed] = useState<Asked & { why: string }>();
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    const timer = setTimeout(() => {
      searchWork(query, project, abort.signal).then(
        (hits) => {
          if (abort.signal.aborted) return;
          setFound({ query, project, hits });
          setFailed(undefined);
        },
        (err) => {
          if (!abort.signal.aborted) setFailed({ query, project, why: refusalText(err) });
        },
      );
    }, TYPING_MS);
    return () => {
      clearTimeout(timer);
      abort.abort();
    };
  }, [query, project, tasks, notes, attempt]);

  const names = useAppStore((s) => s.projects);
  const placeOf = useMemo(() => (project ? undefined : new Map(names.map((p) => [p.id, p.name]))), [names, project]);
  const open = useUI((s) => s.workItem?.id);

  const isThis = (asked: Asked | undefined) => asked?.query === query && asked.project === project;
  // One that was only to refresh what is shown is not told.
  if (failed && isThis(failed) && !isThis(found)) {
    return (
      <EmptyState
        icon={<AlertTriangle size={18} />}
        title="검색하지 못했습니다"
        description={failed.why}
        action={
          <Button
            variant="primary"
            onClick={() => {
              setFailed(undefined);
              setAttempt((n) => n + 1);
            }}
          >
            <RefreshCw size={13} /> 다시 시도
          </Button>
        }
      />
    );
  }
  // The results of the words before stay until the new ones are here.
  if (!found || found.project !== project) {
    return (
      <p role="status" className="py-16 text-center text-[12.5px] text-faint">
        찾는 중…
      </p>
    );
  }
  const { hits } = found;
  if (hits.length === 0) {
    return (
      <div role="status">
        <EmptyState icon={<SearchX size={18} />} title="찾은 작업과 메모가 없습니다" description={`‘${found.query}’에 맞는 것이 없습니다. 낱말을 줄이거나 다른 말로 찾아보세요.`} />
      </div>
    );
  }
  return (
    <div data-work-results onKeyDown={walk} aria-busy={found.query !== query} className="px-4 @2xl/work:px-6 py-4 space-y-5">
      <p role="status" className={hits.length < LIMIT ? "sr-only" : "text-[12.5px] text-dim"}>
        {hits.length < LIMIT ? `${hits.length}개를 찾았습니다` : `먼저 찾은 ${LIMIT}개만 보여 줍니다. 낱말을 더하면 줄어듭니다.`}
      </p>
      {([["작업", "task"], ["메모", "note"]] as const).map(([name, kind]) => {
        const own = hits.filter((h) => h.kind === kind);
        return own.length === 0 ? null : (
          <section key={kind} aria-label={name}>
            <h2 className="mb-1.5 text-[12.5px] font-semibold text-text">
              {name} <span className="font-normal text-dim tabular-nums">{own.length}</span>
            </h2>
            <RowBox>
              {own.map((hit) => (
                <Hit key={hit.id} hit={hit} query={found.query} place={placeOf?.get(hit.project)} open={hit.id === open} />
              ))}
            </RowBox>
          </section>
        );
      })}
    </div>
  );
}

function Hit({ hit, query, place, open }: { hit: WorkHit; query: string; place?: string; open: boolean }) {
  const excerpt = excerptText(hit);
  return (
    <button
      type="button"
      data-work-hit={hit.id}
      aria-current={open || undefined}
      onClick={() => useUI.getState().showWorkItem({ kind: hit.kind, project: hit.project, id: hit.id })}
      className={cn("w-full flex items-start gap-2.5 px-3.5 py-2.5 text-left text-[12.5px] leading-[1.45] cursor-pointer transition-colors -outline-offset-2", open ? "bg-panel2" : "hover:bg-panel2/60")}
    >
      <span className="h-[1.45em] flex items-center shrink-0">{hit.status ? <StatusMark status={hit.status} /> : <StickyNote size={14} aria-hidden className="text-faint" />}</span>
      <span className="flex-1 min-w-0 flex flex-col gap-0.5">
        <span className="flex items-baseline gap-2">
          <span title={hit.title} className={cn("flex-1 min-w-0 line-clamp-2 break-words text-[13px]", hit.status === "done" ? "text-dim" : "font-medium text-text")}>
            {hit.number !== undefined && <span className="mr-1.5 font-normal text-dim tabular-nums">#{hit.number}</span>}
            <Marked text={hit.title} query={query} />
          </span>
          {place && (
            <span title={place} className="shrink-0 max-w-[40%] truncate text-[12px] text-faint">
              {place}
            </span>
          )}
        </span>
        {excerpt && (
          <span className="line-clamp-2 break-words text-dim">
            <Marked text={excerpt} query={query} />
          </span>
        )}
      </span>
    </button>
  );
}

function Marked({ text, query }: { text: string; query: string }) {
  const parts = useMemo(() => markWords(text, query), [text, query]);
  return parts.map((part, i) =>
    part.marked ? (
      <mark key={i} className="rounded-[3px] bg-accent/25 text-text">
        {part.text}
      </mark>
    ) : (
      part.text
    ),
  );
}

/** ArrowDown in the search box: the first result. */
export function enterResults(from: HTMLElement): boolean {
  const first = from.closest("[data-work-view]")?.querySelector<HTMLElement>("[data-work-hit]");
  first?.focus();
  return Boolean(first);
}

/** ↑ and ↓ go from result to result, and from the first back to the search box. */
function walk(e: KeyboardEvent<HTMLElement>) {
  if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
  e.preventDefault();
  const rows = [...e.currentTarget.querySelectorAll<HTMLElement>("[data-work-hit]")];
  const at = rows.findIndex((row) => row === document.activeElement);
  const next = at + (e.key === "ArrowDown" ? 1 : -1);
  if (next < 0) e.currentTarget.closest("[data-work-view]")?.querySelector<HTMLElement>("[data-work-search]")?.focus();
  else rows[next]?.focus();
}
