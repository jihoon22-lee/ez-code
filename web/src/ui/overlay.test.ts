import { describe, expect, it } from "vitest";
import { closesOverlay, tabWrapTarget } from "./overlay";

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

describe("tabWrapTarget", () => {
  const overlay = "overlay";
  const items = ["a", "b", "c"];

  it("wraps from the last stop to the first and from the first back to the last", () => {
    expect(tabWrapTarget(items, "c", false, overlay)).toBe("a");
    expect(tabWrapTarget(items, "a", true, overlay)).toBe("c");
  });

  it("leaves a move between stops inside the overlay to the browser", () => {
    expect(tabWrapTarget(items, "a", false, overlay)).toBeNull();
    expect(tabWrapTarget(items, "b", false, overlay)).toBeNull();
    expect(tabWrapTarget(items, "c", true, overlay)).toBeNull();
  });

  it("keeps Shift+Tab from the overlay itself inside, and lets Tab enter the first stop", () => {
    expect(tabWrapTarget(items, overlay, true, overlay)).toBe("c");
    expect(tabWrapTarget(items, overlay, false, overlay)).toBeNull();
  });

  it("holds focus on the overlay when it has no stop (its content is still loading)", () => {
    expect(tabWrapTarget([], overlay, false, overlay)).toBe(overlay);
    expect(tabWrapTarget([], overlay, true, overlay)).toBe(overlay);
  });

  it("wraps a single stop onto itself", () => {
    expect(tabWrapTarget(["a"], "a", false, overlay)).toBe("a");
    expect(tabWrapTarget(["a"], "a", true, overlay)).toBe("a");
  });
});
