// @vitest-environment happy-dom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it } from "vitest";
import { groupMessagesIntoTurns } from "../lib/turn-grouping";
import type { Message } from "../lib/types";
import { MessageTurn } from "./MessageTurn";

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

function mountTurn(message: Message, streaming = false) {
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
  const turn = groupMessagesIntoTurns([message])[0]!;
  act(() => {
    root!.render(
      <MessageTurn
        turn={turn}
        assistantLabel="어시스턴트"
        workspaceId="ws1"
        workspaceDir="/repo"
        surfaces={[]}
        attentionItems={[]}
        streaming={streaming}
        onSurfaceUpdated={() => {}}
      />,
    );
  });
  return container;
}

describe("ToolClusterCard two-level expansion UX", () => {
  it("groups consecutive tools even while streaming and supports cluster -> individual tool expansion", () => {
    const msg: Message = {
      id: "a1",
      role: "assistant",
      text: "코드 검토를 마쳤습니다.",
      parts: [
        { id: "r1", kind: "reasoning", detail: "먼저 관련 파일을 읽는다", status: "completed" },
        { id: "t1", kind: "tool", name: "read_file", path: "/repo/src/main.go", status: "completed", output: "package main", durationMs: 40 },
        {
          id: "t2",
          kind: "tool",
          name: "edit_file",
          path: "/repo/src/main.go",
          diff: "--- a/src/main.go\n+++ b/src/main.go\n@@ -1 +1,2 @@\n-old\n+new\n+added",
          status: "completed",
          durationMs: 120,
        },
        { id: "txt", kind: "text", start: 0, end: 13 },
      ],
    };

    const el = mountTurn(msg, true);
    const cluster = el.querySelector("[data-tool-cluster]");
    expect(cluster).not.toBeNull();
    expect(cluster?.getAttribute("data-tool-cluster-count")).toBe("3");
    expect(cluster?.textContent).toContain("작업 과정 3단계");
    expect(cluster?.textContent).toContain("생각");
    expect(cluster?.textContent).toContain("읽기 1");
    expect(cluster?.textContent).toContain("수정 1");
    expect(cluster?.textContent).toContain("+2");
    expect(cluster?.textContent).toContain("-1");

    // Collapsed by default: individual rows are not rendered yet.
    expect(el.querySelector("[data-tool-cluster-items]")).toBeNull();

    // Level 1 expand: click cluster header -> shows 3 compact collapsed rows.
    const headerBtn = cluster!.querySelector("button")!;
    act(() => headerBtn.click());
    const items = el.querySelector("[data-tool-cluster-items]");
    expect(items).not.toBeNull();
    const toolCards = items!.querySelectorAll("[data-tool-card]");
    expect(toolCards).toHaveLength(2);
    // Individual rows start collapsed (diff body not shown until level-2 click).
    expect(items!.textContent).not.toContain("+added");

    // Level 2 expand: click edit tool row -> reveals its diff only.
    const editRowBtn = toolCards[1]!.querySelector("button")!;
    act(() => editRowBtn.click());
    expect(toolCards[1]!.textContent).toContain("+added");
    expect(toolCards[0]!.textContent).not.toContain("package main");
  });

  it("extracts running shell and failed tool outside clusters", () => {
    const msg: Message = {
      id: "a2",
      role: "assistant",
      text: "",
      parts: [
        { id: "t1", kind: "tool", name: "read", path: "/repo/a.ts", status: "completed" },
        { id: "t2", kind: "tool", name: "read", path: "/repo/b.ts", status: "completed" },
        { id: "t3", kind: "tool", call: "sh1", name: "bash", input: { command: "go test ./..." }, status: "running", output: "running tests..." },
        { id: "t4", kind: "tool", call: "er1", name: "bash", input: { command: "false" }, status: "error", error: "exit status 1" },
      ],
    };

    const el = mountTurn(msg, true);
    expect(el.querySelector('[data-tool-cluster-count="2"]')).not.toBeNull();
    const runningShell = el.querySelector('[data-tool-card][data-tool-shell="true"][data-tool-status="running"]');
    expect(runningShell).not.toBeNull();
    expect(runningShell?.textContent).toContain("running tests...");
    const errorCard = el.querySelector('[data-tool-card][data-tool-status="error"]');
    expect(errorCard).not.toBeNull();
    expect(errorCard?.textContent).toContain("exit status 1");
  });
});
