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

describe("inline card contents", () => {
  function read(content: unknown) {
    return parseInlineA2UIDocument(JSON.stringify(content));
  }
  function panel(blocks: unknown[], options = {}) {
    const result = read({ kind: "panel", title: "검토", blocks, ...options });
    expect(result.error).toBeUndefined();
    return result.document!;
  }
  const action = { id: "save", label: "저장", mode: "send", variant: "primary", text: "기록" };
  const check = { kind: "toggle", label: "선택", bind: "publish", text: "적용" };

  it("keeps the editable values, choices and actions bound to their own controls", () => {
    const state = {
      publish: true, tags: ["하나", "둘"], percent: 20,
      entries: [{ title: "계획", price: 125, due: null, sub: { items: [1] } }],
      "": 1,
    };
    const actions = [null, {}, action, { ...action, label: "다시" }, { id: "ask", label: " 제안 ", mode: "unknown", variant: "unknown" }];
    const slider = { kind: "slider", label: "비율", bind: "percent", min: 0, max: 100, step: 5, unit: "%" };
    const choice = { kind: "choice", label: "분류", bind: "tags", options: ["하나", "둘"], multiselect: true };
    const table = { kind: "editable_table", label: "세부", bind: "entries", keys: ["title", "price"] };
    const doc = panel([
      check, slider, { ...choice, options: ["하나", " 하나 ", "둘", null] }, { ...table, keys: ["title", "price", "title", ""] },
      { kind: "actions", label: "답변", actions: [action] },
    ], { actions, state, layout: "row" });
    expect(doc.actions).toEqual([action, { id: "ask", label: "제안" }]);
    expect(doc.layout).toBe("row");
    expect(doc.state).toEqual({
      publish: true, tags: ["하나", "둘"], percent: 20,
      entries: [{ title: "계획", price: 125, due: null, sub: { items: [] } }],
    });
    expect(doc.blocks).toEqual([check, slider, choice, table, { kind: "actions", label: "답변", actions: [action] }]);
  });

  it("keeps a readable workflow if no step can be drawn", () => {
    const step = { title: "단위 시험", status: "done", detail: "통과" };
    const flow = { kind: "workflow", label: "단계", text: "검사 진행 중" };
    const doc = panel([{ ...flow, steps: [1, null, {}, step, { title: " 배포 ", status: "?" }] }, { ...flow, steps: [{}] }, flow]);
    expect(doc.blocks).toEqual([{ ...flow, steps: [step, { title: "배포" }] }, flow, flow]);
  });

  it("keeps files, code and review locations in a two-level detail view", () => {
    const file = { kind: "file", label: "경로", path: "src/main.ts", line: 88 };
    const code = { kind: "code", label: "구현", code: "const n = 1", language: "ts" };
    const diff = { kind: "diff", label: "변경", path: file.path, code: "+const n = 1" };
    const diagram = { kind: "mermaid", label: "순서", text: "flowchart LR\nA --> B" };
    const details = { kind: "details", label: "상세", open: false, blocks: [file, code, diff, diagram] };
    const grid = { kind: "grid", label: "검사", columns: 2, blocks: [details] };
    const doc = panel([{ ...grid, blocks: [null, { ...details, blocks: [...details.blocks, grid, { kind: "tabs", label: "한도", tabs: [] }] }] }]);
    expect(doc.blocks).toEqual([grid]);
  });

  it("discards incomplete numbers without shifting valid chart values", () => {
    const item = { label: "이전", value: 0 };
    const charts = ["comparison", "bar", "line", "pie"].map(kind => ({ kind, label: "비교", points: [null, item, { ...item, value: -1 }] }));
    const group = { label: "저장", values: [0, 34] };
    const series = { kind: "series", label: "시간", labels: ["월", "화"], unit: "ms" };
    const progress = { kind: "progress", label: "완료" };
    const entry = { label: "확인", done: false };
    const doc = panel([
      ...charts, { ...series, series: [null, { ...group, values: [0] }, { ...group, values: [0, -1] }, group] },
      { ...progress, value: -5 }, { ...progress, value: 125 }, { ...progress, expr: " rate " },
      { kind: "checklist", label: "확인", items: [false, { ...entry, done: 1 }, entry] },
    ]);
    expect(doc.blocks).toEqual([
      ...charts.map(c => ({ ...c, points: [item] })), { ...series, series: [group] },
      { ...progress, value: 0 }, { ...progress, value: 100 }, { ...progress, expr: "rate" },
      { kind: "checklist", label: "확인", items: [entry] },
    ]);
  });

  it("requires two comparable options and preserves the plan's files and estimates", () => {
    const opt = { name: "기본", scores: [1, 5] };
    const alternative = { name: "변경", scores: [5, 2], pros: ["작음"], cons: ["느림"] };
    const decision = { kind: "decision", label: "선택", criteria: ["효율", "시간"], submitLabel: "결정" };
    const plan = { kind: "plan", label: "단계", submitLabel: "시작" };
    const step = { title: "검사", detail: "준비", files: ["web/src/main.tsx"], risk: "medium", estimate: "2h" };
    const doc = panel([
      { ...decision, decisionOptions: [null, {}, { ...opt, name: "" }, { ...opt, scores: [0, 6] }, opt, alternative] },
      { ...plan, planSteps: [false, {}, { ...step, files: ["", ...step.files] }, { title: "다음" }] },
    ]);
    expect(doc.blocks).toEqual([{ ...decision, decisionOptions: [opt, alternative] }, { ...plan, planSteps: [step, { title: "다음" }] }]);
    expect(read({ kind: "panel", title: "검사", blocks: [{ ...decision, decisionOptions: [opt, {}] }] }).error).toBeTruthy();
  });

  it("preserves the surrounding prose when a card is incomplete or given as a code example", () => {
    expect(splitInlineUISegments("")).toEqual([]);
    const example = ["~~~text", "```mermaid", "A --> B", "```", "~~~"];
    const live = [...example, "  ~~~~Mermaid", "graph LR", "~~~"].join("\r\n");
    const segments = splitInlineUISegments(live, true);
    expect(segments).toEqual([
      { kind: "markdown", text: example.join("\n") },
      { kind: "mermaid", incomplete: true, source: "graph LR\n~~~" },
    ]);
    expect(splitInlineUISegments(live)).toEqual([
      { kind: "markdown", text: [...example, "~~~~mermaid", "graph LR", "~~~"].join("\n") },
    ]);
    const final = live + "\n~~~~";
    const finished = splitInlineUISegments(final);
    expect(finished[1]).toEqual({ kind: "mermaid", source: "graph LR\n~~~" });
    expect(splitInlineUISegments(final)).toBe(finished);
    for (let i = 0; i < 128; i++) splitInlineUISegments(i + final);
    expect(splitInlineUISegments(final)).not.toBe(finished);
  });

  it("preserves column alignment, labelled review sections and unique form fields", () => {
    const table = read({
      kind: "table", title: " 지연 ", columns: ["이름", "ms"], rows: [false, ["짧음"], ["완료", 0], ["없음", null]], actions: [action],
    });
    expect(table.document).toEqual({
      kind: "table", title: "지연", fallback: "지연", columns: ["이름", "ms"], rows: [["완료", "0"], ["없음", ""]], actions: [action],
    });
    const section = { title: "변경", text: "문장" };
    expect(read({ kind: "review", title: "검토", sections: [false, {}, section], actions: [action] }).document)
      .toMatchObject({ sections: [section], actions: [action] });
    const first = { id: "limit", type: "number", label: "한도", required: false, min: 0, max: 30, step: 1 };
    const field = { id: "modes", label: "방식" };
    expect(read({
      kind: "form", title: "실행",
      fields: [null, { id: "skip", label: "" }, first, { ...first, id: "LIMIT" }, { ...field, options: ["직접", " ", 5, "자동"], step: 0 }],
    }).document?.fields).toEqual([first, { ...field, options: ["직접", "자동"] }]);
  });

  it("keeps neighbouring content when optional blocks are unusable", () => {
    const invalid = [
      { kind: "other" }, { kind: "file" }, { kind: "mermaid" }, { kind: "code", code: " " }, { kind: "progress", value: "10" },
      { kind: "checklist", items: [{}] }, { kind: "slider", bind: "n", min: 0, max: 0 }, { kind: "toggle", bind: "" },
      { kind: "choice", bind: "c", options: [" "] }, { kind: "editable_table", bind: "t", keys: [""] },
      { kind: "actions", actions: [{}] }, { kind: "plan", planSteps: [{}] }, { kind: "decision", criteria: [], decisionOptions: [] },
      { kind: "tabs", tabs: [null, { label: "", blocks: [check] }, { label: "x", blocks: [null] }] },
      { kind: "grid", blocks: [null] }, { kind: "series", labels: ["A"], series: [null] }, { kind: "bar", points: [{}] },
    ];
    const blocks = invalid.map(b => ({ ...b, label: "무효" }));
    expect(panel([...blocks, check]).blocks).toEqual([check]);
    expect(panel(blocks.map(({ kind }) => ({ kind, label: "빈 값" })).concat([{ kind: "badge", label: "완료" }])).blocks)
      .toEqual([{ kind: "badge", label: "완료", text: "" }]);
  });

  it("returns a readable error for oversized and empty documents of every kind", () => {
    expect(parseInlineA2UIDocument(" ".repeat(65537)).error).toContain("64KB");
    for (const invalid of [
      [], {}, { kind: "panel" }, { kind: "table" }, { kind: "review" }, { kind: "form" },
      { kind: "table", columns: [""], rows: [["a"]] }, { kind: "table", columns: ["a"], rows: [[]] },
      { kind: "review", sections: [{}] }, { kind: "form", fields: [{}] },
    ]) {
      const result = read(Array.isArray(invalid) ? invalid : { title: "검사", ...invalid });
      expect(result.document).toBeUndefined();
      expect(result.error).toBeTruthy();
    }
  });
});
