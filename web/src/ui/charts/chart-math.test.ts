import { describe, expect, it } from "vitest";
import {
  bandLayout,
  bucketStartOf,
  dateTicks,
  formatCompact,
  isoDate,
  labelStride,
  linearScale,
  niceTicks,
  parseIsoDate,
  stackBuckets,
} from "./chart-math";

describe("niceTicks", () => {
  it("covers the max with round steps", () => {
    expect(niceTicks(87)).toEqual([0, 25, 50, 75, 100]);
    expect(niceTicks(1_234_567)).toEqual([0, 500_000, 1_000_000, 1_500_000]);
    expect(niceTicks(10)).toEqual([0, 2.5, 5, 7.5, 10]);
    expect(niceTicks(0.3)).toEqual([0, 0.1, 0.2, 0.3]);
  });
  it("gives a unit domain for empty data", () => {
    expect(niceTicks(0)).toEqual([0, 1]);
    expect(niceTicks(Number.NaN)).toEqual([0, 1]);
  });
  it("never ends below the max", () => {
    for (const max of [1, 7, 13, 99, 101, 4321, 98_765]) {
      const ticks = niceTicks(max);
      expect(ticks[ticks.length - 1]).toBeGreaterThanOrEqual(max);
      expect(ticks.length).toBeLessThanOrEqual(7);
    }
  });
});

describe("scales", () => {
  it("maps linearly and clamps negatives to the baseline", () => {
    const y = linearScale(100, 200, 0);
    expect(y(0)).toBe(200);
    expect(y(50)).toBe(100);
    expect(y(100)).toBe(0);
    expect(y(-5)).toBe(200);
    expect(linearScale(0, 10, 0)(0)).toBe(10);
  });
  it("caps bar width and keeps a full-width hit slot", () => {
    const { step, bands } = bandLayout(4, 400);
    expect(step).toBe(100);
    expect(bands[1]).toEqual({ slot: 100, x: 138, width: 24 });
    const dense = bandLayout(90, 450);
    expect(dense.bands[0].width).toBe(3); // step 5 minus the 2px gap
    expect(bandLayout(0, 100).bands).toEqual([]);
  });
});

describe("stackBuckets", () => {
  it("stacks in series order and skips empty values", () => {
    const { segments, max } = stackBuckets(
      [{ a: 2, b: 3 }, {}, { b: 5, c: 0, a: -1 }],
      ["a", "b", "c"],
    );
    expect(segments[0]).toEqual([
      { key: "a", value: 2, y0: 0, y1: 2 },
      { key: "b", value: 3, y0: 2, y1: 5 },
    ]);
    expect(segments[1]).toEqual([]);
    expect(segments[2]).toEqual([{ key: "b", value: 5, y0: 0, y1: 5 }]);
    expect(max).toBe(5);
  });
});

describe("buckets", () => {
  it("starts weeks on Monday and months on the 1st", () => {
    expect(isoDate(bucketStartOf(parseIsoDate("2026-03-01"), "week"))).toBe("2026-02-23");
    expect(isoDate(bucketStartOf(parseIsoDate("2026-03-02"), "week"))).toBe("2026-03-02");
    expect(isoDate(bucketStartOf(parseIsoDate("2026-03-18"), "month"))).toBe("2026-03-01");
  });
  it("thins labels so they fit", () => {
    expect(labelStride(7, 700, 40)).toBe(1);
    expect(labelStride(90, 600, 40)).toBe(6);
    expect(labelStride(0, 600, 40)).toBe(1);
  });
});

describe("formatCompact", () => {
  it("is full under ten thousand and compact above", () => {
    expect(formatCompact(0)).toBe("0");
    expect(formatCompact(9_999)).toBe("9,999");
    expect(formatCompact(12_500)).toBe("12.5K");
    expect(formatCompact(250_000)).toBe("250K");
    expect(formatCompact(3_400_000)).toBe("3.4M");
    expect(formatCompact(1_000_000)).toBe("1M");
    expect(formatCompact(2_100_000_000)).toBe("2.1B");
  });
  it("picks the unit after rounding (never 1000K or 1000M)", () => {
    expect(formatCompact(999_499)).toBe("999K");
    expect(formatCompact(999_500)).toBe("1M");
    expect(formatCompact(999_999)).toBe("1M");
    expect(formatCompact(999_960_000)).toBe("1B");
    expect(formatCompact(99_960)).toBe("100K");
    expect(formatCompact(-999_500)).toBe("-1M");
  });
  it("keeps fractional ticks below ten", () => {
    expect(niceTicks(10).map(formatCompact)).toEqual(["0", "2.5", "5", "7.5", "10"]);
    expect(formatCompact(0.25)).toBe("0.25");
    expect(formatCompact(3)).toBe("3");
  });
});

describe("niceTicks with a minimum step", () => {
  it("never splits a token below one", () => {
    expect(niceTicks(1, 4, 1)).toEqual([0, 1]);
    expect(niceTicks(3, 4, 1)).toEqual([0, 1, 2, 3]);
    expect(niceTicks(10, 4, 1)).toEqual([0, 2.5, 5, 7.5, 10]);
  });
});

describe("dateTicks", () => {
  it("makes room at the right edge of a 30-day chart", () => {
    const ticks = dateTicks(30, 1010, 29);
    expect(ticks.has(29)).toBe(true);
    expect(ticks.has(28)).toBe(false);
    expect(ticks.has(26)).toBe(true);
    expect(dateTicks(30, 1010, -1)).toEqual(ticks);
  });

  it("keeps today even inside a custom range and adapts to narrow panels", () => {
    expect([...dateTicks(30, 44, 18)]).toEqual([18]);
    expect(dateTicks(30, 275, 28).has(29)).toBe(false);
    expect(dateTicks(7, 700, 6).size).toBe(7);
    expect(dateTicks(0, 200, -1).size).toBe(0);
  });
});
