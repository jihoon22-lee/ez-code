// The box a comment is written in, in place. What is typed is kept as a draft
// until it is saved or cancelled.
import { useEffect, useRef } from "react";
import { linesLabel } from "../../../lib/review-comments";
import { isImeEnter, shortcutLabel } from "../../../lib/shortcuts";
import { cn } from "../../../lib/utils";
import { closeComment, saveOpenComment, typeComment, useOpenText, type OpenComment } from "../../../store/review-comments";
import { Button } from "../../../ui/primitives";
import { GrowingText, sends } from "../../work/GrowingText";
import { LostLines } from "./CommentCard";
import { useReview } from "./review-context";

export interface CommentBoxProps {
  open: OpenComment;
  lost?: string;
  /** The next line number that is pressed ends the range. Without `onPicking` there is no range to pick. */
  picking?: boolean;
  onPicking?: (picking: boolean) => void;
  /** Saved or cancelled: where the box was can have the focus again. */
  onDone: () => void;
}

export function CommentBox({ open, lost, picking = false, onPicking, onDone }: CommentBoxProps) {
  const { workspace } = useReview();
  const text = useOpenText(workspace);
  const box = useRef<HTMLDivElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const { path, at } = open;
  // Also when it moves to other lines, which may be drawn elsewhere.
  useEffect(() => {
    field.current?.focus({ preventScroll: true });
    box.current?.scrollIntoView({ block: "nearest" });
  }, [path, at]);

  const label = at ? linesLabel(at) : "파일 전체";
  const save = () => {
    if (!text.trim()) return;
    saveOpenComment(workspace);
    onDone();
  };
  const cancel = () => {
    closeComment(workspace);
    onDone();
  };
  return (
    <div
      ref={box}
      data-comment-box
      className="space-y-2 rounded-md border border-accent/60 bg-panel px-3 py-2 font-sans text-[13px]"
      onKeyDown={(e) => {
        if (e.key !== "Escape" || isImeEnter(e)) return;
        // What was typed stays: only an empty box goes.
        if (picking) onPicking?.(false);
        else if (text.trim()) onDone();
        else cancel();
      }}
    >
      <p className="text-[12px] text-dim">
        {label}
        {lost && <span className="text-warning"> {lost}</span>}
      </p>
      {at && lost && <LostLines lines={at.lines} />}
      <GrowingText
        ref={field}
        rows={2}
        value={text}
        aria-label={`${label}에 코멘트`}
        placeholder="고칠 점이나 물을 것을 적어 주세요"
        onChange={(e) => typeComment(workspace, e.target.value)}
        onKeyDown={(e) => {
          if (!sends(e)) return;
          e.preventDefault();
          save();
        }}
        className="min-h-14 border-border bg-bg px-2.5 py-1.5 leading-relaxed focus:border-accent"
      />
      <div className="flex flex-wrap items-center gap-2">
        {onPicking && (
          <Button size="xs" aria-pressed={picking} title="여러 줄에 걸친 코멘트" className={cn("touch-hit", picking && "border-accent text-accent")} onClick={() => onPicking(!picking)}>
            범위
          </Button>
        )}
        {picking && (
          <span role="status" className="text-[12px] text-accent">
            끝 줄의 번호를 누르세요
          </span>
        )}
        <Button size="xs" variant="ghost" className="touch-hit ml-auto" onClick={cancel}>
          취소
        </Button>
        <Button size="xs" variant="primary" className="touch-hit" disabled={!text.trim()} title={shortcutLabel("Enter")} onClick={save}>
          코멘트 저장
        </Button>
      </div>
    </div>
  );
}
