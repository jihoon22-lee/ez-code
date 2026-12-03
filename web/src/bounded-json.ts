type JSONBudget = {
  collection?: number;
  values?: number;
  depth?: number;
};

/**
 * Check decoded response bounds before a schema validator allocates issues.
 * Field schemas still check types and each endpoint's exact contract.
 */
export function boundedJSON<T>(input: T, { collection = 128, values = 100_000, depth = 16 }: JSONBudget = {}): T {
  let remaining = values;
  function visit(value: unknown, level: number) {
    if (--remaining < 0 || level > depth) throw Error("응답 구조가 너무 큽니다.");
    if (Array.isArray(value)) {
      if (value.length > collection) throw Error("응답 항목이 너무 많습니다.");
      for (const item of value) visit(item, level + 1);
    } else if (value !== null && typeof value === "object") {
      let count = 0;
      for (const key in value as Record<string, unknown>) {
        if (!Object.hasOwn(value, key)) continue;
        if (++count > collection) throw Error("응답 항목이 너무 많습니다.");
        visit((value as Record<string, unknown>)[key], level + 1);
      }
    }
  }
  visit(input, 0);
  return input;
}
