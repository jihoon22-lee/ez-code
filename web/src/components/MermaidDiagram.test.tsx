// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending } from "../../tests/component-fixture";
import { useUI } from "../store/ui-store";
import MermaidDiagram from "./MermaidDiagram";

// The bundled renderer is exercised by stream-render.pw.ts. Control only
// its completion here to expose pending, duplicate and out-of-order work.
const diagram = vi.hoisted(() => ({ initialize: vi.fn(), render: vi.fn() }));
vi.mock("mermaid", () => ({ default: diagram }));
const copy = vi.hoisted(() => vi.fn());
vi.mock("../lib/conversation-actions", async (original) => ({
  ...(await original<typeof import("../lib/conversation-actions")>()), writeClipboard: copy,
}));
const { click, render, get } = componentFixture();
const show = (source: string, incomplete = false) => render(<MermaidDiagram source={source} incomplete={incomplete} />);
const result = (source: string) => ({ svg: "<svg><text>" + source.replaceAll(">", "&gt;") + "</text></svg>" });
const visible = () => document.querySelector("[data-mermaid-svg]")?.textContent;
beforeEach(() => {
  diagram.initialize.mockClear();
  diagram.render.mockReset().mockImplementation(async (_: string, source: string) => result(source));
  useUI.setState({ theme: "dark" });
});

it("waits for a complete diagram and renders once for concurrent and repeated identical sources", async () => {
  const source = "flowchart LR\nX --> Y";
  await show(source, true);
  expect(get("[data-mermaid-diagram]").dataset.mermaidDiagram).toBe("loading");
  expect(diagram.render).not.toHaveBeenCalled();
  await render(<><MermaidDiagram source={source} /><MermaidDiagram source={source} /></>);
  await vi.waitFor(() => expect(document.querySelectorAll("[data-mermaid-svg]")).toHaveLength(2));
  expect(diagram.render).toHaveBeenCalledOnce();
  await render(null);
  await show(source);
  expect(visible()).toBe(source);
  expect(diagram.render).toHaveBeenCalledOnce();
});

it("does not show a previous chart during the next layout or accept a superseded answer", async () => {
  await show("before");
  await vi.waitFor(() => expect(visible()).toBe("before"));
  const delayed = pending<{ svg: string }>();
  diagram.render.mockReturnValueOnce(delayed.promise);
  try {
    await show("slow");
    expect(visible()).toBeUndefined();
    await show("after");
  } finally {
    await act(async () => { delayed.resolve(result("stale")); });
  }
  await vi.waitFor(() => expect(visible()).toBe("after"));
  await show("");
  expect(visible()).toBeUndefined();
});

it("keeps light and dark results separate and copies the source instead of its SVG", async () => {
  const source = "graph LR\nA-->B";
  await show(source);
  await vi.waitFor(() => expect(visible()).toBe(source));
  await act(async () => useUI.setState({ theme: "light" }));
  await vi.waitFor(() => expect(diagram.render).toHaveBeenCalledTimes(2));
  expect(diagram.initialize).toHaveBeenLastCalledWith(expect.objectContaining({ theme: "default", startOnLoad: false }));
  await act(async () => useUI.setState({ theme: "dark" }));
  expect(diagram.render).toHaveBeenCalledTimes(2);
  await click("원본");
  expect(get("pre").textContent).toBe(source);
  await click("다이어그램");
  expect(visible()).toBe(source);
  vi.useFakeTimers();
  copy.mockResolvedValueOnce(true);
  await click("복사");
  expect(copy).toHaveBeenLastCalledWith(source, "Mermaid 원본 복사");
  expect(document.body.textContent).toContain("복사됨");
  await act(async () => { vi.advanceTimersByTime(1500); });
  expect(document.body.textContent).not.toContain("복사됨");
});

it("gives the picture the name that stands above it, unless its source names it", async () => {
  const names = () => [...document.querySelectorAll("[data-mermaid-svg] svg")].map((svg) => svg.getAttribute("aria-label"));
  await render(<><MermaidDiagram source="named-1" title="결제 흐름" /><MermaidDiagram source="named-2" /></>);
  await vi.waitFor(() => expect(names()).toEqual(["결제 흐름", "다이어그램"]));
  // Its own title, which Mermaid ties to it. Shown anew after its source, the picture is named again.
  diagram.render.mockResolvedValueOnce({ svg: '<svg aria-labelledby="own"><title id="own">카드사 응답</title></svg>' });
  await show("named-3");
  await vi.waitFor(() => expect(names()).toEqual([null]));
  await show("named-2");
  await click("원본");
  expect(names()).toEqual([]);
  await click("다이어그램");
  expect(names()).toEqual(["다이어그램"]);
});

it("recovers after a render failure, including another attempt at the failed source", async () => {
  diagram.render.mockRejectedValueOnce(new Error("syntax"));
  await show("bad");
  await vi.waitFor(() => expect(document.body.textContent).toContain("다이어그램 구문 오류"));
  expect(get("pre").textContent).toBe("bad");
  await show("good");
  await vi.waitFor(() => expect(visible()).toBe("good"));
  await show("bad");
  await vi.waitFor(() => expect(visible()).toBe("bad"));
});

it("disposes a pending diagram without losing later work", async () => {
  const reply = pending<unknown>();
  diagram.render.mockReturnValueOnce(reply.promise);
  await show("abandoned");
  await vi.waitFor(() => expect(diagram.render).toHaveBeenCalledOnce());
  await render(null);
  await act(async () => { reply.resolve(result("gone")); });
  await show("still live");
  await vi.waitFor(() => expect(visible()).toBe("still live"));
});

it("evicts old large layouts by size even below the entry limit", async () => {
  const padding = "x".repeat(2200000);
  diagram.render.mockImplementation(async (_: string, source: string) => ({
    svg: '<svg data-fill="' + padding + '"><text>' + source + "</text></svg>",
  }));
  await show("large-a");
  await vi.waitFor(() => expect(visible()).toBe("large-a"));
  await show("large-b");
  await vi.waitFor(() => expect(visible()).toBe("large-b"));
  await show("large-a");
  await vi.waitFor(() => expect(visible()).toBe("large-a"));
  expect(diagram.render).toHaveBeenCalledTimes(3);
});
