import { describe, expect, it } from "vitest";
import { latestRequests, latestRequestsByKey } from "./latest-request";

describe("latestRequests", () => {
  it("lets only the newest request apply its answer", () => {
    const requests = latestRequests();
    const first = requests.begin();
    const second = requests.begin();
    expect(requests.isLatest(first)).toBe(false);
    expect(requests.isLatest(second)).toBe(true);
  });
});

describe("latestRequestsByKey", () => {
  it("keeps one counter per key, so another key's request does not make this one stale", () => {
    const requests = latestRequestsByKey();
    const a1 = requests.begin("a");
    const b1 = requests.begin("b");
    expect(requests.isLatest("a", a1)).toBe(true);
    const a2 = requests.begin("a");
    expect(requests.isLatest("a", a1)).toBe(false);
    expect(requests.isLatest("a", a2)).toBe(true);
    expect(requests.isLatest("b", b1)).toBe(true);
  });
});
