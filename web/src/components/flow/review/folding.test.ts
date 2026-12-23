import { expect, it } from "vitest";
import { linesAtFirst } from "./folding";

const hunks = (...counts: number[]) => counts.map((n) => ({ lines: Array.from({ length: n }) }));

it("draws what a person would read, and folds the rest", () => {
  expect(linesAtFirst(hunks(10, 400, 3))).toEqual([10, 400, 3]);
  expect(linesAtFirst(hunks(5000, 20))).toEqual([200, 20]);
  expect(linesAtFirst(hunks(400, 400, 390, 30, 30, 30))).toEqual([400, 400, 390, 30, 0, 0]);
});
