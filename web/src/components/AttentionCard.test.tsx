import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { AttentionItem } from "../lib/types";
import { AttentionCard } from "./AttentionCard";

function form(patch: Partial<AttentionItem> = {}): AttentionItem {
  return {
    id: "frm_1",
    kind: "form",
    session: "pv~s1",
    native: "s1",
    project: "a",
    workspace: "w1",
    provider: "pv",
    epoch: "e1",
    version: "v1",
    status: "pending",
    since: 1,
    title: "MCP 서버 ‘probe’의 입력 요청",
    prompt: "Which environment?\nstaging or live",
    resources: [],
    decisions: ["answer", "reject"],
    fields: [{ key: "env", type: "string", title: "Environment", required: true } as AttentionItem["fields"][number]],
    ...patch,
  };
}

describe("a request of an MCP server", () => {
  it("shows what the server asks", () => {
    const html = renderToStaticMarkup(<AttentionCard item={form()} inline />);
    expect(html).toContain("MCP 서버 ‘probe’의 입력 요청");
    expect(html).toContain("Which environment?\nstaging or live");
    expect(html).toContain("Environment");
    expect(html).not.toContain("다른 세션의 요청일 수 있습니다");
  });

  it("says when the session is not certain", () => {
    expect(renderToStaticMarkup(<AttentionCard item={form({ unsure: true })} inline />)).toContain("다른 세션의 요청일 수 있습니다");
  });
});
