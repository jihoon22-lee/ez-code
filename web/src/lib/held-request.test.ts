import { describe, expect, test } from "vitest";
import { HELD_REQUEST_LIMIT, heldRequestFor, parseHeldRequests, withHeldRequest } from "./held-request";

describe("heldRequestFor", () => {
  const open = { requestId: "r1", state: "failed", failure: "indeterminate" } as const;

  test("an open outcome is stored while the draft is the prompt", () => {
    expect(heldRequestFor("첫 요청", "첫 요청", open)).toEqual({ requestId: "r1", text: "첫 요청" });
    // In flight again (a retry): a reload now must still ask under this ID.
    expect(heldRequestFor("첫 요청", "첫 요청", { requestId: "r2", state: "sending" })).toEqual({ requestId: "r2", text: "첫 요청" });
    expect(heldRequestFor("첫 요청", "첫 요청", { requestId: "r2", state: "uncertain" })).toEqual({ requestId: "r2", text: "첫 요청" });
  });

  test("nothing is stored once the draft is something else", () => {
    expect(heldRequestFor("첫 요청 그리고", "첫 요청", open)).toBeNull();
    expect(heldRequestFor("", "첫 요청", open)).toBeNull();
  });

  test("nothing is stored for a certain rejection or an accepted prompt", () => {
    expect(heldRequestFor("첫 요청", "첫 요청", { requestId: "r1", state: "failed", failure: "definite" })).toBeNull();
    expect(heldRequestFor("첫 요청", "첫 요청", { requestId: "r1", state: "failed" })).toBeNull();
    expect(heldRequestFor("첫 요청", "첫 요청", { requestId: "r1", state: "accepted" })).toBeNull();
  });
});

describe("stored held requests", () => {
  test("malformed storage counts as nothing", () => {
    expect(parseHeldRequests(null)).toEqual({});
    expect(parseHeldRequests("{")).toEqual({});
    expect(parseHeldRequests("[1]")).toEqual({});
    expect(parseHeldRequests(JSON.stringify({ a: { requestId: "r", text: "t" }, b: { requestId: 1, text: "t" }, c: null, d: { requestId: "r", text: "" } }))).toEqual({
      a: { requestId: "r", text: "t" },
    });
  });

  test("entries are set, removed and bounded, oldest first", () => {
    let all: Record<string, { requestId: string; text: string }> = {};
    for (let i = 0; i < HELD_REQUEST_LIMIT + 2; i++) all = withHeldRequest(all, `s${i}`, { requestId: `r${i}`, text: "t" });
    expect(Object.keys(all)).toHaveLength(HELD_REQUEST_LIMIT);
    expect(all.s0).toBeUndefined();
    expect(all.s1).toBeUndefined();
    expect(all.s2).toEqual({ requestId: "r2", text: "t" });
    // Writing an entry again makes it the newest.
    all = withHeldRequest(all, "s2", { requestId: "r2b", text: "t" });
    expect(Object.keys(all).at(-1)).toBe("s2");
    expect(withHeldRequest(all, "s2", null).s2).toBeUndefined();
  });
});
