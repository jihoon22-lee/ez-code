// @vitest-environment happy-dom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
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

function mount(entry: GeneratedSurfaceEntry, onInlineAction?: (ev: { mode: "send" | "prefill"; text: string }) => void) {
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
  act(() => {
    root!.render(<RichCard entry={entry} workspaceId="ws1" inline onInlineAction={onInlineAction} />);
  });
  return container;
}

describe("RichCard Tier B reactive state & interactive blocks", () => {
  it("recomputes metric and progress live from slider, choice, toggle, and editable_table", () => {
    const entry: GeneratedSurfaceEntry = {
      id: "calc-1",
      session: "",
      message: "",
      kind: "panel",
      title: "실시간 비용 계산기",
      fallback: "견적",
      state: "ready",
      created: 0,
      document: {
        kind: "panel",
        title: "실시간 비용 계산기",
        fallback: "견적",
        state: {
          seats: 10,
          plan: "Pro",
          annual: false,
          rows: [
            { item: "Storage", cost: 20 },
            { item: "Bandwidth", cost: 30 },
          ],
        },
        blocks: [
          { kind: "choice", label: "요금제", bind: "plan", options: ["Basic", "Pro"] },
          { kind: "slider", label: "좌석 수", bind: "seats", min: 1, max: 50, step: 1, unit: "석" },
          { kind: "toggle", label: "연간 결제", bind: "annual", text: "20% 할인" },
          { kind: "editable_table", label: "추가 항목", bind: "rows", keys: ["item", "cost"] },
          { kind: "metric", label: "구독 합계", expr: "fmt($seats * ($plan == 'Pro' ? 29 : 12) * ($annual ? 0.8 : 1))" },
          { kind: "metric", label: "항목 합계", expr: "fmt(sum($rows, 'cost'))" },
          { kind: "progress", label: "사용률", expr: "clamp($seats * 2, 0, 100)" },
        ],
      },
    };

    const el = mount(entry);
    const metrics = () => [...el.querySelectorAll('[data-a2ui-block="metric"]')].map((n) => n.textContent ?? "");
    expect(metrics()[0]).toContain("290");
    expect(metrics()[1]).toContain("50");
    expect(el.querySelector('[data-a2ui-block="progress"]')?.textContent).toContain("20%");

    // Switch plan to Basic -> 10 * 12 = 120
    const basicBtn = [...el.querySelectorAll('[data-a2ui-block="choice"] button')].find((b) => b.textContent === "Basic") as HTMLButtonElement;
    act(() => basicBtn.click());
    expect(metrics()[0]).toContain("120");

    // Toggle annual discount -> 120 * 0.8 = 96
    const checkbox = el.querySelector('[data-a2ui-block="toggle"] input[type="checkbox"]') as HTMLInputElement;
    act(() => checkbox.click());
    expect(metrics()[0]).toContain("96");

    // Add a row in editable_table
    const addBtn = [...el.querySelectorAll('[data-a2ui-block="editable_table"] button')].find((b) => b.textContent?.includes("행 추가")) as HTMLButtonElement;
    act(() => addBtn.click());
    expect(el.querySelectorAll('[data-a2ui-block="editable_table"] tbody tr')).toHaveLength(3);
  });

  it("supports Plan approval, Decision weight ranking, and send/queue/prefill action routing", () => {
    const onAction = vi.fn();
    const entry: GeneratedSurfaceEntry = {
      id: "decision-1",
      session: "",
      message: "",
      kind: "panel",
      title: "설계 결정 및 실행 계획",
      fallback: "결정",
      state: "ready",
      created: 0,
      document: {
        kind: "panel",
        title: "설계 결정 및 실행 계획",
        fallback: "결정",
        blocks: [
          {
            kind: "decision",
            label: "큐 선택",
            criteria: ["처리량", "운영비"],
            decisionOptions: [
              { name: "pg-boss", scores: [3, 5], pros: ["Postgres 재사용"] },
              { name: "BullMQ", scores: [5, 2], cons: ["Redis 필요"] },
            ],
          },
          {
            kind: "plan",
            label: "구현 계획",
            planSteps: [{ title: "마이그레이션 추가", files: ["db/001.sql"], risk: "low", estimate: "1h" }],
          },
        ],
        actions: [
          { id: "optA", label: "로깅 포함", mode: "queue", text: "감사 로깅 포함" },
          { id: "go", label: "바로 진행", mode: "send", text: "진행해 주세요", variant: "primary" },
          { id: "edit", label: "초안 수정", mode: "prefill", text: "수정 요청: " },
        ],
      },
    };

    const el = mount(entry, onAction);
    // Decision initially ranks pg-boss first ((3*3+5*3)/6 = 4.0 vs (5*3+2*3)/6 = 3.5)
    expect(el.querySelector('[data-a2ui-block="decision"]')?.textContent).toContain("1위: pg-boss");

    // Queue an action, then press send -> combines queued + send text in one dispatch
    act(() => (el.querySelector('[data-a2ui-action="optA"]') as HTMLButtonElement).click());
    expect(el.querySelector("[data-a2ui-queued]")?.textContent).toContain("선택 누적 (1)");
    act(() => (el.querySelector('[data-a2ui-action="go"]') as HTMLButtonElement).click());
    expect(onAction).toHaveBeenCalledWith({ mode: "send", text: "감사 로깅 포함\n진행해 주세요" });

    // Prefill action
    act(() => (el.querySelector('[data-a2ui-action="edit"]') as HTMLButtonElement).click());
    expect(onAction).toHaveBeenCalledWith({ mode: "prefill", text: "수정 요청: " });

    // Plan approve
    const approveBtn = [...el.querySelectorAll('[data-a2ui-block="plan"] button')].find((b) => b.textContent?.includes("계획 승인")) as HTMLButtonElement;
    act(() => approveBtn.click());
    expect(onAction).toHaveBeenCalledWith({ mode: "send", text: "[계획 승인] 구현 계획" });
  });
});
