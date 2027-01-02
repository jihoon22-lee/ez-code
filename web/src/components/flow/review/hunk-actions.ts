// What may be done with one hunk of a diff, in the review and in the change
// tool. The action sends the hunk's own patch, so it must still be part of what
// is on screen.
import type { DiffSide } from "../../../lib/review-comments";

export type HunkAction = "stage" | "unstage" | "discard";

/** A comparison with a commit is there to read: nothing of it can be staged or thrown away. */
export const HUNK_ACTIONS: Record<DiffSide, readonly HunkAction[]> = { base: [], unstaged: ["stage", "discard"], staged: ["unstage"] };

export const HUNK_LABEL: Record<HunkAction, string> = { stage: "블록 스테이징", unstage: "블록 해제", discard: "블록 되돌리기" };
export const HUNK_DONE: Record<HunkAction, string> = { stage: "블록을 스테이징했습니다", unstage: "블록의 스테이징을 해제했습니다", discard: "블록의 변경을 되돌렸습니다" };

/** Said before a hunk is thrown away. */
export const hunkLoss = (path: string, { header, patch }: { header: string; patch: string }) => {
  const lines = patch.slice(patch.indexOf("@@")).split("\n");
  const count = (sign: string) => lines.filter((line) => line.startsWith(sign)).length;
  return `${path}의 ${header} 구간에서 스테이징하지 않은 변경(+${count("+")} −${count("-")})을 버립니다. 이 작업은 취소할 수 없습니다.`;
};

/**
 * Why a hunk action must not run, or undefined when it may. `shown` are the
 * hunks on screen now: the diff may have been read again, or be that of
 * another file, since the user chose the action. A patch names its file.
 */
export function hunkRefusal(action: HunkAction, patch: string, side: DiffSide, shown: readonly { patch: string }[]): string | undefined {
  if (!HUNK_ACTIONS[side].includes(action)) return "이 블록에는 사용할 수 없는 동작입니다.";
  if (!shown.some((h) => h.patch === patch)) return "표시된 변경 내용이 바뀌었습니다. 최신 Diff를 확인한 뒤 다시 실행하세요.";
  return undefined;
}
