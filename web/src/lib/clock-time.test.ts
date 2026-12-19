import { describe, expect, it, vi } from "vitest";
import { formatClockTime, formatRelativeTime } from "./utils";

describe("Korean transcript timestamps", () => {
  it("uses the browser's hour and day formats across midnight and repeated history renders", () => {
    const time = Date.UTC(2026, 1, 3, 15, 10, 12);
    const now = vi.spyOn(Date, "now").mockReturnValue(time + 9 * 86400000);
    try {
      for (const value of [time - 12 * 3600_000, time - 11 * 60_000, time, time + 3600_000, time]) {
        expect(formatClockTime(value)).toBe(new Date(value).toLocaleTimeString("ko-KR", { hour: "2-digit", minute: "2-digit" }));
        expect(formatRelativeTime(value)).toBe(new Date(value).toLocaleDateString("ko-KR", { month: "short", day: "numeric" }));
      }
      for (const invalid of [undefined, 0, NaN, Infinity, 9e15]) expect(formatClockTime(invalid)).toBe("");
    } finally { now.mockRestore(); }
  });
});
