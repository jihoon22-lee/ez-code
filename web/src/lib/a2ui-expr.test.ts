import { describe, expect, it } from "vitest";
import { evaluateA2UIExpr, interpolateA2UIText } from "./a2ui-expr";

describe("a2ui-expr safe evaluator", () => {
  it("evaluates arithmetic, ternary, comparisons, and built-ins without eval", () => {
    const state = {
      seats: 10,
      plan: "Pro",
      annual: true,
      rows: [
        { item: "Pizza", price: 24 },
        { item: "Wine", price: 32 },
      ],
    };
    expect(evaluateA2UIExpr("$seats * ($plan == 'Pro' ? 29 : 12)", state)).toBe(290);
    expect(evaluateA2UIExpr("$annual ? round($seats * 29 * 0.8, 1) : $seats * 29", state)).toBe(232);
    expect(evaluateA2UIExpr("fmt(sum($rows, 'price') / 4, 2)", state)).toBe("14.00");
    expect(evaluateA2UIExpr("count($rows)", state)).toBe(2);
    expect(evaluateA2UIExpr("clamp(150, 0, 100)", state)).toBe(100);
    expect(evaluateA2UIExpr("10 / 0", state)).toBe(0);
  });

  it("interpolates {{...}} templates safely and blocks prototype access", () => {
    const state = { seats: 5, plan: "Basic" };
    expect(interpolateA2UIText("총액: ${{fmt($seats * ($plan == 'Pro' ? 29 : 12))}}", state)).toBe("총액: $60");
    expect(evaluateA2UIExpr("$constructor", state)).toBeUndefined();
    expect(evaluateA2UIExpr("$__proto__", state)).toBeUndefined();
    expect(evaluateA2UIExpr("alert(1)", state)).toBeUndefined();
  });
});
