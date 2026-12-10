import { describe, expect, it } from "vitest";
import { buildSplitRows, groupMessagesIntoTurns, parseUnifiedDiffHunks } from "./turn-grouping";
import type { Message } from "./types";

describe("groupMessagesIntoTurns", () => {
  it("marks a turn whose live preview may miss its beginning, whichever of its messages says so", () => {
    const turns = groupMessagesIntoTurns([
      { id: "u1", role: "user", text: "go" },
      { id: "a1", role: "assistant", text: "first" },
      { id: "a2", role: "assistant", text: "second", unverified: true },
      { id: "u2", role: "user", text: "next" },
      { id: "a3", role: "assistant", text: "whole" },
    ]);
    expect(turns[1]).toMatchObject({ kind: "assistant", unverified: true });
    expect(turns[3]).not.toHaveProperty("unverified");
  });

  it("merges consecutive assistant messages into a single turn with summed tokens and shifted offsets", () => {
    const messages: Message[] = [
      { id: "u1", role: "user", text: "Fix bug" },
      {
        id: "a1",
        role: "assistant",
        text: "Checking file",
        created: 1000,
        model: "pics/PICS LLM",
        usage: { total: 120 },
        parts: [
          { id: "t1", kind: "text", start: 0, end: 13 },
          { id: "tool1", kind: "tool", name: "read", path: "main.go" },
        ],
      },
      {
        id: "a2",
        role: "assistant",
        text: "Done fixing!",
        created: 1050,
        model: "pics/PICS LLM",
        usage: { total: 230 },
        parts: [{ id: "t2", kind: "text", start: 0, end: 12 }],
      },
      { id: "u2", role: "user", text: "Thanks" },
    ];

    const turns = groupMessagesIntoTurns(messages);
    expect(turns).toHaveLength(3);
    expect(turns[0].kind).toBe("user");
    expect(turns[1].kind).toBe("assistant");
    expect(turns[2].kind).toBe("user");

    if (turns[1].kind === "assistant") {
      expect(turns[1].messageIds).toEqual(["a1", "a2"]);
      expect(turns[1].totalTokens).toBe(350);
      expect(turns[1].text).toBe("Checking file\n\nDone fixing!");
      expect(turns[1].parts).toHaveLength(3);
      expect(turns[1].parts[0].kind).toBe("text");
      expect(turns[1].parts[1].kind).toBe("tool");
      expect(turns[1].parts[2].kind).toBe("text");
      expect(turns[1].text.slice(turns[1].parts[2].start, turns[1].parts[2].end)).toBe("Done fixing!");
    }
  });
});

describe("parseUnifiedDiffHunks", () => {
  it("parses multi-hunk unified diff into apply-ready patches and split rows", () => {
    const diff = [
      "diff --git a/foo.ts b/foo.ts",
      "--- a/foo.ts",
      "+++ b/foo.ts",
      "@@ -1,3 +1,3 @@",
      " line1",
      "-old2",
      "+new2",
      " line3",
      "@@ -10,2 +10,3 @@",
      " line10",
      "+added11",
      " line11",
      "",
    ].join("\n");

    const parsed = parseUnifiedDiffHunks(diff);
    expect(parsed.hunks).toHaveLength(2);
    expect(parsed.added).toBe(2);
    expect(parsed.deleted).toBe(1);
    expect(parsed.hunks[0].patch).toContain("--- a/foo.ts");
    expect(parsed.hunks[0].patch).toContain("@@ -1,3 +1,3 @@");
    expect(parsed.hunks[1].patch).not.toContain("-old2");

    const split = buildSplitRows(parsed.hunks[0].lines);
    expect(split).toHaveLength(3);
    expect(split[1].left?.kind).toBe("del");
    expect(split[1].right?.kind).toBe("add");
  });
});
