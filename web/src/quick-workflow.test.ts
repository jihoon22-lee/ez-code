import { describe, expect, it } from "vitest";
import { availableTargets, fitContext, quickDraft } from "./quick-workflow";
import type { Provider, Session } from "./state";
const source = {
  key: "source-key",
  provider: "one",
  workspace: "work",
  project: "project",
  agent: "build",
  model: "local/model",
} as Session;
const provider = (id: string, review: boolean) =>
  ({
    id,
    models: ["local/model"],
    agents: ["build"],
    health: { process: true, api: true, stream: true },
    lifecycle: "running",
    capabilities: { scopedReview: { available: review } },
  }) as Provider;
const providers = [
  provider("one", true),
  provider("two", true),
  provider("three", false),
];
describe("session collaboration shortcuts", () => {
  it("uses the original user turn and a different verified provider", () => {
    const { draft } = quickDraft("ask", source, providers, [
      { id: "u", role: "user", text: "같은 질문" },
      { id: "a", role: "assistant", text: "응답" },
    ]);
    expect(draft.goal).toBe("같은 질문");
    expect(draft.steps).toEqual([
      {
        provider: "two",
        workspace: "work",
        model: "local/model",
        agent: "build",
      },
    ]);
    expect(draft.summary).toBe("");
  });
  it("builds independent read-only review nodes only for capable providers", () => {
    const { nodes } = quickDraft("parallel", source, providers, []);
    expect(nodes.map((n) => [n.provider, n.mode, n.after])).toEqual([
      ["one", "review", []],
      ["two", "review", []],
    ]);
    expect(
      availableTargets("review", source, providers).map((p) => p.id),
    ).toEqual(["two"]);
  });
  it("requires a distinct model when asking the same Provider",()=>{
    const shared={...providers[0],models:["local/model","local/other"]};
    const {draft}=quickDraft("ask",source,[shared],[]);
    expect(draft.steps[0]).toMatchObject({provider:source.provider,model:"local/other",workspace:source.workspace});
  });
  it("clips shared Unicode context on a complete character", () => {
    const value = fitContext("한🙂".repeat(700), 900);
    expect(new TextEncoder().encode(value).length).toBeLessThanOrEqual(900);
    expect(value.endsWith("…")).toBe(true);
    expect(value).not.toContain("�");
  });
});
