import { expect, it } from "vitest";
import { createStepChoices, StepChoices } from "./step-choices";

it("keeps the steps of an open line together until it is closed", () => {
  const choices = new StepChoices();
  expect(choices.opened("group:a")).toBeUndefined();
  choices.set("group:a", true, ["a", "c"]);
  expect(choices.opened("group:a")).toBe(true);
  expect([choices.begins("a"), choices.begins("c"), choices.ends("a"), choices.ends("c")]).toEqual([true, false, false, true]);
  choices.set("group:a", false, ["a", "c"]);
  expect(choices.opened("group:a")).toBe(false);
  expect([choices.begins("a"), choices.ends("c")]).toEqual([false, false]);
});

it("holds nothing for a line inside an open group", () => {
  const choices = new StepChoices();
  choices.set("b", true);
  expect(choices.opened("b")).toBe(true);
  expect([choices.begins("b"), choices.ends("b")]).toEqual([false, false]);
});

it("are still there when the pane comes back to a session", () => {
  const choicesOf = createStepChoices();
  choicesOf("a").set("line", true);
  expect(choicesOf("b").opened("line")).toBeUndefined();
  expect(choicesOf("a").opened("line")).toBe(true);
});
