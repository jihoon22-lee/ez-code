// A comment that was kept, below its line or at the top of its file.
import { useEffect, useRef } from "react";
import { Pencil, Trash2 } from "lucide-react";
import { linesLabel, type ReviewComment } from "../../../lib/review-comments";
import { dropComments, keepComment, openComment } from "../../../store/review-comments";
import { toast } from "../../../store/toast-store";
import { IconButton } from "../../../ui/primitives";
import { useReview } from "./review-context";

/** `lost`: why the lines are not shown where the comment is; what they were stands in their place. */
export function CommentCard({ comment, lost }: { comment: ReviewComment; lost?: string }) {
  const { workspace, goal, reached } = useReview();
  const card = useRef<HTMLElement>(null);
  const { id, path, from, at, text } = comment;
  useEffect(() => {
    if (goal !== id) return;
    card.current?.scrollIntoView({ block: "center" });
    card.current?.focus({ preventScroll: true });
    reached();
  }, [goal, id, reached]);

  const label = at ? linesLabel(at) : "파일 전체";
  function remove() {
    dropComments(workspace, [id]);
    toast("코멘트를 지웠습니다", "info", undefined, { label: "되돌리기", run: () => keepComment(workspace, comment) });
  }
  return (
    <article ref={card} tabIndex={-1} data-comment={id} aria-label={`${label} 코멘트`} className="rounded-md border border-border2 bg-panel px-3 py-2 font-sans text-13">
      <div className="flex items-center gap-1 max-md:gap-6 pointer-coarse:gap-6">
        <span className="min-w-0 flex-1 text-12 text-dim">
          {label}
          {lost && <span className="text-warning"> {lost}</span>}
        </span>
        <IconButton aria-label="코멘트 편집" title="편집" size="24" onClick={() => openComment(workspace, { id, path, from, at }, text)}>
          <Pencil size={13} />
        </IconButton>
        <IconButton aria-label="코멘트 삭제" title="삭제" size="24" danger onClick={remove}>
          <Trash2 size={13} />
        </IconButton>
      </div>
      {at && lost && <LostLines lines={at.lines} />}
      <p className="whitespace-pre-wrap break-words leading-relaxed text-text">{text}</p>
    </article>
  );
}

const SHOWN = 4;

/** What the lines of a comment were. */
export function LostLines({ lines }: { lines: readonly string[] }) {
  return (
    <pre className="my-1 overflow-x-auto rounded bg-bg px-2 py-1 text-12 text-dim [tab-size:4]">
      {lines.slice(0, SHOWN).join("\n")}
      {lines.length > SHOWN && `\n… ${lines.length - SHOWN}줄 더`}
    </pre>
  );
}
