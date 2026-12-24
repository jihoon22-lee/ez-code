// One hunk: its lines on one or two sides, with what may be done with it. The
// comments stand below the line they end at.
import { Fragment, memo, useMemo, type CSSProperties, type ReactNode } from "react";
import { Check, Minus, RotateCcw } from "lucide-react";
import type { DiffSide, LineSpot, Placed, ReviewComment } from "../../../lib/review-comments";
import { buildSplitRows, type DiffHunk, type DiffLine } from "../../../lib/turn-grouping";
import { cn } from "../../../lib/utils";
import type { OpenComment } from "../../../store/review-comments";
import { Button } from "../../../ui/primitives";
import { CommentBox } from "./CommentBox";
import { CommentCard } from "./CommentCard";
import { MORE } from "./folding";
import { HUNK_ACTIONS, type HunkAction } from "./hunk-actions";

type Side = LineSpot["side"];
type Range = Pick<Placed, "first" | "last">;

export interface HunkViewProps {
  hunk: DiffHunk;
  side: DiffSide;
  split: boolean;
  /** How many lines are drawn. */
  shown: number;
  onMore: (hunk: number) => void;
  notes: readonly { comment: ReviewComment; placed: Placed }[];
  /** The box that is open here. */
  box?: { open: OpenComment; placed: Placed };
  picking: boolean;
  onPicking: (picking: boolean) => void;
  onBoxDone: () => void;
  /** The lines under the pointer while a range is dragged. */
  dragged?: Range;
  busy: boolean;
  onAction?: (hunk: DiffHunk, action: HunkAction) => void;
}

export const HunkView = memo(function HunkView({ hunk, side, split, shown, onMore, notes, box, picking, onPicking, onBoxDone, dragged, busy, onAction }: HunkViewProps) {
  const lines = useMemo(() => hunk.lines.slice(0, shown), [hunk, shown]);
  const active = dragged ?? box?.placed;
  const look = { picked: (i: number) => within(active, i), noted: (i: number) => notes.some((n) => within(n.placed, i)) };
  const below = (...ends: (number | undefined)[]) => {
    const here = notes.filter((n) => n.comment.id !== box?.open.id && ends.includes(n.placed.last));
    const boxHere = box && ends.includes(box.placed.last);
    if (!here.length && !boxHere) return null;
    return (
      <div className="max-w-3xl space-y-2 px-2 py-2 @xl/diff:pl-12">
        {here.map(({ comment }) => (
          <CommentCard key={comment.id} comment={comment} />
        ))}
        {boxHere && <CommentBox open={box.open} picking={picking} onPicking={onPicking} onDone={onBoxDone} />}
      </div>
    );
  };
  const rest = hunk.lines.length - lines.length;
  return (
    <section data-hunk={hunk.index} className="overflow-hidden rounded-lg border border-border bg-bg" style={{ "--num": `${digits(hunk) + 1.5}ch` } as CSSProperties}>
      <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 border-b border-border bg-panel px-3 py-1.5 font-mono text-[12px] text-dim">
        <span className="min-w-0 truncate">{hunk.header}</span>
        {onAction && <HunkButtons side={side} busy={busy} onAction={(action) => onAction(hunk, action)} />}
      </div>
      <div className="font-mono text-[12px] leading-[1.6] [tab-size:4] pointer-coarse:leading-6">
        {split ? <SplitLines lines={lines} look={look} below={below} /> : <UnifiedLines lines={lines} look={look} below={below} />}
      </div>
      {rest > 0 && (
        <button type="button" onClick={() => onMore(hunk.index)} className="w-full cursor-pointer border-t border-border bg-panel px-3 py-1.5 text-[12px] text-accent hover:bg-panel2 pointer-coarse:min-h-11">
          {rest > MORE ? `${MORE.toLocaleString()}줄 더 보기 (남은 ${rest.toLocaleString()}줄)` : `${rest.toLocaleString()}줄 ${shown ? "더 보기" : "펼치기"}`}
        </button>
      )}
    </section>
  );
});

const within = (range: Range | undefined, i: number) => range !== undefined && i >= range.first && i <= range.last;

/** The longest line number, so that the code of every line begins at one place. */
function digits(hunk: DiffHunk): number {
  const last = hunk.lines.reduce((max, l) => Math.max(max, l.oldNum ?? 0, l.newNum ?? 0), 0);
  return Math.max(3, String(last).length);
}

function HunkButtons({ side, busy, onAction }: { side: DiffSide; busy: boolean; onAction: (action: HunkAction) => void }) {
  const button = (action: HunkAction, icon: ReactNode, label: string, className?: string) =>
    HUNK_ACTIONS[side].includes(action) && (
      <Button size="xs" variant="ghost" disabled={busy} className={cn("touch-hit font-sans", className)} onClick={() => onAction(action)}>
        {icon} {label}
      </Button>
    );
  return (
    <div className="flex shrink-0 items-center gap-1">
      {button("stage", <Check size={11} />, "Hunk 스테이지")}
      {button("discard", <RotateCcw size={11} />, "되돌리기", "text-danger hover:text-danger")}
      {button("unstage", <Minus size={11} />, "Hunk 해제")}
    </div>
  );
}

interface Look {
  picked: (line: number) => boolean;
  noted: (line: number) => boolean;
}

interface LinesProps {
  lines: readonly DiffLine[];
  look: Look;
  below: (...ends: (number | undefined)[]) => ReactNode;
}

const TONE: Record<DiffLine["kind"], string | undefined> = { add: "bg-success/12", del: "bg-danger/12", context: undefined, meta: undefined };
const SIGN: Record<DiffLine["kind"], ReactNode> = { add: <span className="text-success">+</span>, del: <span className="text-danger">-</span>, context: " ", meta: " " };
const CODE = "min-w-0 flex-1 whitespace-pre-wrap wrap-anywhere pr-2 text-text";

const tone = (look: Look, line: DiffLine, i: number) => (look.picked(i) ? "bg-accent/20" : TONE[line.kind]);

/** Where a comment on a line begins. The rows say which line it is: one listener serves them all (use-line-picking). */
function LineNumber({ line, side, noted, children }: { line: DiffLine; side: Side; noted: boolean; children: ReactNode }) {
  const number = side === "old" ? line.oldNum : line.newNum;
  return (
    <button
      type="button"
      data-pick
      tabIndex={-1}
      aria-label={`${side === "old" ? "이전 " : ""}${number}행에 코멘트`}
      className={cn("flex shrink-0 cursor-pointer select-none items-start justify-end pr-1.5 tabular-nums hover:bg-accent/25 hover:text-text -outline-offset-2", noted ? "font-semibold text-accent" : "text-faint")}
    >
      {children}
    </button>
  );
}

function MetaLine() {
  return <p className="px-3 text-[12px] text-faint">파일 끝에 줄바꿈이 없습니다</p>;
}

function UnifiedLines({ lines, look, below }: LinesProps) {
  return lines.map((line, i) => {
    if (line.kind === "meta") return <MetaLine key={i} />;
    const side = line.kind === "del" ? "old" : "new";
    return (
      <Fragment key={i}>
        <div data-line={i} data-side={side} className={cn("flex", tone(look, line, i))}>
          <LineNumber line={line} side={side} noted={look.noted(i)}>
            {/* Where it is narrow, one number does: a deleted line has its old one. */}
            <span className="hidden w-[var(--num)] text-right @xl/diff:block">{line.oldNum}</span>
            <span className="w-[var(--num)] text-right">
              {line.newNum}
              <span className="@xl/diff:hidden">{line.newNum === null && line.oldNum}</span>
            </span>
          </LineNumber>
          <span className="w-4 shrink-0 select-none text-center">{SIGN[line.kind]}</span>
          <span className={CODE}>{line.text}</span>
        </div>
        {below(i)}
      </Fragment>
    );
  });
}

function SplitLines({ lines, look, below }: LinesProps) {
  const rows = useMemo(() => {
    const at = new Map(lines.map((line, i) => [line, i]));
    return buildSplitRows([...lines]).map(({ left, right }) => ({ left: left ? at.get(left) : undefined, right: right ? at.get(right) : undefined }));
  }, [lines]);
  const half = (i: number | undefined, side: Side) => {
    const line = i === undefined ? undefined : lines[i];
    if (!line) return <div className="flex-1 bg-panel/50" />;
    return (
      <div data-line={i} data-side={side} className={cn("flex min-w-0 flex-1", tone(look, line, i!))}>
        <LineNumber line={line} side={side} noted={look.noted(i!)}>
          <span className="w-[var(--num)] text-right">{side === "old" ? line.oldNum : line.newNum}</span>
        </LineNumber>
        <span className="w-4 shrink-0 select-none text-center">{SIGN[line.kind]}</span>
        <span className={CODE}>{line.text}</span>
      </div>
    );
  };
  return rows.map(({ left, right }, n) => {
    if (left !== undefined && lines[left].kind === "meta") return <MetaLine key={n} />;
    return (
      <Fragment key={n}>
        <div className="flex divide-x divide-border">
          {half(left, "old")}
          {half(right, "new")}
        </div>
        {below(left, right)}
      </Fragment>
    );
  });
}
