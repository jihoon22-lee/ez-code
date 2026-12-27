import { afterEach, describe, expect, it, vi } from "vitest";
import { isUserTyping, noteUserTyping, resetUserTyping } from "./input-priority";

afterEach(() => {
  resetUserTyping();
  vi.useRealTimers();
});

describe("input-priority", () => {
  it("reports typing active only during the window", () => {
    vi.useFakeTimers();
    expect(isUserTyping()).toBe(false);
    noteUserTyping(120);
    expect(isUserTyping()).toBe(true);
    vi.advanceTimersByTime(100);
    expect(isUserTyping()).toBe(true);
    vi.advanceTimersByTime(25);
    expect(isUserTyping()).toBe(false);
  });

  it("clears typing state if the clock jumps backwards", () => {
    vi.spyOn(performance, "now").mockReturnValueOnce(5_000).mockReturnValueOnce(10);
    noteUserTyping(140);
    expect(isUserTyping()).toBe(false);
    vi.restoreAllMocks();
  });
});
