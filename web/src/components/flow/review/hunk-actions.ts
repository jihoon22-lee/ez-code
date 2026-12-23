// What may be done with one hunk of a diff. The action sends the hunk's own
// patch, so it must still be part of what is on screen.
import type { DiffSide } from "../../../lib/review-comments";

export type HunkAction = "stage" | "unstage" | "discard";

/** A comparison with a commit is there to read: nothing of it can be staged or thrown away. */
export const HUNK_ACTIONS: Record<DiffSide, readonly HunkAction[]> = { base: [], unstaged: ["stage", "discard"], staged: ["unstage"] };

/**
 * Why a hunk action must not run, or undefined when it may. `shown` are the
 * hunks on screen now: the diff may have been read again, or be that of
 * another file, since the user chose the action. A patch names its file.
 */
export function hunkRefusal(action: HunkAction, patch: string, side: DiffSide, shown: readonly { patch: string }[]): string | undefined {
  if (!HUNK_ACTIONS[side].includes(action)) return "이 구간에는 사용할 수 없는 동작입니다.";
  if (!shown.some((h) => h.patch === patch)) return "표시된 변경 내용이 바뀌었습니다. 최신 Diff를 확인한 뒤 다시 실행하세요.";
  return undefined;
}
