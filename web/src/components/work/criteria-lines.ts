// Criteria are typed as lines. Each edit gives the lines and where the cursor
// goes on, so that the field for them only has to draw.

export interface LineEdit {
  lines: string[];
  /** The line the cursor is in, and where in it. */
  line: number;
  at: number;
}

/** Enter: what stands behind the cursor becomes the next line. */
export function breakLine(lines: readonly string[], line: number, at: number): LineEdit {
  const text = lines[line] ?? "";
  return { lines: [...lines.slice(0, line), text.slice(0, at), text.slice(at), ...lines.slice(line + 1)], line: line + 1, at: 0 };
}

/** Backspace in an empty line, or its button: the cursor goes to the end of the one before. */
export function dropLine(lines: readonly string[], line: number): LineEdit {
  const rest = lines.filter((_, i) => i !== line);
  const to = Math.max(0, line - 1);
  return { lines: rest, line: to, at: rest[to]?.length ?? 0 };
}

/** The mark of a Markdown list, with a checkbox or without. */
const LIST_MARK = /^\s*(?:(?:[-*+•]|\d{1,3}[.)])\s+)?(?:\[[ xX]\]\s+)?/;

/**
 * Several pasted lines, each a criterion of its own. The first one goes on
 * with the text before the cursor, the last one with the text behind it.
 * Nothing for a single line: the field takes it as it is.
 */
export function pasteLines(lines: readonly string[], line: number, start: number, end: number, pasted: string): LineEdit | null {
  const parts = pasted.split(/\r?\n/).map((part) => part.replace(LIST_MARK, "").trim()).filter(Boolean);
  if (parts.length < 2) return null;
  const text = lines[line] ?? "";
  const last = parts.length - 1;
  const at = parts[last].length;
  parts[0] = text.slice(0, start) + parts[0];
  parts[last] += text.slice(end);
  return { lines: [...lines.slice(0, line), ...parts, ...lines.slice(line + 1)], line: line + last, at };
}
