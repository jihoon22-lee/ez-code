import { describe, expect, it } from "vitest";
import {
  assembleConflictResolution,
  hasConflictMarkers,
  parseConflictBlocks,
  parseUnifiedDiffHunks,
} from "./git-diff";
import { findEditorMatches } from "./editor-search";

describe("parseUnifiedDiffHunks", () => {
  it("extracts standalone patches for each hunk of a single-file diff", () => {
    const raw = [
      "diff --git a/app.ts b/app.ts",
      "index 111..222 100644",
      "--- a/app.ts",
      "+++ b/app.ts",
      "@@ -1,3 +1,3 @@",
      " a",
      "-b",
      "+B",
      " c",
      "@@ -10,2 +10,3 @@",
      " x",
      "+y",
      " z",
      "",
    ].join("\n");
    const hunks = parseUnifiedDiffHunks(raw);
    expect(hunks).toHaveLength(2);
    expect(hunks[0].rowIndex).toBe(0);
    expect(hunks[0].patch).toContain("--- a/app.ts\n+++ b/app.ts\n@@ -1,3 +1,3 @@");
    expect(hunks[0].patch).not.toContain("@@ -10,2 +10,3 @@");
    expect(hunks[1].rowIndex).toBe(5);
    expect(hunks[1].patch).toContain("@@ -10,2 +10,3 @@\n x\n+y\n z\n");
  });

  it("returns empty array for multi-file diffs", () => {
    const multi = [
      "diff --git a/a.ts b/a.ts",
      "--- a/a.ts",
      "+++ b/a.ts",
      "@@ -1 +1 @@",
      "-a",
      "+b",
      "diff --git a/b.ts b/b.ts",
      "--- a/b.ts",
      "+++ b/b.ts",
      "@@ -1 +1 @@",
      "-c",
      "+d",
    ].join("\n");
    expect(parseUnifiedDiffHunks(multi)).toEqual([]);
  });
});

describe("3-way conflict block parser", () => {
  const conflicted = [
    "header",
    "<<<<<<< HEAD",
    "ours line",
    "=======",
    "theirs line",
    ">>>>>>> feature",
    "footer",
  ].join("\n");

  it("parses conflict regions and assembles ours / theirs / both / custom choices", () => {
    expect(hasConflictMarkers(conflicted)).toBe(true);
    const blocks = parseConflictBlocks(conflicted);
    expect(blocks).toHaveLength(3);
    expect(blocks[1].kind).toBe("conflict");
    if (blocks[1].kind !== "conflict") return;

    blocks[1].choice = "ours";
    expect(assembleConflictResolution(blocks)).toBe("header\nours line\nfooter");
    expect(hasConflictMarkers(assembleConflictResolution(blocks))).toBe(false);

    blocks[1].choice = "theirs";
    expect(assembleConflictResolution(blocks)).toBe("header\ntheirs line\nfooter");

    blocks[1].choice = "both";
    expect(assembleConflictResolution(blocks)).toBe("header\nours line\ntheirs line\nfooter");

    blocks[1].choice = "custom";
    blocks[1].customText = "merged manually";
    expect(assembleConflictResolution(blocks)).toBe("header\nmerged manually\nfooter");
  });
});

describe("findEditorMatches", () => {
  it("finds case-insensitive and case-sensitive matches", () => {
    const text = "Foo foo FOO";
    expect(findEditorMatches(text, "foo", false)).toEqual([
      { from: 0, to: 3 },
      { from: 4, to: 7 },
      { from: 8, to: 11 },
    ]);
    expect(findEditorMatches(text, "foo", true)).toEqual([{ from: 4, to: 7 }]);
  });
});
