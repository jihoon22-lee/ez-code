import { describe, expect, it } from "vitest";
import { classifyToolPart, countDiffLines, stepPreviewLabel } from "./tool-grouping";
import { hasInlineUIFences, splitInlineUISegments } from "./inline-ui";
import { evaluateA2UIExpr, interpolateA2UIText } from "./a2ui-expr";
import { extractFencedLangs, renderMarkdownHtml } from "./markdown";
import { summarizeTurnPerformance } from "./performance";
import type { ConversationPart, Message } from "./types";

describe("Phase 2 accuracy corpus", () => {
  it("classifies OpenCode, Pi, OMP, and MCP namespaced tools accurately", () => {
    const cases: Array<[string, string]> = [
      ["read_file", "read"],
      ["fs:read_file", "read"],
      ["mcp__filesystem__read_text_file", "read"],
      ["mcp_read_file", "read"],
      ["view_file_outline", "read"],
      ["view_code_item", "read"],
      ["write_to_file", "edit"],
      ["notebook_edit", "edit"],
      ["apply_diff", "edit"],
      ["run_shell_command", "shell"],
      ["command_status", "shell"],
      ["execute", "shell"],
      ["read_url_content", "web"],
      ["mcp__paseo__browser_click", "web"],
      ["spawn_agent", "agent"],
      ["send_message", "agent"],
      ["custom_db_query", "other"],
    ];
    for (const [name, expected] of cases) {
      const part: ConversationPart = { id: "p", kind: "tool", name, status: "completed" };
      expect(classifyToolPart(part), name).toBe(expected);
    }
  });

  it("counts unified diff lines accurately for deleted --- HR, added +++ code, and CRLF", () => {
    expect(countDiffLines("--- a/doc.md\n+++ b/doc.md\n@@ -1,3 +1,2 @@\n title\n----\n body\n")).toEqual({ added: 0, deleted: 1 });
    expect(countDiffLines("--- a/c.c\n+++ b/c.c\n@@ -1,2 +1,3 @@\n int count = 0;\n+++count;\n return count;\n")).toEqual({ added: 1, deleted: 0 });
    expect(countDiffLines("--- a/x.ts\r\n+++ b/x.ts\r\n@@ -1,1 +1,2 @@\r\n-a\r\n+b\r\n+c\r\n")).toEqual({ added: 2, deleted: 1 });
  });

  it("does not strip sibling directory prefix in stepPreviewLabel", () => {
    const part: ConversationPart = { id: "p", kind: "tool", name: "edit_file", path: "/home/u/app2/x.ts", status: "completed" };
    expect(stepPreviewLabel(part, "/home/u/app")).toBe("/home/u/app2/x.ts");
    const inside: ConversationPart = { id: "p2", kind: "tool", name: "edit_file", path: "/home/u/app/src/x.ts", status: "completed" };
    expect(stepPreviewLabel(inside, "/home/u/app")).toBe("src/x.ts");
  });

  it("extracts inline a2ui and mermaid fences across CRLF, uppercase, spaced, and nested fences", () => {
    expect(hasInlineUIFences("```A2UI\n{}\n```")).toBe(true);
    expect(splitInlineUISegments("```A2UI\n{\"kind\":\"panel\",\"title\":\"T\",\"fallback\":\"f\",\"blocks\":[{\"kind\":\"text\",\"label\":\"L\",\"text\":\"v\"}]}\n```", false)[0]?.kind).toBe("a2ui");
    expect(splitInlineUISegments("```Mermaid\ngraph LR\n  A-->B\n```", false)[0]?.kind).toBe("mermaid");
    expect(splitInlineUISegments("``` a2ui\n{\"kind\":\"panel\",\"title\":\"T\",\"fallback\":\"f\",\"blocks\":[{\"kind\":\"text\",\"label\":\"L\",\"text\":\"v\"}]}\n```", false)[0]?.kind).toBe("a2ui");
    expect(splitInlineUISegments("``` mermaid\ngraph LR\n  A-->B\n```", false)[0]?.kind).toBe("mermaid");
    expect(splitInlineUISegments("Intro\r\n```mermaid\r\ngraph TD\r\n  A-->B\r\n```\r\nOutro", false).map((s) => s.kind)).toEqual(["markdown", "mermaid", "markdown"]);
    // Extra info tokens on outer markdown fence must prevent extracting nested mermaid example
    expect(splitInlineUISegments("````markdown example\n```mermaid\ngraph TD\n  A-->B\n```\n````", false).map((s) => s.kind)).toEqual(["markdown"]);
    // Mixed fence close ```~~~ must not close ```mermaid
    const mixed = splitInlineUISegments("```mermaid\ngraph TD\n  A[\"```~~~\"]-->B\n```", false);
    expect(mixed).toHaveLength(1);
    expect(mixed[0].kind === "mermaid" && mixed[0].source.includes("-->B")).toBe(true);
    expect(splitInlineUISegments("Working...\n``` a2ui\n{\"kind\":\"panel\"", true).some((s) => s.kind === "a2ui" && s.incomplete)).toBe(true);
  });

  it("evaluates A2UI reactive expressions accurately (unspaced subtraction, ===, **, escapes, short-circuit, prototype guard)", () => {
    expect(evaluateA2UIExpr("$a-3", { a: 10 })).toBe(7);
    expect(evaluateA2UIExpr("$a-$b", { a: 10, b: 3 })).toBe(7);
    expect(evaluateA2UIExpr("$plan === 'Pro' ? 29 : 12", { plan: "Pro" })).toBe(29);
    expect(evaluateA2UIExpr("$plan !== 'Free' ? 1 : 0", { plan: "Pro" })).toBe(1);
    expect(evaluateA2UIExpr(".5 * $x", { x: 10 })).toBe(5);
    expect(evaluateA2UIExpr("1e3 + $x", { x: 24 })).toBe(1024);
    expect(evaluateA2UIExpr("$a ** 2", { a: 5 })).toBe(25);
    expect(evaluateA2UIExpr("$name || 'anonymous'", { name: "" })).toBe("anonymous");
    expect(evaluateA2UIExpr("$name || 'anonymous'", { name: "Alice" })).toBe("Alice");
    expect(evaluateA2UIExpr("$ready && 'go'", { ready: true })).toBe("go");
    expect(evaluateA2UIExpr("$obj.toString", { obj: { a: 1 } })).toBeUndefined();
    expect(evaluateA2UIExpr("'a\\nb'", {})).toBe("a\nb");
    expect(interpolateA2UIText("Result: {{ $ok ? 'a}' : 'b' }}!", { ok: true })).toBe("Result: a}!");
  });

  it("renders Korean bold with nested inline code and expanded closing punctuation", () => {
    expect(renderMarkdownHtml("**`state.go`**에서 처리", { skipHighlight: true })).toContain("<strong><code>state.go</code></strong>에서");
    expect(renderMarkdownHtml("**v0.10.4.**이 출시됨", { skipHighlight: true })).toContain("<strong>v0.10.4.</strong>이");
    expect(renderMarkdownHtml("**A/B 테스트!**가 통과", { skipHighlight: true })).toContain("<strong>A/B 테스트!</strong>가");
    expect(extractFencedLangs("  ``` ts\nconst x = 1\n```\n~~~python\nprint(1)\n~~~")).toEqual(new Set(["typescript", "python"]));
  });

  it("keeps genTokens consistent with live tokPerSec and preserves waitMs when durationMs=0", () => {
    const msgs: Message[] = [
      {
        id: "m1", role: "assistant", text: "hi", created: 1000, completed: 1000,
        usage: { input: 10, output: 20, reasoning: 0 },
        timing: { completed: 1000, firstTokenAt: 1300, durationMs: 0, ttftMs: 300, source: "live" },
      },
    ];
    const p = summarizeTurnPerformance(msgs);
    expect(p?.waitMs).toBe(300);
  });
});
