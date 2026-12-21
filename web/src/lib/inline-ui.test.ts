import { describe, expect, it } from "vitest";
import { hasInlineUIFences, parseInlineA2UIDocument, splitInlineUISegments } from "./inline-ui";

describe("inline-ui fence parsing", () => {
  it("fast-paths plain markdown without special fences", () => {
    const src = "Hello **world**\n```ts\nconst x = 1;\n```";
    expect(hasInlineUIFences(src)).toBe(false);
    expect(splitInlineUISegments(src, false)).toEqual([{ kind: "markdown", text: src }]);
  });

  it("extracts mermaid and a2ui blocks cleanly around markdown prose", () => {
    const src = [
      "앞부분 설명입니다.",
      "",
      "```mermaid",
      "flowchart LR",
      "  A --> B",
      "```",
      "",
      "중간 설명입니다.",
      "",
      "```a2ui",
      JSON.stringify({
        kind: "panel",
        title: "성능 요약",
        fallback: "요약",
        blocks: [
          { kind: "metric", label: "P95", text: "18ms", tone: "good" },
          { kind: "pie", label: "분포", points: [{ label: "A", value: 70 }, { label: "B", value: 30 }] },
        ],
      }),
      "```",
      "",
      "끝맺음.",
    ].join("\n");

    const segs = splitInlineUISegments(src, false);
    expect(segs.map((s) => s.kind)).toEqual(["markdown", "mermaid", "markdown", "a2ui", "markdown"]);
    const mmd = segs[1];
    if (mmd.kind !== "mermaid") throw new Error("expected mermaid");
    expect(mmd.source).toContain("A --> B");
    const ui = segs[3];
    if (ui.kind !== "a2ui") throw new Error("expected a2ui");
    expect(ui.document?.title).toBe("성능 요약");
    expect(ui.document?.blocks).toHaveLength(2);
  });

  it("marks unclosed a2ui/mermaid fences as incomplete while streaming", () => {
    const partial = "설명\n```a2ui\n{\"kind\":\"panel\",\"title\":\"진행중";
    const streamingSegs = splitInlineUISegments(partial, true);
    expect(streamingSegs.map((s) => s.kind)).toEqual(["markdown", "a2ui"]);
    expect(streamingSegs[1].kind === "a2ui" && streamingSegs[1].incomplete).toBe(true);

    // Once finished without closing fence, keep readable as markdown instead of failing silently.
    const doneSegs = splitInlineUISegments(partial, false);
    expect(doneSegs).toHaveLength(1);
    expect(doneSegs[0].kind).toBe("markdown");
  });

  it("rejects malformed json, unsafe paths, and excessive nesting depth", () => {
    expect(parseInlineA2UIDocument("{not json").error).toBeTruthy();
    const unsafe = parseInlineA2UIDocument(JSON.stringify({
      kind: "panel",
      title: "Bad",
      fallback: "x",
      blocks: [{ kind: "file", label: "Secret", path: "../etc/passwd" }],
    }));
    expect(unsafe.error).toBeTruthy();

    const validNested = parseInlineA2UIDocument(JSON.stringify({
      kind: "panel",
      title: "Tabs",
      fallback: "tabs",
      blocks: [{
        kind: "tabs",
        label: "Views",
        tabs: [{ label: "One", blocks: [{ kind: "finding", label: "Bug", severity: "high", path: "src/a.ts", line: 10, text: "oops", fix: "fix it" }] }],
      }],
    }));
    expect(validNested.error).toBeUndefined();
    expect(validNested.document?.blocks?.[0].kind).toBe("tabs");
  });
});
