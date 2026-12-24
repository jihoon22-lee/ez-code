// How much of a long diff is drawn at first. The rest opens hunk by hunk.

/** Lines of one file. */
const FILE = 1200;
/** A hunk up to this long shows whole, of a longer one the first `BEGINNING`. */
const WHOLE = 400;
const BEGINNING = 200;
/** What one press adds. */
export const MORE = 1000;

export function linesAtFirst(hunks: readonly { lines: readonly unknown[] }[]): number[] {
  let left = FILE;
  return hunks.map(({ lines }) => {
    const shown = left <= 0 ? 0 : lines.length <= WHOLE ? lines.length : BEGINNING;
    left -= shown;
    return shown;
  });
}
