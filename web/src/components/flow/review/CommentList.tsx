// Every comment that was not sent, with its file and line. One leads there.
import { linesLabel, type ReviewComment } from "../../../lib/review-comments";

export function CommentList({ comments, onGo }: { comments: readonly ReviewComment[]; onGo: (comment: ReviewComment) => void }) {
  if (!comments.length) return <p className="px-2 py-6 text-center text-[12.5px] text-dim">아직 코멘트가 없습니다. 줄 번호를 눌러 남기세요.</p>;
  return (
    <ul className="space-y-0.5">
      {comments.map((comment) => (
        <li key={comment.id}>
          <button type="button" onClick={() => onGo(comment)} className="w-full cursor-pointer rounded-md px-2 py-1.5 text-left text-[12px] hover:bg-panel2 -outline-offset-2">
            <span className="flex items-baseline gap-1.5">
              <span className="truncate font-mono text-dim">{comment.path.slice(comment.path.lastIndexOf("/") + 1)}</span>
              <span className="shrink-0 text-faint">{comment.at ? linesLabel(comment.at) : "파일 전체"}</span>
            </span>
            <span className="line-clamp-2 break-words text-[12.5px] text-text">{comment.text}</span>
          </button>
        </li>
      ))}
    </ul>
  );
}
