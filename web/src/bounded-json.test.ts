import { describe, expect, it } from "vitest";
import { boundedJSON } from "./bounded-json";

describe("decoded response budget", () => {
  it("keeps valid values and their original identity", () => {
    const fixture = { rows: [["one", "two"], ["three", "four"]] };
    expect(boundedJSON(fixture, { collection: 2, values: 8, depth: 3 })).toBe(fixture);
  });

  it("checks each nested collection before visiting its children", () => {
    const row = ["one", "two", "three"];
    Object.defineProperty(row, 0, { get: () => { throw Error("visited row"); } });
    expect(() => boundedJSON({ rows: row }, { collection: 2 })).toThrow("응답 항목이 너무 많습니다.");
  });

  it("bounds nested objects and the total visited values", () => {
    const fixture = { rows: [{ title: "one" }, { title: "two" }] };
    expect(() => boundedJSON(fixture, { values: 4 })).toThrow("응답 구조가 너무 큽니다.");
    expect(() => boundedJSON(fixture, { depth: 2 })).toThrow("응답 구조가 너무 큽니다.");
  });
});
