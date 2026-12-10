import { describe, expect, it } from "vitest";
import { isChunkLoadError } from "./chunk-error";

describe("isChunkLoadError", () => {
  it.each([
    ["TypeError", "Failed to fetch dynamically imported module: https://x/assets/a.js"],
    ["TypeError", "error loading dynamically imported module: https://x/assets/a.js"],
    ["TypeError", "Importing a module script failed."],
    ["ChunkLoadError", "Loading chunk 12 failed."],
    ["Error", "Unable to preload CSS for /assets/a.css"],
  ])("recognises %s: %s", (name, message) => {
    const err = new Error(message);
    err.name = name;
    expect(isChunkLoadError(err)).toBe(true);
  });

  it("does not treat an ordinary render error or an unrelated failed fetch as a missing chunk", () => {
    expect(isChunkLoadError(new TypeError("Cannot read properties of undefined (reading 'x')"))).toBe(false);
    expect(isChunkLoadError(new Error("Failed to fetch"))).toBe(false);
  });
});
