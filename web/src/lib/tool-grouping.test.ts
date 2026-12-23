import { describe, expect, it } from "vitest";
import {
  buildAssistantTimeline,
  classifyToolPart,
  countDiffLines,
  formatClusterSummaryParts,
  stepPreviewLabel,
} from "./tool-grouping";
import type { AttentionItem, ConversationPart, GeneratedSurfaceEntry } from "./types";

describe("classifyToolPart", () => {
  it("normalizes provider-specific and namespaced tool names into categories", () => {
    expect(classifyToolPart({ id: "1", kind: "reasoning" })).toBe("reasoning");
    expect(classifyToolPart({ id: "2", kind: "tool", name: "read_file" })).toBe("read");
    expect(classifyToolPart({ id: "3", kind: "tool", name: "fs:grep_search" })).toBe("read");
    expect(classifyToolPart({ id: "4", kind: "tool", name: "apply_patch" })).toBe("edit");
    expect(classifyToolPart({ id: "5", kind: "tool", name: "exec_command" })).toBe("shell");
    expect(classifyToolPart({ id: "6", kind: "tool", name: "web_search" })).toBe("web");
    expect(classifyToolPart({ id: "7", kind: "tool", name: "browser_navigate" })).toBe("web");
    expect(classifyToolPart({ id: "8", kind: "tool", name: "invoke_subagent" })).toBe("agent");
    expect(classifyToolPart({ id: "9", kind: "tool", name: "custom_mcp_tool" })).toBe("other");
  });
});

describe("countDiffLines", () => {
  it("counts added and deleted lines ignoring unified headers", () => {
    const diff = [
      "--- a/src/app.ts",
      "+++ b/src/app.ts",
      "@@ -1,3 +1,4 @@",
      " const a = 1;",
      "-const b = 2;",
      "+const b = 3;",
      "+const c = 4;",
    ].join("\n");
    expect(countDiffLines(diff)).toEqual({ added: 2, deleted: 1 });
  });
});

describe("buildAssistantTimeline", () => {
  it("groups consecutive steps into clusters even across interleaved prose segments", () => {
    const text = "먼저 확인합니다.\n\n수정했습니다.";
    const parts: ConversationPart[] = [
      { id: "r1", kind: "reasoning", detail: "파일 구조를 살핀다", status: "completed" },
      { id: "t1", kind: "tool", name: "read_file", path: "/w/a.ts", status: "completed", durationMs: 80 },
      { id: "t2", kind: "tool", name: "grep_search", input: { pattern: "foo" }, status: "completed", durationMs: 120 },
      { id: "txt1", kind: "text", start: 0, end: 9 },
      { id: "t3", kind: "tool", name: "edit_file", path: "/w/a.ts", diff: "+a\n+b\n-c", status: "completed", durationMs: 200 },
      { id: "t4", kind: "tool", name: "bash", input: { command: "go test ./..." }, status: "completed", durationMs: 1500 },
      { id: "txt2", kind: "text", start: 11, end: text.length },
    ];
    const entries = buildAssistantTimeline({
      parts,
      turnText: text,
      stopped: new Map(),
      cutShort: false,
      surfaces: [],
      panels: [],
      attentionItems: [],
    });
    expect(entries.map((e) => e.kind)).toEqual(["cluster", "prose", "cluster", "prose"]);
    const first = entries[0];
    if (first.kind !== "cluster") throw new Error("expected cluster");
    expect(first.summary.total).toBe(3);
    expect(formatClusterSummaryParts(first.summary)).toEqual(["생각", "읽기 2"]);

    const second = entries[2];
    if (second.kind !== "cluster") throw new Error("expected cluster");
    expect(second.summary.total).toBe(2);
    expect(second.summary.added).toBe(2);
    expect(second.summary.deleted).toBe(1);
    expect(second.summary.durationMs).toBe(1700);
    expect(formatClusterSummaryParts(second.summary)).toEqual(["수정 1", "명령 1"]);
  });

  it("extracts running shells and errors while keeping neighboring completed tools clustered", () => {
    const parts: ConversationPart[] = [
      { id: "t1", kind: "tool", name: "read", path: "/w/a.ts", status: "completed" },
      { id: "t2", kind: "tool", name: "read", path: "/w/b.ts", status: "completed" },
      { id: "t3", kind: "tool", name: "bash", input: { command: "go test" }, status: "running" },
      { id: "t4", kind: "tool", name: "bash", input: { command: "false" }, status: "error", error: "exit 1" },
    ];
    const entries = buildAssistantTimeline({
      parts,
      turnText: "",
      stopped: new Map(),
      cutShort: false,
      surfaces: [],
      panels: [],
      attentionItems: [],
    });
    expect(entries.map((e) => e.kind)).toEqual(["cluster", "step", "step"]);
    expect(entries[1].kind === "step" && entries[1].step.isRunning).toBe(true);
    expect(entries[2].kind === "step" && entries[2].step.isError).toBe(true);
  });

  it("knows a command that waits for the user from one that runs", () => {
    const parts: ConversationPart[] = [
      { id: "t1", kind: "tool", call: "c1", name: "shell", input: { command: "make migrate" }, status: "running" },
      { id: "t2", kind: "tool", call: "c2", name: "shell", input: { command: "go test" }, status: "running" },
    ];
    const ask = { id: "per_1", call: "c1", kind: "permission", title: "shell" } as AttentionItem;
    const entries = buildAssistantTimeline({
      parts,
      turnText: "",
      stopped: new Map(),
      cutShort: false,
      surfaces: [],
      panels: [],
      attentionItems: [ask],
    });
    expect(entries.map((e) => (e.kind === "step" ? (e.step.waitsFor ?? "runs") : e.kind))).toEqual(["permission", "attention", "runs"]);
  });

  it("keeps running non-shell tools clustered with active preview while streaming", () => {
    const parts: ConversationPart[] = [
      { id: "t1", kind: "tool", name: "read", path: "/w/a.ts", status: "completed" },
      { id: "t2", kind: "tool", name: "read", path: "/w/b.ts", status: "running" },
    ];
    const entries = buildAssistantTimeline({
      parts,
      turnText: "",
      stopped: new Map(),
      cutShort: false,
      surfaces: [],
      panels: [],
      attentionItems: [],
    });
    expect(entries).toHaveLength(1);
    const cluster = entries[0];
    if (cluster.kind !== "cluster") throw new Error("expected cluster");
    expect(cluster.summary.activeStep?.part.id).toBe("t2");
    expect(stepPreviewLabel(cluster.summary.activeStep!.part, "/w")).toBe("read b.ts");
  });

  it("keeps single standalone steps unclustered and anchors call-attached surfaces outside clusters", () => {
    const surface: GeneratedSurfaceEntry = {
      id: "s1",
      session: "oc~1",
      message: "m1",
      call: "c1",
      kind: "table",
      title: "결과",
      fallback: "표",
      state: "ready",
      created: 1,
    };
    const parts: ConversationPart[] = [
      { id: "t1", kind: "tool", call: "c1", name: "ez_surface", status: "completed" },
      { id: "t2", kind: "tool", call: "c2", name: "bash", status: "completed", input: { command: "echo hi" } },
    ];
    const entries = buildAssistantTimeline({
      parts,
      turnText: "",
      stopped: new Map(),
      cutShort: false,
      surfaces: [surface],
      panels: [],
      attentionItems: [],
    });
    expect(entries.map((e) => e.kind)).toEqual(["step", "surface", "step"]);
  });
});
