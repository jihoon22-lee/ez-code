import { describe, expect, test } from "vitest";
import { isImeEnter } from "./shortcuts";

describe("isImeEnter", () => {
  test("a key that is part of an IME composition is recognised however the browser marks it", () => {
    // React's synthetic event: the flag is on the native event.
    expect(isImeEnter({ nativeEvent: { isComposing: true } })).toBe(true);
    // A DOM KeyboardEvent.
    expect(isImeEnter({ isComposing: true })).toBe(true);
    // Safari: the Enter that commits a syllable reports isComposing false and keyCode 229.
    expect(isImeEnter({ isComposing: false, keyCode: 229, nativeEvent: { isComposing: false } })).toBe(true);
  });

  test("an ordinary Enter is not a composition key", () => {
    expect(isImeEnter({ isComposing: false, keyCode: 13, nativeEvent: { isComposing: false } })).toBe(false);
    expect(isImeEnter({})).toBe(false);
  });
});
