import { describe, expect, it } from "vitest";
import { barPercent, rankedLayout, shareText } from "./RankedBars";

const item = (key: string, value: number) => ({ key, label: key, value, exact: "" });

describe("ranked bars", () => {
  it("scales against the folded row when it is the largest", () => {
    const items = [item("a", 10), item("b", 9), item("c", 8), item("d", 7), item("e", 6), item("f", 5), item("g", 4), item("h", 4), item("i", 4)];
    const { rows, max, total } = rankedLayout(items, 6);
    expect(rows.map((r) => r.key)).toEqual(["a", "b", "c", "d", "e", "f", "__rest__"]);
    expect(rows[6].value).toBe(12);
    expect(max).toBe(12);
    expect(total).toBe(57);
    for (const r of rows) expect(barPercent(r.value, max)).toBeLessThanOrEqual(100);
    expect(barPercent(12, max)).toBe(100);
  });
  it("clamps and keeps a visible sliver", () => {
    expect(barPercent(20, 10)).toBe(100);
    expect(barPercent(0.001, 10)).toBe(1.5);
    expect(barPercent(0, 10)).toBe(0);
  });
  it("labels a tiny share honestly", () => {
    expect(shareText(0.0004)).toBe("<0.1%");
    expect(shareText(0.054)).toBe("5.4%");
    expect(shareText(0.31)).toBe("31%");
  });
});
