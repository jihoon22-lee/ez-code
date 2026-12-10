import { describe, expect, it } from "vitest";
import { buildSplitDiffRows, parseUnifiedDiff } from "./git-diff";

const header = ["diff --git a/q.sql b/q.sql", "index 1111111..2222222 100644", "--- a/q.sql", "+++ b/q.sql"];
const brief = (raw: string) => parseUnifiedDiff(raw).map((r) => [r.type, r.oldLine ?? null, r.newLine ?? null, r.text]);

describe("parseUnifiedDiff", () => {
  it("keeps a removed or added line that itself starts with dashes or pluses", () => {
    // "-- drop it" is a SQL/Lua comment; removed, it reads "--- drop it".
    const raw = [...header, "@@ -1,3 +1,3 @@", " select 1;", "--- drop it", "+++ keep it", " select 2;", ""].join("\n");
    expect(brief(raw)).toEqual([
      ["hunk", null, null, "@@ -1,3 +1,3 @@"],
      ["ctx", 1, 1, " select 1;"],
      ["del", 2, null, "--- drop it"],
      ["add", null, 2, "+++ keep it"],
      ["ctx", 3, 3, " select 2;"],
    ]);
  });

  it("shows the no-newline marker without numbering it", () => {
    const raw = [...header, "@@ -1,2 +1,2 @@", " a", "-b", "\\ No newline at end of file", "+c", "\\ No newline at end of file", ""].join("\n");
    expect(brief(raw)).toEqual([
      ["hunk", null, null, "@@ -1,2 +1,2 @@"],
      ["ctx", 1, 1, " a"],
      ["del", 2, null, "-b"],
      ["meta", null, null, "\\ No newline at end of file"],
      ["add", null, 2, "+c"],
      ["meta", null, null, "\\ No newline at end of file"],
    ]);
  });

  it("ends with the last line of the diff, not an empty row", () => {
    const rows = parseUnifiedDiff([...header, "@@ -1 +1 @@", "-a", "+b", ""].join("\n"));
    expect(rows.map((r) => r.type)).toEqual(["hunk", "del", "add"]);
  });

  it("counts one line when the hunk header gives no length", () => {
    // After the single line of each side the hunk is over: what follows is not content.
    const raw = [...header, "@@ -5 +5 @@", "-a", "+b", "diff --git a/x b/x", "--- a/x", "+++ b/x", "@@ -9 +9 @@", "-c", "+d", ""].join("\n");
    expect(brief(raw)).toEqual([
      ["hunk", null, null, "@@ -5 +5 @@"],
      ["del", 5, null, "-a"],
      ["add", null, 5, "+b"],
      ["hunk", null, null, "@@ -9 +9 @@"],
      ["del", 9, null, "-c"],
      ["add", null, 9, "+d"],
    ]);
  });

  it("drops the commit and file headers of a multi-file commit diff and restarts the numbering", () => {
    const raw = [
      "commit 0123456789abcdef", "Author: A <a@b.c>", "Date:   Mon", "", "    subject", "",
      "diff --git a/a.txt b/a.txt", "index 1..2 100644", "--- a/a.txt", "+++ b/a.txt",
      "@@ -1,2 +1,3 @@ fn()", " one", "+two", " three",
      "diff --git a/old.lua b/old.lua", "deleted file mode 100644", "index 3..0", "--- a/old.lua", "+++ /dev/null",
      "@@ -1,2 +0,0 @@", "--- gone", "-x = 1",
      "diff --git a/b.bin b/b.bin", "Binary files a/b.bin and b/b.bin differ",
      "",
    ].join("\n");
    expect(brief(raw)).toEqual([
      ["hunk", null, null, "@@ -1,2 +1,3 @@ fn()"],
      ["ctx", 1, 1, " one"],
      ["add", null, 2, "+two"],
      ["ctx", 2, 3, " three"],
      ["hunk", null, null, "@@ -1,2 +0,0 @@"],
      ["del", 1, null, "--- gone"],
      ["del", 2, null, "-x = 1"],
    ]);
  });

  it("keeps an empty context line inside a hunk", () => {
    const raw = [...header, "@@ -1,3 +1,3 @@", " a", "", "-b", "+c", ""].join("\n");
    expect(brief(raw).map((r) => r[0])).toEqual(["hunk", "ctx", "ctx", "del", "add"]);
  });

  it("returns nothing for an empty diff", () => {
    expect(parseUnifiedDiff("")).toEqual([]);
  });
});

describe("buildSplitDiffRows", () => {
  it("pairs removals with additions and keeps a marker on its own row", () => {
    const rows = buildSplitDiffRows(parseUnifiedDiff([...header, "@@ -1,3 +1,2 @@", " a", "-b", "-c", "+d", "\\ No newline at end of file", ""].join("\n")));
    expect(rows).toEqual([
      { hunk: "@@ -1,3 +1,2 @@" },
      { left: { line: 1, text: "a", type: "ctx" }, right: { line: 1, text: "a", type: "ctx" } },
      { left: { line: 2, text: "b", type: "del" }, right: { line: 2, text: "d", type: "add" } },
      { left: { line: 3, text: "c", type: "del" }, right: undefined },
      { meta: "\\ No newline at end of file" },
    ]);
  });

  it("shows a merge commit's combined hunks line by line, without numbers", () => {
    const raw = [
      "commit 1234",
      "Merge: aaaa bbbb",
      "",
      "diff --cc file.txt",
      "index 1,2..3",
      "--- a/file.txt",
      "+++ b/file.txt",
      "@@@ -1,3 -1,3 +1,4 @@@",
      "  shared",
      "- ours gone",
      " -theirs gone",
      "++resolved",
      "@@@ -9,1 -9,1 +10,1 @@@ func",
      " +from theirs",
      "diff --git a/other.txt b/other.txt",
      "--- a/other.txt",
      "+++ b/other.txt",
      "@@ -1 +1 @@",
      "-a",
      "+b",
      "",
    ].join("\n");
    expect(parseUnifiedDiff(raw).map((r) => [r.type, r.text, r.oldLine, r.newLine])).toEqual([
      ["hunk", "@@@ -1,3 -1,3 +1,4 @@@", undefined, undefined],
      ["ctx", "  shared", undefined, undefined],
      ["del", "- ours gone", undefined, undefined],
      ["del", " -theirs gone", undefined, undefined],
      ["add", "++resolved", undefined, undefined],
      ["hunk", "@@@ -9,1 -9,1 +10,1 @@@ func", undefined, undefined],
      ["add", " +from theirs", undefined, undefined],
      ["hunk", "@@ -1 +1 @@", undefined, undefined],
      ["del", "-a", 1, undefined],
      ["add", "+b", undefined, 1],
    ]);
  });
});
