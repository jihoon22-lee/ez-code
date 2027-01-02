import { describe, expect, it } from "vitest";
import { changeSettings, emptySettings, reviewSettings, settingsForm, type Settings } from "./project-settings-draft";

const now: Settings = { name: "팀 노트", favorite: false, defaultProvider: "fixture", defaultModel: "mock/one", defaultAgent: "build" };
const switched = { defaultProvider: "other", defaultModel: "", defaultAgent: "" };

it("sends a change with the value it was made on, and nothing once it is taken back", () => {
  const draft = changeSettings(emptySettings, now, { name: "새 이름" });
  expect(settingsForm(draft, now)).toMatchObject({ body: { name: "새 이름", expected: { name: "팀 노트" } }, conflicts: [], dirty: true });
  expect(changeSettings(draft, now, { name: "팀 노트" })).toEqual(emptySettings);
});

it("says which Provider a model was chosen for", () => {
  const draft = changeSettings(emptySettings, now, { defaultModel: "mock/two" });
  expect(settingsForm(draft, now).body).toEqual({ defaultModel: "mock/two", expected: { defaultProvider: "fixture", defaultModel: "mock/one" } });
});

describe("another Provider", () => {
  const bare = { ...now, defaultModel: "", defaultAgent: "" };
  const draft = changeSettings(emptySettings, bare, switched);

  it("takes the model and the mode away, and says so even where none was set", () => {
    expect(settingsForm(draft, bare).body).toEqual({ ...switched, expected: { defaultProvider: "fixture", defaultModel: "", defaultAgent: "" } });
  });

  it("asks where another window has set a model meanwhile, and then goes or stays with all three", () => {
    const there = { ...bare, defaultModel: "mock/two" };
    expect(settingsForm(draft, there).conflicts).toEqual(["defaultModel"]);
    expect(settingsForm(reviewSettings(draft, there, true), there).body).toEqual({ ...switched, expected: { defaultProvider: "fixture", defaultModel: "mock/two", defaultAgent: "" } });
    expect(reviewSettings(draft, there, false)).toEqual(emptySettings);
  });
});

describe("a model, after another window has chosen another Provider", () => {
  const there = { ...now, defaultProvider: "other", defaultModel: "other/model", defaultAgent: "plan" };
  const draft = changeSettings(emptySettings, now, { defaultModel: "mock/two" });

  it("still shows with its own Provider, and without the mode of the other", () => {
    const { conflicts, values } = settingsForm(draft, there);
    expect(conflicts).toContain("defaultProvider");
    expect(values).toEqual({ ...now, defaultModel: "mock/two", defaultAgent: "" });
  });

  it("brings its own Provider back, or is given up", () => {
    expect(settingsForm(reviewSettings(draft, there, true), there)).toMatchObject({
      conflicts: [],
      body: {
        defaultProvider: "fixture", defaultModel: "mock/two", defaultAgent: "",
        expected: { defaultProvider: "other", defaultModel: "other/model", defaultAgent: "plan" },
      },
    });
    expect(reviewSettings(draft, there, false)).toEqual(emptySettings);
  });
});
