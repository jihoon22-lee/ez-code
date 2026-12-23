import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { rememberChoice, rememberedChoice, settleChoice } from "./session-choice";
import type { Project, Provider } from "./types";

const project = (more: Partial<Project> = {}) =>
  ({ id: "p1", workspaces: [{ id: "w1" }, { id: "w2" }], ...more }) as Project;
const provider = (id: string, more: Partial<Provider> = {}) =>
  ({ id, models: ["a/one", "a/two"], agents: ["build", "plan"], variants: { "a/two": ["low", "high"] }, ...more }) as Provider;

beforeEach(() => {
  const kept = new Map<string, string>();
  vi.stubGlobal("window", { localStorage: { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v) } });
});
afterEach(() => vi.unstubAllGlobals());

describe("what a new session is opened with", () => {
  it("starts from the first that is offered", () => {
    expect(settleChoice(project(), [provider("oc")], {})).toEqual({ workspace: "w1", provider: "oc", model: "a/one", agent: "build", variant: "" });
    expect(settleChoice(project(), [], {})).toEqual({ workspace: "w1", provider: "", model: "", agent: "", variant: "" });
  });

  it("goes back to what was used last, unless the Project has a default", () => {
    rememberChoice("p1", { workspace: "w2", provider: "pi", model: "a/two", agent: "plan", variant: "high" });
    const both = [provider("oc", { defaultModel: "a/one" }), provider("pi")];
    expect(settleChoice(project(), both, {})).toEqual({ workspace: "w2", provider: "pi", model: "a/two", agent: "plan", variant: "high" });
    expect(settleChoice(project({ defaultProvider: "oc", defaultModel: "a/one", defaultAgent: "build" }), both, {})).toEqual({
      workspace: "w2", provider: "oc", model: "a/one", agent: "build", variant: "",
    });
    // The one used last is stopped.
    expect(settleChoice(project(), [both[0]], {}).provider).toBe("oc");
  });

  it("keeps what the user picked while it is offered", () => {
    rememberChoice("p1", { workspace: "w1", provider: "oc", model: "a/two", agent: "build", variant: "high" });
    const both = [provider("oc"), provider("pi", { models: ["b/three"], agents: ["code"], variants: {} })];
    expect(settleChoice(project(), both, { variant: "" }).variant).toBe("");
    expect(settleChoice(project(), both, { variant: "low" }).variant).toBe("low");
    expect(settleChoice(project(), both, { provider: "pi", model: "a/two", variant: "low" })).toMatchObject({ provider: "pi", model: "b/three", agent: "code", variant: "" });
  });

  it("reads nothing from a value that is broken", () => {
    window.localStorage.setItem("ez.create:p1", "{");
    expect(rememberedChoice("p1")).toEqual({});
    window.localStorage.setItem("ez.create:p1", '{"id":3,"model":"a/one"}');
    expect(rememberedChoice("p1")).toMatchObject({ provider: undefined, model: "a/one" });
    window.localStorage.setItem("ez.create:p1", "null");
    expect(rememberedChoice("p1").provider).toBeUndefined();
  });
});
