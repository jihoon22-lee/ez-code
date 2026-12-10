// Rows of the Git panel's diff viewer, parsed from `git diff` / `git show` output.

export interface GitDiffRow {
  type: "hunk" | "add" | "del" | "ctx" | "meta";
  oldLine?: number;
  newLine?: number;
  /** The raw line, marker included. */
  text: string;
}

const HUNK_HEADER = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;
// A merge commit's combined diff: one `@` and one marker column per parent,
// plus one. Its lines carry no single old line number.
const COMBINED_HEADER = /^(@{3,}) .* \1/;

/**
 * A hunk's lines are counted from its header (a missing length is 1), so a
 * removed `-- comment` (which reads `--- comment`) or an added `++x` is content
 * and never mistaken for a file header. Everything outside a hunk (commit
 * text, `diff --git`, `index`, `---`/`+++`, mode and binary notices) is
 * plumbing and is left out. Works for one file and for a whole commit.
 * A combined hunk of a merge commit is shown line by line without numbers.
 */
export function parseUnifiedDiff(raw: string): GitDiffRow[] {
  if (!raw) return [];
  const lines = raw.split("\n");
  // The text ends with a newline: that is not one more (empty) line.
  if (lines[lines.length - 1] === "") lines.pop();
  const out: GitDiffRow[] = [];
  let oldN = 0;
  let newN = 0;
  let oldLeft = 0;
  let newLeft = 0;
  // "\ No newline at end of file" follows the line it describes, which may be the hunk's last.
  let afterContent = false;
  // Marker columns of the combined hunk being read, 0 outside one.
  let combined = 0;
  for (const line of lines) {
    if (combined > 0) {
      const next = COMBINED_HEADER.exec(line);
      if (next) {
        combined = next[1].length - 1;
        out.push({ type: "hunk", text: line });
        continue;
      }
      // A combined hunk has no length to count: it ends at the next file.
      if (!line.startsWith("diff ")) {
        const marks = line.slice(0, combined);
        out.push({ type: line.startsWith("\\") ? "meta" : marks.includes("+") ? "add" : marks.includes("-") ? "del" : "ctx", text: line });
        continue;
      }
      combined = 0;
    }
    if (line.startsWith("\\") && (afterContent || oldLeft > 0 || newLeft > 0)) {
      out.push({ type: "meta", text: line });
      continue;
    }
    if (oldLeft > 0 || newLeft > 0) {
      const mark = line[0];
      if (mark === "+" && newLeft > 0) {
        out.push({ type: "add", newLine: newN++, text: line });
        newLeft--;
        continue;
      }
      if (mark === "-" && oldLeft > 0) {
        out.push({ type: "del", oldLine: oldN++, text: line });
        oldLeft--;
        continue;
      }
      // Some tools strip the single space of an empty context line.
      if ((mark === " " || line === "") && oldLeft > 0 && newLeft > 0) {
        out.push({ type: "ctx", oldLine: oldN++, newLine: newN++, text: line });
        oldLeft--;
        newLeft--;
        continue;
      }
      // A cut or damaged hunk: what follows is read as plumbing again.
      oldLeft = 0;
      newLeft = 0;
    }
    afterContent = false;
    const merge = COMBINED_HEADER.exec(line);
    if (merge) {
      combined = merge[1].length - 1;
      out.push({ type: "hunk", text: line });
      continue;
    }
    const hunk = HUNK_HEADER.exec(line);
    if (!hunk) continue;
    oldN = Number(hunk[1]);
    newN = Number(hunk[3]);
    oldLeft = hunk[2] === undefined ? 1 : Number(hunk[2]);
    newLeft = hunk[4] === undefined ? 1 : Number(hunk[4]);
    out.push({ type: "hunk", text: line });
    afterContent = true;
  }
  return out;
}

export interface SplitDiffRow {
  hunk?: string;
  meta?: string;
  left?: { line?: number; text: string; type: "del" | "ctx" };
  right?: { line?: number; text: string; type: "add" | "ctx" };
}

export function buildSplitDiffRows(lines: GitDiffRow[]): SplitDiffRow[] {
  const rows: SplitDiffRow[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (line.type === "hunk" || line.type === "meta") {
      rows.push(line.type === "hunk" ? { hunk: line.text } : { meta: line.text });
      i++;
      continue;
    }
    if (line.type === "ctx") {
      rows.push({
        left: { line: line.oldLine, text: line.text.slice(1), type: "ctx" },
        right: { line: line.newLine, text: line.text.slice(1), type: "ctx" },
      });
      i++;
      continue;
    }
    // Pair consecutive deletions and additions side by side
    const dels: GitDiffRow[] = [];
    const adds: GitDiffRow[] = [];
    while (i < lines.length && lines[i].type === "del") dels.push(lines[i++]);
    while (i < lines.length && lines[i].type === "add") adds.push(lines[i++]);
    const count = Math.max(dels.length, adds.length);
    for (let k = 0; k < count; k++) {
      rows.push({
        left: dels[k] ? { line: dels[k].oldLine, text: dels[k].text.slice(1), type: "del" } : undefined,
        right: adds[k] ? { line: adds[k].newLine, text: adds[k].text.slice(1), type: "add" } : undefined,
      });
    }
  }
  return rows;
}
