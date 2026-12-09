import { describe, expect, it } from "vitest";
import { primaryFamily } from "./terminal-font";

describe("primaryFamily", () => {
  it("takes the first family of the list", () => {
    expect(primaryFamily('"JetBrains Mono Variable", "JetBrains Mono", monospace')).toBe('"JetBrains Mono Variable"');
    expect(primaryFamily("monospace")).toBe("monospace");
    expect(primaryFamily("")).toBe("monospace");
  });
});
