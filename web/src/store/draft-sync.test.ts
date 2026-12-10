import { describe, expect, it } from "vitest";
import { applyDraftChanges, DRAFT_LIMIT, parseDrafts, sameDrafts } from "./draft-sync";

const changes = (entries: [string, string | null][]) => new Map(entries);

describe("parseDrafts", () => {
  it("reads the stored drafts and keeps only non-empty text", () => {
    expect(parseDrafts(JSON.stringify({ a: "one", b: "", c: 3, d: null, e: "two" }))).toEqual({ a: "one", e: "two" });
  });

  it("is empty for missing or unreadable storage", () => {
    expect(parseDrafts(null)).toEqual({});
    expect(parseDrafts("")).toEqual({});
    expect(parseDrafts("{not json")).toEqual({});
    expect(parseDrafts("[1,2]")).toEqual({});
    expect(parseDrafts('"text"')).toEqual({});
  });
});

describe("applyDraftChanges", () => {
  it("adds this tab's edit to the drafts another tab stored", () => {
    expect(applyDraftChanges({ s1: "from the other tab" }, changes([["s2", "mine"]]))).toEqual({
      s1: "from the other tab",
      s2: "mine",
    });
  });

  it("removes a draft cleared here and never brings back one cleared elsewhere", () => {
    // s1 was sent from this tab; s3 was sent from another one, so storage no longer has it.
    expect(applyDraftChanges({ s1: "sent", s2: "kept" }, changes([["s1", null], ["s4", "new"]]))).toEqual({
      s2: "kept",
      s4: "new",
    });
    expect(applyDraftChanges({}, changes([["s1", null]]))).toEqual({});
    expect(applyDraftChanges({ s1: "x" }, changes([["s1", ""]]))).toEqual({});
  });

  it("lets this tab's edit win for the same session and makes it the newest", () => {
    const merged = applyDraftChanges({ s1: "older", s2: "other" }, changes([["s1", "typed here"]]));
    expect(merged).toEqual({ s2: "other", s1: "typed here" });
    expect(Object.keys(merged)).toEqual(["s2", "s1"]);
  });

  it("changes nothing without edits", () => {
    expect(applyDraftChanges({ s1: "a", s2: "b" }, changes([]))).toEqual({ s1: "a", s2: "b" });
  });

  it("is bounded and drops the drafts stored longest ago, never one just edited", () => {
    const stored: Record<string, string> = {};
    for (let i = 0; i < DRAFT_LIMIT; i++) stored[`k${i}`] = "x";
    const merged = applyDraftChanges(stored, changes([["k0", "again"], ["new", "y"]]));
    expect(Object.keys(merged)).toHaveLength(DRAFT_LIMIT);
    expect(merged.k0).toBe("again");
    expect(merged.new).toBe("y");
    expect(merged.k1).toBeUndefined();
    expect(merged.k2).toBe("x");
  });
});

describe("sameDrafts", () => {
  it("compares text and order", () => {
    expect(sameDrafts({ a: "1", b: "2" }, { a: "1", b: "2" })).toBe(true);
    expect(sameDrafts({ a: "1", b: "2" }, { b: "2", a: "1" })).toBe(false);
    expect(sameDrafts({ a: "1" }, { a: "2" })).toBe(false);
    expect(sameDrafts({ a: "1" }, { a: "1", b: "2" })).toBe(false);
    expect(sameDrafts({}, {})).toBe(true);
  });
});
