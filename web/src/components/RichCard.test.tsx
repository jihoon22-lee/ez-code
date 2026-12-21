// @vitest-environment happy-dom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it } from "vitest";
import type { GeneratedSurfaceEntry } from "../lib/types";
import { RichCard } from "./RichCard";

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let container: HTMLDivElement | null = null;
let root: ReturnType<typeof createRoot> | null = null;

afterEach(() => {
  if (root) {
    act(() => root!.unmount());
    root = null;
  }
  container?.remove();
  container = null;
});

function mountCard(entry: GeneratedSurfaceEntry, inline = false) {
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
  act(() => {
    root!.render(<RichCard entry={entry} workspaceId="ws1" inline={inline} />);
  });
  return container;
}

describe("RichCard extended A2UI blocks", () => {
  it("renders findings, workflow steps, SVG bar/line/pie/series charts, inline diff, tabs and details", () => {
    const entry: GeneratedSurfaceEntry = {
      id: "s1",
      session: "oc~1",
      message: "m1",
      kind: "panel",
      title: "리뷰 & 지표 대시보드",
      fallback: "요약",
      state: "ready",
      created: 1,
      document: {
        kind: "panel",
        title: "리뷰 & 지표 대시보드",
        fallback: "요약",
        blocks: [
          {
            kind: "finding",
            label: "재시도 시 페이로드 누락",
            severity: "high",
            tone: "bad",
            path: "internal/ade/queue.go",
            line: 88,
            text: "requeue가 ID만 넘깁니다.",
            fix: "payload도 함께 전달하세요.",
          },
          {
            kind: "workflow",
            label: "배포 파이프라인",
            steps: [
              { title: "빌드", status: "done" },
              { title: "검증", detail: "CI 진행 중", status: "running" },
            ],
          },
          { kind: "bar", label: "지연 시간", points: [{ label: "p50", value: 12 }, { label: "p95", value: 28 }] },
          { kind: "line", label: "추이", points: [{ label: "D1", value: 10 }, { label: "D2", value: 22 }] },
          { kind: "pie", label: "비율", points: [{ label: "성공", value: 90 }, { label: "실패", value: 10 }] },
          { kind: "series", label: "비교", labels: ["W1", "W2"], unit: "ms", series: [{ label: "전", values: [50, 45] }, { label: "후", values: [18, 16] }] },
          { kind: "diff", label: "핵심 패치", path: "src/app.ts", code: "@@ -1 +1 @@\n-old\n+new" },
          {
            kind: "tabs",
            label: "세부 탭",
            tabs: [
              { label: "첫째", blocks: [{ kind: "markdown", label: "노트", text: "**강조된** 본문" }] },
              { label: "둘째", blocks: [{ kind: "metric", label: "점수", text: "98", tone: "good" }] },
            ],
          },
          {
            kind: "details",
            label: "추가 세부 정보",
            blocks: [{ kind: "text", label: "숨겨진 항목", text: "펼쳐서 보기" }],
          },
        ],
      },
    };

    const el = mountCard(entry, true);
    expect(el.querySelector('[data-a2ui-block="finding"]')?.textContent).toContain("HIGH");
    expect(el.querySelector('[data-a2ui-block="finding"]')?.textContent).toContain("internal/ade/queue.go:88");
    expect(el.querySelector('[data-a2ui-block="finding"]')?.textContent).toContain("payload도 함께 전달하세요.");
    expect(el.querySelector('[data-a2ui-block="workflow"]')?.textContent).toContain("CI 진행 중");
    expect(el.querySelector('[data-a2ui-chart="bar"] svg')).not.toBeNull();
    expect(el.querySelector('[data-a2ui-chart="line"] svg')).not.toBeNull();
    expect(el.querySelector('[data-a2ui-chart="pie"] svg')).not.toBeNull();
    expect(el.querySelector('[data-a2ui-chart="series"] svg')).not.toBeNull();
    expect(el.querySelector('[data-a2ui-block="diff"]')?.textContent).toContain("+new");

    // Tab switching
    const tabs = el.querySelectorAll('[role="tab"]');
    expect(tabs).toHaveLength(2);
    expect(el.textContent).toContain("강조된");
    act(() => (tabs[1] as HTMLButtonElement).click());
    expect(el.textContent).toContain("98");

    // Details toggle
    const detailsBtn = el.querySelector('[data-a2ui-block="details"] button') as HTMLButtonElement;
    expect(el.textContent).not.toContain("펼쳐서 보기");
    act(() => detailsBtn.click());
    expect(el.textContent).toContain("펼쳐서 보기");
  });

  it("supports client-side sorting and filtering on table surfaces", () => {
    const entry: GeneratedSurfaceEntry = {
      id: "t1",
      session: "oc~1",
      message: "m1",
      kind: "table",
      title: "API 응답 시간",
      fallback: "표",
      state: "ready",
      created: 1,
      document: {
        kind: "table",
        title: "API 응답 시간",
        fallback: "표",
        columns: ["이름", "p95"],
        rows: [
          ["Alpha", "30"],
          ["Beta", "5"],
          ["Gamma", "100"],
          ["Delta", "12"],
          ["Epsilon", "40"],
          ["Zeta", "2"],
        ],
      },
    };
    const el = mountCard(entry);
    const sortBtns = el.querySelectorAll("thead button");
    // Sort by numeric p95 ascending -> Zeta (2) first
    act(() => (sortBtns[1] as HTMLButtonElement).click());
    const firstRow = el.querySelector("tbody tr");
    expect(firstRow?.textContent).toContain("Zeta");

    // Sort descending -> Gamma (100) first
    act(() => (sortBtns[1] as HTMLButtonElement).click());
    expect(el.querySelector("tbody tr")?.textContent).toContain("Gamma");

    // Filter input appears for >= 6 rows
    const filter = el.querySelector('input[type="search"]') as HTMLInputElement;
    expect(filter).not.toBeNull();
  });
});
