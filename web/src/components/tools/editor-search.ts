export interface EditorSearchMatch {
  from: number;
  to: number;
}

/** Finds all non-overlapping matches of `query` in `text` (bounded for safety on large files). */
export function findEditorMatches(
  text: string,
  query: string,
  caseSensitive: boolean,
  maxMatches = 2000,
): EditorSearchMatch[] {
  if (!query) return [];
  const haystack = caseSensitive ? text : text.toLowerCase();
  const needle = caseSensitive ? query : query.toLowerCase();
  const out: EditorSearchMatch[] = [];
  let pos = 0;
  while (pos <= haystack.length - needle.length && out.length < maxMatches) {
    const idx = haystack.indexOf(needle, pos);
    if (idx < 0) break;
    out.push({ from: idx, to: idx + needle.length });
    pos = idx + Math.max(1, needle.length);
  }
  return out;
}
