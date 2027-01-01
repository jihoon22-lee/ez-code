// The foot of the review: how to begin, or all comments to be sent.
import { useState, type ReactNode } from "react";
import { Send } from "lucide-react";
import type { ReviewComment } from "../../../lib/review-comments";
import { saveOpenComment, useOpenComment, useOpenText } from "../../../store/review-comments";
import { Button } from "../../../ui/primitives";
import { SendReview } from "./SendReview";

export interface SendBarProps {
  workspace: string;
  session?: string;
  comments: readonly ReviewComment[];
  hint: string;
  onSent: () => void;
  children: ReactNode;
}

export function SendBar({ workspace, session, comments, hint, onSent, children }: SendBarProps) {
  const [sending, setSending] = useState(false);
  // What is typed in the open box goes too.
  const open = useOpenComment(workspace);
  const typed = useOpenText(workspace).trim() !== "" && !open?.id;
  const count = comments.length + (typed ? 1 : 0);
  if (count === 0 && !hint && !children) return null;
  return (
    <div className="flex min-h-12 shrink-0 items-center gap-2 border-t border-border bg-panel px-3 py-2 text-[12.5px] md:px-4">
      <span className="min-w-0 flex-1 text-dim">{count === 0 && hint}</span>
      {children}
      {count > 0 && (
        <Button
          variant="primary"
          className="touch-hit"
          onClick={() => {
            saveOpenComment(workspace);
            setSending(true);
          }}
        >
          <Send size={13} /> 코멘트 {count}개 보내기
        </Button>
      )}
      {sending && comments.length > 0 && <SendReview workspace={workspace} session={session} comments={comments} onClose={() => setSending(false)} onSent={onSent} />}
    </div>
  );
}
