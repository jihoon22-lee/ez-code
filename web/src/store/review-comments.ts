// The comments of a review that were not sent yet, by Workspace. They are kept
// in this browser: closing the dialog, a reload or another session loses none.
// What is still being typed is kept with the other drafts of the tab.
import { useMemo } from "react";
import { create } from "zustand";
import { safeStorage, trySetItem } from "../lib/safe-storage";
import type { DiffSide, LineSpot, ReviewComment } from "../lib/review-comments";
import { newRequestID } from "../request-id";
import { toast } from "./toast-store";
import { keepWorkDraft, useWorkDraft, workDraft } from "./work-drafts";

const STORAGE_KEY = "ez-code-review-comments-v1";

type Kept = Readonly<Record<string, readonly ReviewComment[]>>;
type Raw<T> = { [K in keyof T]?: unknown } | null | undefined;

const texts = (raw: unknown): raw is string[] => Array.isArray(raw) && raw.every((t) => typeof t === "string");
const isSide = (raw: unknown): raw is DiffSide => raw === "base" || raw === "unstaged" || raw === "staged";
const isSpot = (raw: Raw<LineSpot>): raw is LineSpot =>
  (raw?.side === "new" || raw?.side === "old") && typeof raw.start === "number" && typeof raw.end === "number" && texts(raw.lines) && raw.lines.length > 0 && texts(raw.before) && texts(raw.after);
const isPlace = (raw: Raw<CommentPlace>): raw is CommentPlace => typeof raw?.path === "string" && isSide(raw.from) && (raw.at === undefined || isSpot(raw.at as Raw<LineSpot>));
const isComment = (raw: Raw<ReviewComment>): raw is ReviewComment => typeof raw?.id === "string" && typeof raw.text === "string" && isPlace(raw);

function stored(): Kept {
  try {
    const parsed: unknown = JSON.parse(safeStorage()?.getItem(STORAGE_KEY) ?? "{}");
    return Object.fromEntries(
      Object.entries((parsed ?? {}) as Record<string, unknown>).flatMap(([workspace, list]) => {
        const comments = Array.isArray(list) ? list.filter(isComment) : [];
        return comments.length ? [[workspace, comments]] : [];
      }),
    );
  } catch {
    return {};
  }
}

const useKept = create<{ comments: Kept }>(() => ({ comments: stored() }));

if (typeof window !== "undefined") {
  window.addEventListener("storage", (e) => (e.key === STORAGE_KEY || e.key === null) && useKept.setState({ comments: stored() }));
}

/** False after a write the browser refused: then only this page has the comments. */
let written = true;

/** Another tab may have the same Workspace open, so a change is made on what is stored now. */
function change(workspace: string, next: (comments: readonly ReviewComment[]) => readonly ReviewComment[]) {
  const { [workspace]: now = [], ...others } = written ? stored() : useKept.getState().comments;
  const list = next(now);
  const comments = list.length ? { ...others, [workspace]: list } : others;
  const before = written;
  written = trySetItem(safeStorage(), STORAGE_KEY, JSON.stringify(comments));
  if (before && !written) toast("코멘트를 이 브라우저에 저장하지 못했습니다", "error", "새로고침하면 사라집니다. 먼저 보내 주세요.");
  useKept.setState({ comments });
}

const NONE: readonly ReviewComment[] = [];

export const useReviewComments = (workspace: string): readonly ReviewComment[] => useKept((s) => s.comments[workspace] ?? NONE);
export const reviewComments = (workspace: string): readonly ReviewComment[] => useKept.getState().comments[workspace] ?? NONE;

/** Adds a comment, or puts it in the place of the one with its ID. */
export function keepComment(workspace: string, comment: ReviewComment) {
  change(workspace, (list) => (list.some((c) => c.id === comment.id) ? list.map((c) => (c.id === comment.id ? comment : c)) : [...list, comment]));
}

export function dropComments(workspace: string, ids: readonly string[]) {
  change(workspace, (list) => list.filter((c) => !ids.includes(c.id)));
}

/** The lines of these comments were found at other numbers: the message names those. */
export function renumberComments(workspace: string, moved: ReadonlyMap<string, { start: number; end: number }>) {
  change(workspace, (list) => list.map((c) => (c.at && moved.has(c.id) ? { ...c, at: { ...c.at, ...moved.get(c.id) } } : c)));
}

// ---- the one that is being typed ----

/** What a comment is about. */
export type CommentPlace = Pick<ReviewComment, "path" | "from" | "at">;

/** `id` when it is one that was kept already. */
export interface OpenComment extends CommentPlace {
  id?: string;
}

const openKey = (workspace: string) => `review:${workspace}`;

function placeIn(place: string | undefined): OpenComment | null {
  if (!place) return null;
  try {
    const parsed = JSON.parse(place) as OpenComment;
    return isPlace(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

/** What the open comment box is about; the same object while only its text changes. */
export function useOpenComment(workspace: string): OpenComment | null {
  const place = useWorkDraft(openKey(workspace))?.fields.place;
  return useMemo(() => placeIn(place), [place]);
}

export const useOpenText = (workspace: string): string => useWorkDraft(openKey(workspace))?.fields.text ?? "";

export const typeComment = (workspace: string, text: string) => {
  const place = workDraft(openKey(workspace))?.fields.place;
  if (place) keepWorkDraft(openKey(workspace), { base: 0, fields: { place, text } });
};

export const closeComment = (workspace: string) => keepWorkDraft(openKey(workspace), null);

/**
 * Keeps what the open box holds as a comment and closes it. An empty one is
 * no comment, and one that was emptied stays what it was.
 */
export function saveOpenComment(workspace: string) {
  const { place, text = "" } = workDraft(openKey(workspace))?.fields ?? {};
  const open = placeIn(place);
  if (open && text.trim()) keepComment(workspace, { ...open, id: open.id ?? newRequestID(), text: text.trim() });
  if (open) closeComment(workspace);
}

/** There is one box: what was typed in it elsewhere is kept as a comment. */
export function openComment(workspace: string, open: OpenComment, text = "") {
  saveOpenComment(workspace);
  keepWorkDraft(openKey(workspace), { base: 0, fields: { place: JSON.stringify(open), text } });
}

/** Other lines for the box that is open, with what was typed. */
export function moveOpenComment(workspace: string, open: OpenComment) {
  keepWorkDraft(openKey(workspace), { base: 0, fields: { place: JSON.stringify(open), text: workDraft(openKey(workspace))?.fields.text ?? "" } });
}
