// Which file and side a diff in the review dialog belongs to. A hunk action
// sends the hunk's own patch, so the hunk, the diff on screen and the selected
// file must all be the same file and side before anything is staged or thrown away.

export interface DiffTarget {
  path: string;
  staged: boolean;
}

export type HunkAction = "stage" | "unstage" | "discard";

export function sameDiffTarget(a: DiffTarget | null | undefined, b: DiffTarget | null | undefined): boolean {
  return Boolean(a && b && a.path === b.path && a.staged === b.staged);
}

/** A diff response together with the file and side it was requested for. */
export interface LoadedDiff<T> {
  target: DiffTarget;
  resp: T;
}

/**
 * Whether a diff response is the one asked for. The Daemon echoes the path
 * and the side; a response that names another file or side is not used.
 */
export function answersDiffTarget(resp: { path?: string; staged?: boolean; side?: string }, target: DiffTarget): boolean {
  if (typeof resp.path === "string" && resp.path !== target.path) return false;
  const staged = typeof resp.staged === "boolean" ? resp.staged : resp.side === "staged" ? true : resp.side === "unstaged" ? false : undefined;
  return staged === undefined || staged === target.staged;
}

/** The loaded diff when it belongs to the selected file and side, else null. */
export function diffOfSelection<T>(loaded: LoadedDiff<T> | null, selected: DiffTarget | null): T | null {
  return loaded && sameDiffTarget(loaded.target, selected) ? loaded.resp : null;
}

/**
 * Why a hunk action must not run, or undefined when it may. `owner` is the
 * file and side the hunk was taken from when the user chose the action;
 * `shown` is the diff on screen now with its hunks.
 */
export function hunkActionRefusal(
  action: HunkAction,
  hunk: { patch: string },
  owner: DiffTarget,
  selected: DiffTarget | null,
  shown: { target: DiffTarget; hunks: readonly { patch: string }[] } | null,
): string | undefined {
  if (!sameDiffTarget(owner, selected)) return "선택한 파일이 바뀌었습니다. 파일을 다시 확인한 뒤 실행하세요.";
  if (!shown || !sameDiffTarget(shown.target, owner) || !shown.hunks.some((h) => h.patch === hunk.patch)) {
    return "표시된 변경 내용이 바뀌었습니다. 최신 Diff를 확인한 뒤 다시 실행하세요.";
  }
  if (action === "unstage" ? !owner.staged : owner.staged) return "이 구간에는 사용할 수 없는 동작입니다.";
  return undefined;
}
