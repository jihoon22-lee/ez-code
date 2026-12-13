import { describe, expect, it } from "vitest";
import { closesOverlay } from "./overlay";

/** A stand-in for an element: `closest` matches when one of `inside` is in the selector list. */
const el = (...inside: string[]) => ({
  closest: (selector: string) => (selector.split(",").some((s) => inside.includes(s.trim())) ? {} : null),
});
const key = (k: string, extra: Partial<Parameters<typeof closesOverlay>[0]> = {}) => ({
  key: k,
  defaultPrevented: false,
  target: el(),
  ...extra,
});

describe("closesOverlay", () => {
  it("closes on an Escape nothing else took", () => {
    expect(closesOverlay(key("Escape"))).toBe(true);
    expect(closesOverlay(key("Escape", { target: null }))).toBe(true);
  });

  it("ignores other keys", () => {
    expect(closesOverlay(key("Enter"))).toBe(false);
    expect(closesOverlay(key("Esc"))).toBe(false);
  });

  it("leaves an Escape that a menu or dialog inside already handled", () => {
    expect(closesOverlay(key("Escape", { defaultPrevented: true }))).toBe(false);
  });

  it("leaves an Escape that ends an IME composition", () => {
    expect(closesOverlay(key("Escape", { isComposing: true }))).toBe(false);
  });

  it("leaves Escape to a terminal or a code editor", () => {
    expect(closesOverlay(key("Escape", { target: el(".xterm") }))).toBe(false);
    expect(closesOverlay(key("Escape", { target: el(".cm-editor") }))).toBe(false);
  });
});
