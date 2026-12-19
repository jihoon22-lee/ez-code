import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { SessionTreeBody } from "./SessionTreeModal";

describe("SessionTreeBody", () => {
  it("keeps the tree readable without a branch action for a read-only review", () => {
    const html = renderToStaticMarkup(
      <SessionTreeBody
        loading={false}
        error=""
        branchingId=""
        data={{
          supported: true,
          protocol: "omp-acp",
          nodes: [{ id: "s", type: "message", role: "assistant", preview: "review result", onBranch: true }],
        }}
      />,
    );
    expect(html).toContain("review result");
    expect(html).not.toContain("여기서 분기");
  });

  it("renders JSONL tree nodes with active leaf and branch action", () => {
    const html = renderToStaticMarkup(
      <SessionTreeBody
        loading={false}
        error=""
        branchingId=""
        onBranch={() => {}}
        data={{
          supported: true,
          protocol: "pi-rpc",
          activeLeafId: "a1",
          nodes: [
            { id: "u1", type: "message", role: "user", preview: "Check tests", timestamp: 1797523202000, onBranch: true },
            { id: "a1", parentId: "u1", type: "message", role: "assistant", preview: "All green", model: "pics/PICS LLM", timestamp: 1797523203000, onBranch: true },
            { id: "a0", parentId: "u1", type: "message", role: "assistant", preview: "Old branch", onBranch: false },
          ],
        }}
      />,
    );
    expect(html).toContain("Check tests");
    expect(html).toContain("All green");
    expect(html).toContain("현재 끝점");
    expect(html).toContain("이전 분기");
    expect(html).toContain("여기서 분기");
  });
});
