// The note that is open, or a new one. It is read and written in the same
// place: 쓰기 has the text as it is typed, 미리 보기 as it is shown.
import { useEffect, useEffectEvent, useRef, useState, type ReactNode } from "react";
import { AlertTriangle, FileQuestion, MessageSquarePlus, Pin, RefreshCw, Trash2, X } from "lucide-react";
import { isImeEnter, shortcutLabel } from "../../lib/shortcuts";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { startFrom } from "../../store/start-from";
import { useUI } from "../../store/ui-store";
import { Ago } from "../../ui/elapsed";
import { Button, EmptyState, IconButton, Select } from "../../ui/primitives";
import { MarkdownChunk } from "../MessageTurn";
import { ConflictChoice } from "./ConflictChoice";
import { lastWriting, promptOfNote } from "./note-words";
import { NoteHistory } from "./NoteHistory";
import { useNoteEditor } from "./use-note-editor";

/** The note that was written here last. */
let made = "";

/** As wide as the area in which it takes a touch: these stand side by side. */
const APART = "max-md:w-[44px] pointer-coarse:min-w-[44px]";

export function NoteDetail({ project, id, onClose }: { project: string; id: string; onClose: () => void }) {
  // Each note has an editor of its own. One that is new keeps it when it is
  // saved and gets its ID, so that the caret stays and the user writes on.
  const [shown, setShown] = useState({ id, editor: 0 });
  if (shown.id !== id) setShown({ id, editor: shown.id === "" && id === made ? shown.editor : shown.editor + 1 });
  return <Editor key={shown.editor} project={project} id={id} onClose={onClose} />;
}

function Editor({ project, id, onClose }: { project: string; id: string; onClose: () => void }) {
  const editor = useNoteEditor({
    project,
    id,
    onMade(home, note) {
      made = note;
      // Unless this one was closed, or another opened, while it was on its way.
      const { workItem, showWorkItem } = useUI.getState();
      if (workItem?.kind === "note" && workItem.id === id) showWorkItem({ kind: "note", project: home, id: note });
    },
  });
  const { note, title, body, draft, clash, problem, saving } = editor;
  const [writing, setWriting] = useState(!id || Boolean(draft));
  /** What was typed another time and not saved is told; what is typed now needs no telling. */
  const [cameBack, setCameBack] = useState(Boolean(draft));
  const titleRef = useRef<HTMLTextAreaElement>(null);
  const bodyRef = useRef<HTMLTextAreaElement>(null);
  const projects = useAppStore((s) => s.projects);
  const at = projects.find((p) => p.id === (id ? project : editor.home));

  useEffect(() => {
    if (!id) titleRef.current?.focus();
  }, [id]);

  const save = () => {
    setCameBack(false);
    void editor.save();
  };
  const root = useRef<HTMLDivElement>(null);
  const onKey = useEffectEvent((e: KeyboardEvent) => {
    if (!(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey || e.code !== "KeyS") return;
    // Neither the browser's dialog nor the file that is open in the tools.
    e.preventDefault();
    e.stopPropagation();
    save();
  });
  useEffect(() => {
    // The whole panel: it has the focus itself when no field in it does.
    const panel = root.current?.closest<HTMLElement>("aside") ?? root.current;
    const listen = (e: KeyboardEvent) => onKey(e);
    panel?.addEventListener("keydown", listen);
    return () => panel?.removeEventListener("keydown", listen);
  }, []);

  const gone = Boolean(problem?.gone);
  // Without the note there is nothing to write over, but text that is not
  // saved outlives a note that was deleted.
  const readable = !id || (gone ? Boolean(draft) : Boolean(note));
  let main: ReactNode;
  if (!readable) {
    main = !problem ? (
      <p role="status" className="py-16 text-center text-[12.5px] text-faint">
        메모를 불러오는 중…
      </p>
    ) : gone ? (
      <EmptyState icon={<FileQuestion size={18} />} title="삭제한 메모입니다" />
    ) : (
      <EmptyState
        icon={<AlertTriangle size={18} />}
        title="메모를 불러오지 못했습니다"
        description={problem.text}
        action={
          <Button variant="primary" onClick={editor.retry}>
            <RefreshCw size={13} /> 다시 시도
          </Button>
        }
      />
    );
  } else {
    main = (
      <>
        <div className="space-y-1">
          <textarea
            ref={titleRef}
            rows={1}
            aria-label="메모 제목"
            placeholder={id ? "제목" : "제목 (비우면 내용의 첫 줄)"}
            value={title}
            onChange={(e) => editor.type("title", e.target.value.replace(/\s*\n\s*/g, " "))}
            onKeyDown={(e) => {
              if (e.key !== "Enter" || isImeEnter(e)) return;
              e.preventDefault();
              if (writing) bodyRef.current?.focus();
            }}
            className="block w-full resize-none field-sizing-content bg-transparent text-[17px] leading-[1.4] font-semibold text-text placeholder:text-faint placeholder:font-normal outline-none rounded-md -mx-2 px-2 py-1 box-content hover:bg-panel2/60 focus:bg-panel2/60"
          />
          {note && <Writers note={note} />}
        </div>
        {gone && <Notice>이 메모는 다른 곳에서 삭제되었습니다. 저장하면 새 메모로 남습니다.</Notice>}
        {problem && !gone && (
          <Notice
            action={
              <Button size="xs" onClick={editor.retry}>
                다시 시도
              </Button>
            }
          >
            새로 읽지 못해 이전에 받은 내용을 보여 줍니다. {problem.text}
          </Notice>
        )}
        {editor.refusal && <Notice tone="danger">저장하지 못했습니다. {editor.refusal}</Notice>}
        {clash.length > 0 && note && (
          <ConflictChoice
            mine={clash.map((f) => (f === "title" ? title : body)).join("\n\n")}
            theirs={clash.map((f) => note[f]).join("\n\n")}
            onMine={() => {
              setCameBack(false);
              editor.keepMine();
            }}
            onTheirs={editor.takeTheirs}
          />
        )}
        <div>
          <div className="flex items-center gap-1 min-h-8">
            <Mode on={writing} onClick={() => setWriting(true)}>
              쓰기
            </Mode>
            <Mode on={!writing} onClick={() => setWriting(false)}>
              미리 보기
            </Mode>
            <Unsaved editor={editor} cameBack={cameBack} />
          </div>
          {writing ? (
            <textarea
              ref={bodyRef}
              aria-label="메모 내용"
              placeholder="내용 (Markdown)"
              value={body}
              onChange={(e) => editor.type("body", e.target.value)}
              className="mt-1.5 block w-full min-h-[45vh] resize-y field-sizing-content rounded-lg border border-border bg-bg px-3 py-2.5 text-[13.5px] leading-[1.65] text-text placeholder:text-faint outline-none focus:border-accent transition-colors"
            />
          ) : (
            <div className="mt-1.5 min-h-24 min-w-0 break-words">
              {body.trim() ? <MarkdownChunk text={body} workspaceId={at?.workspaces[0]?.id ?? ""} /> : <p className="py-2 text-[12.5px] text-faint">내용이 없습니다.</p>}
            </div>
          )}
        </div>
        {note && <NoteHistory history={note.history} />}
      </>
    );
  }

  return (
    <div ref={root} className="min-h-full flex flex-col">
      <header className="sticky top-0 z-[1] shrink-0 flex items-center gap-1.5 h-12 px-4 border-b border-border bg-bg @4xl/work:bg-panel">
        {!id && projects.length > 1 ? (
          <Select aria-label="메모를 둘 프로젝트" className="min-w-0 max-w-[180px]" value={editor.home} onChange={(e) => editor.moveTo(e.target.value)}>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Select>
        ) : (
          <span title={at?.name} className="min-w-0 truncate text-[12.5px] text-dim">
            {at?.name}
          </span>
        )}
        <span className="flex-1" />
        {note && !gone && (
          <>
            <Button
              variant="ghost"
              size="24"
              className={cn("touch-hit", APART)}
              aria-label="이 메모로 세션 시작"
              title="이 메모로 세션 시작"
              onClick={() => startFrom(project, "", promptOfNote(title, body, Boolean(note.pinned) && !draft))}
            >
              <MessageSquarePlus size={15} aria-hidden />
              <span className="max-md:hidden">세션 시작</span>
            </Button>
            <IconButton aria-label="고정" aria-pressed={Boolean(note.pinned)} title={note.pinned ? "고정 풀기" : "고정: 새 세션의 첫 메시지에 붙여 보내고, 대화를 압축한 뒤 다시 보냅니다"} className={APART} onClick={() => void editor.pin(!note.pinned)} active={note.pinned}>
              <Pin size={15} className={note.pinned ? "text-accent" : undefined} />
            </IconButton>
            <IconButton aria-label="메모 삭제" title="삭제" className={APART} onClick={() => useUI.getState().setWorkDialog({ kind: "remove-note", note: { project, id, title: note.title } })}>
              <Trash2 size={15} />
            </IconButton>
          </>
        )}
        <Button variant="primary" disabled={!draft || !readable || saving || clash.length > 0} title={shortcutLabel("S")} onClick={save}>
          {saving ? "저장 중…" : gone && draft ? "새 메모로 저장" : "저장"}
        </Button>
        <IconButton aria-label="닫기" className={APART} onClick={onClose}>
          <X size={16} />
        </IconButton>
      </header>
      <div className="flex-1 px-4 py-4 space-y-4">{main}</div>
    </div>
  );
}

/** Who made the note, who wrote on it last, and what that lets agents do. */
function Writers({ note }: { note: NonNullable<ReturnType<typeof useNoteEditor>["note"]> }) {
  const last = lastWriting(note);
  const who = (actor: string) => (actor === "user" ? "나" : "에이전트");
  return (
    <p className="text-[12px] text-dim">
      <span className="whitespace-nowrap">
        {who(note.author)} <Ago at={note.created} /> 작성
      </span>
      {last?.kind === "edited" && (
        <span className="whitespace-nowrap">
          , {who(last.actor)} <Ago at={last.at} /> 수정
        </span>
      )}
      {note.pinned ? (
        <span>. 고정한 메모는 에이전트가 바꾸지 못합니다. 새 세션의 첫 메시지와 대화 압축 뒤에 함께 보냅니다.</span>
      ) : (
        note.editor === "user" && <span>. 에이전트는 이 메모에 덧붙일 수만 있습니다.</span>
      )}
    </p>
  );
}

function Mode({ on, onClick, children }: { on: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={on}
      onClick={onClick}
      className={cn("touch-hit h-7 px-2.5 rounded-md text-[12.5px] cursor-pointer transition-colors", on ? "bg-panel3 text-text font-medium" : "text-dim hover:text-text hover:bg-panel2")}
    >
      {children}
    </button>
  );
}

/** That there is text that is not saved, and the way to throw it away and back. */
function Unsaved({ editor, cameBack }: { editor: ReturnType<typeof useNoteEditor>; cameBack: boolean }) {
  if (!editor.draft && !editor.thrown) return null;
  return (
    <p role="status" className="ml-auto flex items-center gap-1 min-w-0 text-[12px] text-dim">
      <span className="truncate">{editor.draft ? (cameBack ? "지난번에 저장하지 않은 글입니다" : "저장하지 않음") : "글을 버렸습니다"}</span>
      <Button variant="ghost" size="xs" className="touch-hit shrink-0" onClick={editor.draft ? editor.throwAway : editor.takeBack}>
        {editor.draft ? "버리기" : "되돌리기"}
      </Button>
    </p>
  );
}

function Notice({ tone = "warning", action, children }: { tone?: "warning" | "danger"; action?: ReactNode; children: ReactNode }) {
  return (
    <div role="alert" className={cn("flex items-center gap-3 rounded-lg border px-3 py-2 text-[12.5px] break-words", tone === "danger" ? "border-danger/40 bg-danger/8 text-danger" : "border-warning/40 bg-warning/8 text-text")}>
      <span className="flex-1 min-w-0">{children}</span>
      {action}
    </div>
  );
}
