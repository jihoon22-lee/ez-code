export interface DiffSection {
  /** The file as the diff names it; empty for a diff that names none. */
  name: string;
  /** Its hunks. The lines that only name the file are left out. */
  lines: string[];
}

const HUNK = /^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@/;
const HEAD = /^(Index: |={20,}$|diff --git |index [0-9a-f]+\.\.|(new|deleted) file mode |similarity index |rename (from|to) )/;

const count = (n: string | undefined) => (n === undefined ? 1 : Number(n));

const NOTHING = "/dev/null";

/** Git puts "a/" and "b/" before the names; one of them alone is a folder. */
function nameOf(before: string, after: string): string {
  const [old, now] = [before, after].map((line) => line.slice(4).split("\t", 1)[0].trim());
  const gits = (old === NOTHING || old.startsWith("a/")) && (now === NOTHING || now.startsWith("b/"));
  return (now === NOTHING ? old : now).slice(gits ? 2 : 0);
}

/** A unified diff by file. */
export function diffSections(diff: string): DiffSection[] {
  const sections: DiffSection[] = [];
  const lines = diff.replace(/\r\n?/g, "\n").replace(/\n$/, "").split("\n");
  // How many lines of the hunk are still to come: in it, a line that was taken
  // away can begin with "---" itself.
  let before = 0;
  let after = 0;
  lines.forEach((line, i) => {
    if (before > 0 || after > 0) {
      if (line.startsWith("-")) before--;
      else if (line.startsWith("+")) after--;
      else if (!line.startsWith("\\")) {
        before--;
        after--;
      }
    } else {
      if (line.startsWith("--- ") && lines[i + 1]?.startsWith("+++ ")) {
        sections.push({ name: nameOf(line, lines[i + 1]), lines: [] });
        return;
      }
      if (HEAD.test(line) || (line.startsWith("+++ ") && lines[i - 1]?.startsWith("--- "))) return;
      const hunk = HUNK.exec(line);
      if (hunk) [before, after] = [count(hunk[1]), count(hunk[2])];
    }
    if (sections.length === 0) sections.push({ name: "", lines: [] });
    sections.at(-1)!.lines.push(line);
  });
  return sections;
}
