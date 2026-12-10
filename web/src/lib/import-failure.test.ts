import { describe, expect, it } from "vitest";
import { importFailureText } from "./import-failure";

describe("importFailureText", () => {
  it("points a missing chunk at a reload", () => {
    const text = importFailureText(new TypeError("Failed to fetch dynamically imported module: /assets/a.js"));
    expect(text.reload).toBe(true);
    expect(text.detail).toContain("새로고침");
  });

  it("points anything else at the connection, and never says nothing", () => {
    for (const err of [new Error("boom"), "string", undefined]) {
      const text = importFailureText(err);
      expect(text.reload).toBe(false);
      expect(text.title).not.toBe("");
      expect(text.detail).toContain("다시 시도");
    }
  });
});
