// The diff of one file with the comments on it.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Loader2, MessageSquarePlus } from "lucide-react";
import { api } from "../../../lib/api";
import { placeOf, type DiffSide, type LineSpot, type Placed, type ReviewComment } from "../../../lib/review-comments";
import { parseUnifiedDiffHunks, type DiffHunk } from "../../../lib/turn-grouping";
import { cn } from "../../../lib/utils";
import { moveOpenComment, openComment, renumberComments, useOpenComment } from "../../../store/review-comments";
import { refusalText } from "../../../store/work-actions";
import { ConfirmDialog } from "../../../ui/confirm-dialog";
import { Button } from "../../../ui/primitives";
import { CommentBox } from "./CommentBox";
import { CommentCard } from "./CommentCard";
import { linesAtFirst, MORE } from "./folding";
import { HunkView } from "./HunkView";
import type { HunkAction } from "./hunk-actions";
import { useReview } from "./review-context";
import { focusLine, useLinePicking } from "./use-line-picking";
import { useRead } from "./use-read";
import type { Staging } from "./use-staging";

/** GET /api/workspaces/{id}/diff */
interface FileDiffAnswer {
  path: string;
  side: DiffSide;
  diff: string;
  binary?: boolean;
  /** Not all of it, or none for a file that is too large. */
  truncated?: boolean;
}

export interface FileDiffProps {
  path: string;
  side: DiffSide;
  /** The commit it is compared with on the side "base". */
  base: string;
  /** Changes when the files may have. */
  revision: unknown;
  split: boolean;
  comments: readonly ReviewComment[];
  staging: Staging;
}

export function FileDiff({ path, side, base, revision, split, comments, staging }: FileDiffProps) {
  const { workspace } = useReview();
  const query = new URLSearchParams({ path, side, ...(side === "base" ? { base } : {}) }).toString();
  const { data, error, loading, again } = useRead(`${workspace}?${query}`, revision, async (signal) => {
    const diff = await api<FileDiffAnswer>(`/api/workspaces/${encodeURIComponent(workspace)}/diff?${query}`, { signal });
    // What is staged or thrown away is taken from this answer.
    if (diff.path !== path || diff.side !== side) throw new Error("another file");
    return diff;
  });
  const parsed = useMemo(() => parseUnifiedDiffHunks(data?.diff ?? ""), [data?.diff]);
  return (
    <div className="space-y-3 p-2 @xl/diff:p-3">
      <div className="flex items-center gap-2 text-[12.5px]">
        <h3 className="min-w-0 flex-1 break-all font-mono font-semibold text-text">{path}</h3>
        {data && (
          <span className="shrink-0 font-mono text-[12px] tabular-nums">
            <span className="text-success">+{parsed.added}</span> <span className="text-danger">−{parsed.deleted}</span>
          </span>
        )}
        <Button size="xs" className="touch-hit" title="파일 전체에 대한 코멘트" onClick={() => openComment(workspace, { path, from: side })}>
          <MessageSquarePlus size={12} /> <span className="hidden @md/diff:inline">파일에 코멘트</span>
          <span className="sr-only @md/diff:hidden">파일에 코멘트</span>
        </Button>
      </div>
      {error !== undefined && (
        <div role="alert" className="flex flex-wrap items-center gap-2 text-[12.5px] text-danger">
          <span className="min-w-0">{data ? "새로 읽지 못했습니다. 아래 내용은 이전 상태일 수 있습니다." : `Diff를 읽지 못했습니다. ${refusalText(error)}`}</span>
          <Button size="xs" className="touch-hit" disabled={loading} onClick={again}>
            다시 시도
          </Button>
        </div>
      )}
      {!data && loading && (
        <p role="status" className="flex items-center justify-center gap-2 py-12 text-[12.5px] text-dim">
          <Loader2 size={15} className="animate-spin" /> Diff를 불러오는 중…
        </p>
      )}
      <Commented path={path} side={side} split={split} hunks={parsed.hunks} diff={data} comments={comments} staging={staging} />
      {data && <Nothing diff={data} hunks={parsed.hunks.length} />}
    </div>
  );
}

function Nothing({ diff, hunks }: { diff: FileDiffAnswer; hunks: number }) {
  const said = diff.binary
    ? "바이너리 파일은 텍스트 Diff를 표시할 수 없습니다."
    : diff.truncated
      ? hunks
        ? "변경이 많아 앞부분만 표시합니다."
        : "파일이 커서 Diff를 표시할 수 없습니다."
      : hunks
        ? ""
        : "표시할 텍스트 변경이 없습니다.";
  return said ? <p className={cn("text-center text-[12.5px] text-dim", !hunks && "py-10")}>{said}</p> : null;
}

/** Where the comments on a file are in this diff. Until there is a diff nobody knows. */
function usePlaces(comments: readonly ReviewComment[], hunks: readonly DiffHunk[], known: boolean) {
  return useMemo(() => {
    const placed: { comment: ReviewComment; placed: Placed }[] = [];
    const above: ReviewComment[] = [];
    for (const comment of known ? comments : []) {
      const place = comment.at && placeOf(hunks, comment.at);
      if (place) placed.push({ comment, placed: place });
      else above.push(comment);
    }
    return { placed, above };
  }, [comments, hunks, known]);
}

function Commented({ path, side, split, hunks, diff, comments, staging }: Pick<FileDiffProps, "path" | "side" | "split" | "comments" | "staging"> & { hunks: DiffHunk[]; diff?: FileDiffAnswer }) {
  const { workspace } = useReview();
  const { placed, above } = usePlaces(comments, hunks, diff !== undefined);
  const typed = useOpenComment(workspace);
  const open = typed?.path === path ? typed : null;
  const openPlace = useMemo(() => (open?.at ? placeOf(hunks, open.at) : null), [open, hunks]);

  // The number of a line in the file as it is now is what the message names.
  useEffect(() => {
    if (side === "staged") return;
    const moved = new Map(placed.flatMap(({ comment: { id, at }, placed: { start, end } }) => (at?.side === "new" && at.start !== start ? [[id, { start, end }]] : [])));
    if (moved.size) renumberComments(workspace, moved);
  }, [placed, side, workspace]);

  const box = useRef<HTMLDivElement>(null);
  const [picking, setPicking] = useState(false);
  // Another box, or none: that range is not asked for any more.
  const isOpen = openPlace !== null;
  useEffect(() => setPicking(false), [isOpen]);
  const pick = (at: LineSpot, extend: boolean) => {
    setPicking(false);
    if (extend && open) moveOpenComment(workspace, { ...open, from: side, at });
    else openComment(workspace, { path, from: side, at });
  };
  const { dragged, handlers } = useLinePicking({ box, hunks, picking, onPick: pick, open: useMemo(() => (openPlace && open?.at ? { ...openPlace, side: open.at.side } : null), [openPlace, open]) });

  const done = useCallback(() => openPlace && focusLine(box.current, openPlace.hunk, openPlace.last), [openPlace]);

  const [more, setMore] = useState<Readonly<Record<number, number>>>({});
  const first = useMemo(() => linesAtFirst(hunks), [hunks]);
  // The same lists until something changes: a hunk is drawn again only for its own comments.
  const notesOf = useMemo(() => hunks.map((_, i) => placed.filter((n) => n.placed.hunk === i)), [hunks, placed]);
  const openHere = useMemo(() => (open && openPlace ? { open, placed: openPlace } : undefined), [open, openPlace]);
  // A comment is never in the part that is folded.
  const shown = (i: number) => Math.max(first[i] + (more[i] ?? 0), ...notesOf[i].map((n) => n.placed.last + 4), openPlace?.hunk === i ? openPlace.last + 4 : 0);
  const onMore = useCallback((i: number) => setMore((m) => ({ ...m, [i]: (m[i] ?? 0) + MORE })), []);

  const { busy, applyHunk } = staging;
  const [discard, setDiscard] = useState<{ hunk: DiffHunk; open: boolean } | null>(null);
  const onAction = useCallback(
    (hunk: DiffHunk, action: HunkAction) => (action === "discard" ? setDiscard({ hunk, open: true }) : void applyHunk(hunk, action, side, hunks)),
    [applyHunk, side, hunks],
  );
  // Half a hunk is no patch.
  const actionable = side !== "base" && !diff?.truncated;

  const lost = (comment: { at?: LineSpot; from: DiffSide }) =>
    !comment.at ? undefined : diff?.truncated ? "표시하지 않은 부분의 줄입니다" : comment.from === side ? "줄이 바뀌었습니다" : "이 비교에는 없는 줄입니다";
  const boxAbove = open && diff && !openPlace;
  return (
    <>
      {(above.some((c) => c.id !== open?.id) || boxAbove) && (
        <div className="max-w-3xl space-y-2">
          {above
            .filter((c) => c.id !== open?.id)
            .map((comment) => (
              <CommentCard key={comment.id} comment={comment} lost={lost(comment)} />
            ))}
          {boxAbove && <CommentBox open={open} lost={lost(open)} onDone={() => undefined} />}
        </div>
      )}
      <div ref={box} data-split={split || undefined} className="space-y-3" {...handlers}>
        {hunks.map((hunk, i) => (
          <HunkView
            key={hunk.index}
            hunk={hunk}
            side={side}
            split={split}
            shown={shown(i)}
            onMore={onMore}
            notes={notesOf[i]}
            box={openPlace?.hunk === i ? openHere : undefined}
            picking={picking && openPlace?.hunk === i}
            onPicking={setPicking}
            onBoxDone={done}
            dragged={dragged?.hunk === i ? dragged : undefined}
            busy={busy}
            onAction={actionable ? onAction : undefined}
          />
        ))}
      </div>
      <ConfirmDialog
        open={discard?.open ?? false}
        onOpenChange={(next) => setDiscard((d) => d && { ...d, open: next })}
        title="Hunk 변경 되돌리기"
        description={discard ? `${path}의 ${discard.hunk.header} 구간에서 스테이징되지 않은 변경(+${discard.hunk.added} −${discard.hunk.deleted})을 버립니다. 이 작업은 취소할 수 없습니다.` : ""}
        confirmLabel="되돌리기"
        danger
        onConfirm={async () => {
          if (discard) await applyHunk(discard.hunk, "discard", side, hunks);
        }}
      />
    </>
  );
}
