export function pad(n: number) {
  return n < 10 ? `0${n}` : String(n);
}

// Whitespace is the ASCII set in both serializers (Go's RE2 \s is ASCII only,
// JavaScript's is Unicode), so a U+3000 or NBSP in a title or command renders
// the same on both sides.
const SPACE = "[ \\t\\n\\r\\f\\v]";
export const LINE_BREAK_RE = new RegExp(`${SPACE}*\\n${SPACE}*`, "g");
const SPACES_RE = new RegExp(`${SPACE}+`, "g");
const EDGE_SPACES_RE = new RegExp(`^${SPACE}+|${SPACE}+$`, "g");
export const TRAILING_SPACES_RE = new RegExp(`${SPACE}+$`);

export function trimSpace(text: string) {
  return text.replace(EDGE_SPACES_RE, "");
}

const FILENAME_TITLE_BYTES = 180;
const FILENAME_BAD = /[\u0000-\u001f\u007f<>:"/\\|?*]+/g;

/** "<session title>-<YYYYMMDD-HHmm>.<ext>" with characters unsafe in filenames removed. */
export function exportFilename(title: string, at: number, ext = "md"): string {
  const d = new Date(at);
  const stamp = `${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}`;
  let base = trimSpace(title.replace(FILENAME_BAD, " ").replace(SPACES_RE, " ")).replace(/^[. ]+|[. ]+$/g, "");
  // Filesystems cap names at 255 bytes: keep the title to 180 UTF-8 bytes.
  let bytes = 0;
  let cut = "";
  const encoder = new TextEncoder();
  for (const ch of base) {
    bytes += encoder.encode(ch).length;
    if (bytes > FILENAME_TITLE_BYTES) break;
    cut += ch;
  }
  base = trimSpace(cut);
  return `${base || "대화"}-${stamp}.${ext}`;
}
