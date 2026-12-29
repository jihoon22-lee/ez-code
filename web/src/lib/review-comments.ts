// Comments on the lines of a diff: which lines one is about, where those
// lines are in a newer diff, and the message that takes the comments to a
// session.
import { byteLength, QUEUE_BYTES } from "./prompt-limits";
import type { DiffHunk, DiffLine } from "./turn-grouping";

/** What a file is compared with: the commit the work began at, the index, or (what is staged) HEAD. */
export type DiffSide = "base" | "unstaged" | "staged";

/** The lines a comment is about, as they were when it was written. */
export interface LineSpot {
  /** The file as it is, or as it was before (deleted lines). */
  side: "new" | "old";
  start: number;
  end: number;
  lines: readonly string[];
  /** What stood around them, to tell them from the same words elsewhere. */
  before: readonly string[];
  after: readonly string[];
}

export interface ReviewComment {
  id: string;
  path: string;
  /** The comparison it was written in. */
  from: DiffSide;
  /** Without it the comment is about the whole file. */
  at?: LineSpot;
  text: string;
}

const AROUND = 5;

const numberOn = (line: DiffLine, side: LineSpot["side"]) => (side === "new" ? line.newNum : line.oldNum);

interface SideLine {
  text: string;
  number: number;
  /** Its place in the hunk. */
  index: number;
}

function linesOf(lines: readonly DiffLine[], side: LineSpot["side"]): SideLine[] {
  return lines.flatMap((line, index) => {
    const number = numberOn(line, side);
    return number === null ? [] : [{ text: line.text, number, index }];
  });
}

/**
 * The lines from one place of a hunk to another. They are on one side: on
 * `prefer` when both ends are there. `null` when the ends have no side in
 * common (a deleted line and an added one).
 */
export function spotOf(lines: readonly DiffLine[], one: number, other: number, prefer: LineSpot["side"] = "new"): LineSpot | null {
  const first = Math.min(one, other);
  const last = Math.max(one, other);
  const on = (side: LineSpot["side"]) => [first, last].every((i) => lines[i] && numberOn(lines[i], side) !== null);
  // Lines that did not change are those of the file as it is, whichever column was pressed.
  const same = lines.slice(first, last + 1).every((line) => line.kind === "context");
  const side = same || !on(prefer) ? (on("new") ? "new" : "old") : prefer;
  if (!on(side)) return null;
  const all = linesOf(lines, side);
  const start = all.findIndex((l) => l.index === first);
  const end = all.findIndex((l) => l.index === last);
  const texts = (from: number, to: number) => all.slice(Math.max(0, from), to).map((l) => l.text);
  return {
    side,
    start: all[start].number,
    end: all[end].number,
    lines: texts(start, end + 1),
    before: texts(start - AROUND, start),
    after: texts(end + 1, end + 1 + AROUND),
  };
}

/** Where the lines of a comment are now. */
export interface Placed {
  hunk: number;
  /** Places in the hunk's lines; the comment shows below `last`. */
  first: number;
  last: number;
  start: number;
  end: number;
}

/** A line that says something: a bracket or an empty line is found everywhere. */
const says = (line: string) => /[\p{L}\p{N}]/u.test(line);
const saying = (lines: readonly string[]) => lines.filter(says).length;

/** How many lines that say something agree, walking away from the comment. `whole`: none disagreed. */
function agreeing(kept: readonly string[], now: readonly SideLine[]): { count: number; whole: boolean } {
  let count = 0;
  for (let i = 0; i < Math.min(kept.length, now.length); i += 1) {
    if (kept[i] !== now[i].text) return { count, whole: false };
    if (says(kept[i])) count += 1;
  }
  return { count, whole: true };
}

/**
 * Finds the lines of a comment in a diff that may have changed since. They
 * are the same lines when the text is the same and either nothing around them
 * disagrees at the old number, or enough around them agrees and no other
 * place is as good. Otherwise `null`: a comment that says its lines changed
 * is right, one on a wrong line is not.
 */
export function placeOf(hunks: readonly DiffHunk[], spot: LineSpot): Placed | null {
  const own = saying(spot.lines);
  const known = Math.max(0, own - 1) + saying(spot.before) + saying(spot.after);
  const needed = Math.max(own ? 0 : 1, Math.min(2, known));
  let best: Placed | null = null;
  let bestScore = -1;
  let tied = false;
  for (const hunk of hunks) {
    const all = linesOf(hunk.lines, spot.side);
    for (let i = 0; i + spot.lines.length <= all.length; i += 1) {
      if (!spot.lines.every((text, n) => all[i + n].text === text)) continue;
      const end = i + spot.lines.length - 1;
      const before = agreeing([...spot.before].reverse(), all.slice(Math.max(0, i - AROUND), i).reverse());
      const after = agreeing(spot.after, all.slice(end + 1, end + 1 + AROUND));
      const placed = { hunk: hunk.index, first: all[i].index, last: all[end].index, start: all[i].number, end: all[end].number };
      if (all[i].number === spot.start && before.whole && after.whole) return placed;
      const score = Math.max(0, own - 1) + before.count + after.count;
      if (score < needed || score < bestScore) continue;
      tied = score === bestScore;
      best = placed;
      bestScore = score;
    }
  }
  return tied ? null : best;
}

/** "12행", "12~14행", "이전 8행" for lines that are gone. */
export function linesLabel(spot: Pick<LineSpot, "side" | "start" | "end">): string {
  return `${spot.side === "old" ? "이전 " : ""}${spot.start === spot.end ? spot.start : `${spot.start}~${spot.end}`}행`;
}

/** By file, the comments on the whole file first, then down the file. */
export function inOrder(comments: readonly ReviewComment[]): ReviewComment[] {
  return [...comments].sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : (a.at?.start ?? 0) - (b.at?.start ?? 0) || (a.at?.end ?? 0) - (b.at?.end ?? 0)));
}

// ---- the message ----

/** What a queued message may hold (queueTextLimit in internal/ade/prompt_queue.go). */
export const MESSAGE_BYTES = QUEUE_BYTES;
export { byteLength };

export const REVIEW_INTRO =
  "변경한 내용을 검토하고 코멘트를 남겼습니다. 하나씩 확인해 고쳐 주세요. 고치지 않는 편이 낫다면 이유를 알려 주세요. 줄 번호가 달라졌으면 인용한 코드로 위치를 찾아 주세요.";

const longestTicks = (text: string) => Math.max(0, ...(text.match(/`+/g) ?? []).map((run) => run.length));

/** Code in a fence that nothing in it can close. */
export function fenced(code: string): string {
  const fence = "`".repeat(Math.max(3, longestTicks(code) + 1));
  return `${fence}\n${code}\n${fence}`;
}

function named(path: string): string {
  const ticks = "`".repeat(longestTicks(path) + 1);
  const pad = path.startsWith("`") || path.endsWith("`") ? " " : "";
  return `${ticks}${pad}${path}${pad}${ticks}`;
}

const LINE_LENGTH = 300;
/** Half of a character that takes two is no text. */
const clipped = (line: string) => (line.length > LINE_LENGTH ? `${line.slice(0, LINE_LENGTH).replace(/[\ud800-\udbff]$/, "")}…` : line);

function part(comment: ReviewComment, number: number, quoted: number): string {
  const { at } = comment;
  const where = at ? `${linesLabel(at)}${at.side === "old" ? " (삭제한 줄)" : ""}` : "파일 전체";
  const out = [`${number}. ${named(comment.path)} ${where}`];
  if (at && quoted > 0) {
    out.push(fenced(at.lines.slice(0, quoted).map((line) => clipped(line.replace(/\r$/, ""))).join("\n")));
    if (at.lines.length > quoted) out.push(`(아래 ${at.lines.length - quoted}줄 생략)`);
  }
  return [...out, comment.text].join("\n");
}

/** One message with every comment. What would be too long quotes less code; the words of the user are never cut. */
export function reviewMessage(intro: string, comments: readonly ReviewComment[]): string {
  let message = "";
  for (const quoted of [8, 2, 0]) {
    message = [intro.trim(), ...inOrder(comments).map((c, i) => part(c, i + 1, quoted))].filter(Boolean).join("\n\n");
    if (byteLength(message) <= MESSAGE_BYTES) break;
  }
  return message;
}
