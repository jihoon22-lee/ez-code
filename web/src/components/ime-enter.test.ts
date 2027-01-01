// The Enter that commits an IME syllable (Korean, Japanese, Chinese) must not
// submit the session title or the session rename. The composer and the draft
// are covered by the Playwright spec; these are the two other call sites.
import { describe, expect, it, vi } from "vitest";
import { renameKeyDown } from "./SessionDialogs";
import { titleKeyDown } from "./SessionTitleBar";

const key = (over: { key?: string; isComposing?: boolean; keyCode?: number; nativeEvent?: { isComposing?: boolean } }) => ({
  key: "Enter",
  preventDefault: vi.fn<() => void>(),
  ...over,
});

describe("the session title edit's Enter", () => {
  it("is held back while an input method composes", () => {
    for (const over of [{ isComposing: true }, { nativeEvent: { isComposing: true } }, { keyCode: 229 }]) {
      const e = key(over);
      titleKeyDown(e, vi.fn());
      expect(e.preventDefault).toHaveBeenCalledTimes(1);
    }
  });

  it("is left to submit the form otherwise", () => {
    const e = key({ isComposing: false, keyCode: 13 });
    const stop = vi.fn();
    titleKeyDown(e, stop);
    expect(e.preventDefault).not.toHaveBeenCalled();
    expect(stop).not.toHaveBeenCalled();
  });

  it("still cancels on Escape", () => {
    const stop = vi.fn();
    titleKeyDown(key({ key: "Escape" }), stop);
    expect(stop).toHaveBeenCalledTimes(1);
  });
});

describe("the session rename dialog's Enter", () => {
  it("is held back while an input method composes", () => {
    for (const over of [{ isComposing: true }, { nativeEvent: { isComposing: true } }, { keyCode: 229 }]) {
      const e = key(over);
      renameKeyDown(e);
      expect(e.preventDefault).toHaveBeenCalledTimes(1);
    }
  });

  it("is left to submit the form otherwise", () => {
    const e = key({ isComposing: false, keyCode: 13 });
    renameKeyDown(e);
    expect(e.preventDefault).not.toHaveBeenCalled();
  });
});
