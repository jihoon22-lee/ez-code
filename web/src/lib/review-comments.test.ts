import { describe, expect, it } from "vitest";
import { byteLength, fenced, inOrder, linesLabel, MESSAGE_BYTES, placeOf, reviewMessage, spotOf, type LineSpot, type ReviewComment } from "./review-comments";
import { parseUnifiedDiffHunks } from "./turn-grouping";

/** A diff with one hunk of these lines, from line `start` on both sides. */
const diff = (lines: readonly string[], start = 1) => {
  const count = (marks: string) => lines.filter((l) => marks.includes(l[0])).length;
  return `--- a/f\n+++ b/f\n@@ -${start},${count(" -")} +${start},${count(" +")} @@\n${lines.join("\n")}\n`;
};
const hunks = (...texts: string[]) => texts.flatMap((text) => parseUnifiedDiffHunks(text).hunks).map((h, index) => ({ ...h, index }));

const LOAD = [" func load(p string) (Data, error) {", " \tx, err := read(p)", " \tif err != nil {", "-\t\treturn Data{}, nil", "+\t\treturn Data{}, err", " \t}", " \treturn parse(x), nil", " }"];

describe("the lines a comment is about", () => {
  const lines = hunks(diff(LOAD, 10))[0].lines;

  it("are those of one side, with what stands around them", () => {
    expect(spotOf(lines, 4, 4)).toEqual({
      side: "new", start: 13, end: 13, lines: ["\t\treturn Data{}, err"],
      before: ["func load(p string) (Data, error) {", "\tx, err := read(p)", "\tif err != nil {"],
      after: ["\t}", "\treturn parse(x), nil", "}"],
    });
    expect(spotOf(lines, 3, 3)).toMatchObject({ side: "old", start: 13, end: 13, lines: ["\t\treturn Data{}, nil"] });
    // Upwards, over the deleted line in between.
    expect(spotOf(lines, 5, 2)).toMatchObject({ side: "new", start: 12, end: 14, lines: ["\tif err != nil {", "\t\treturn Data{}, err", "\t}"] });
  });

  it("are of the old file only when a deleted line is among them", () => {
    expect(spotOf(lines, 1, 1, "old")?.side).toBe("new");
    expect(spotOf(lines, 1, 5, "old")).toMatchObject({ side: "old", lines: ["\tx, err := read(p)", "\tif err != nil {", "\t\treturn Data{}, nil", "\t}"] });
    expect(spotOf(lines, 2, 3)).toMatchObject({ side: "old", start: 12, end: 13 });
  });

  it("have no side from a deleted line to an added one", () => {
    expect(spotOf(lines, 3, 4)).toBeNull();
    expect(spotOf(lines, 0, 99)).toBeNull();
  });
});

describe("where they are now", () => {
  const spot = spotOf(hunks(diff(LOAD, 10))[0].lines, 4, 4)!;

  it("is the same place while nothing changed", () => {
    expect(placeOf(hunks(diff(LOAD, 10)), spot)).toEqual({ hunk: 0, first: 4, last: 4, start: 13, end: 13 });
  });

  it("follows the lines when others were added above", () => {
    expect(placeOf(hunks(diff(["+import \"os\"", "+"], 1), diff(LOAD, 12)), spot)).toMatchObject({ hunk: 1, first: 4, start: 15 });
  });

  it("is nowhere once the lines themselves changed", () => {
    expect(placeOf(hunks(diff(LOAD.map((l) => l.replace("Data{}, err", "zero, err")), 10)), spot)).toBeNull();
    expect(placeOf([], spot)).toBeNull();
  });

  it("is not another place with the same words", () => {
    // The commented line is gone, the usual three lines of Go stand elsewhere.
    const other = [" func save(d Data) error {", " \tf, err := open(d)", " \tif err != nil {", "+\t\treturn Data{}, err", " \t}", " \treturn f.write(d)", " }"];
    expect(placeOf(hunks(diff(other, 40)), spot)).toBeNull();
    // With both there it is the one whose neighbours agree.
    expect(placeOf(hunks(diff(LOAD, 14), diff(other, 40)), spot)).toMatchObject({ hunk: 0, start: 17 });
  });

  it("is not guessed for a bracket, or between two places that are alike", () => {
    const bracket: LineSpot = { side: "new", start: 4, end: 4, lines: ["}"], before: ["{"], after: [""] };
    expect(placeOf(hunks(diff([" {", " }", " "], 20)), bracket)).toBeNull();
    expect(placeOf(hunks(diff([" {", " }", " "], 3)), bracket)).toMatchObject({ start: 4 });
    const twice = [...LOAD, ...LOAD];
    expect(placeOf(hunks(diff(twice, 30)), { ...spot, before: spot.before.slice(1), after: spot.after.slice(0, 2) })).toBeNull();
  });

  it("follows several lines together, or none of them", () => {
    const block = spotOf(hunks(diff(LOAD, 10))[0].lines, 1, 6)!;
    expect(placeOf(hunks(diff(["+// loads", ...LOAD], 30)), block)).toMatchObject({ first: 2, last: 7, start: 32, end: 36 });
    expect(placeOf(hunks(diff([...LOAD.slice(0, 5), "+\t\tlog(err)", ...LOAD.slice(5)], 10)), block)).toBeNull();
  });
});

describe("the message", () => {
  const comment = (over: Partial<ReviewComment> = {}): ReviewComment => ({
    id: "c", path: "a.go", from: "base", text: "고쳐 주세요",
    at: { side: "new", start: 3, end: 3, lines: ["x := 1"], before: [], after: [] }, ...over,
  });

  it("has every comment with its file, line and code", () => {
    const old = comment({ path: "b.go", at: { side: "old", start: 8, end: 9, lines: ["one", "two\r"], before: [], after: [] }, text: "왜 지웠나요?" });
    expect(reviewMessage(" 봐 주세요 ", [old, comment(), comment({ at: undefined, text: "이름을 바꾸세요" })])).toBe(
      ["봐 주세요", "1. `a.go` 파일 전체\n이름을 바꾸세요", "2. `a.go` 3행\n```\nx := 1\n```\n고쳐 주세요", "3. `b.go` 이전 8~9행 (삭제한 줄)\n```\none\ntwo\n```\n왜 지웠나요?"].join("\n\n"),
    );
  });

  it("puts code in a fence it cannot close, and a path in its own", () => {
    expect(fenced("a\n````\nb")).toBe("`````\na\n````\nb\n`````");
    expect(reviewMessage("", [comment({ path: "a`b.go", at: undefined })])).toBe("1. ``a`b.go`` 파일 전체\n고쳐 주세요");
  });

  it("quotes a few lines of a long range", () => {
    const lines = Array.from({ length: 20 }, (_, i) => `line ${i}`);
    const text = reviewMessage("", [comment({ at: { side: "new", start: 1, end: 20, lines, before: [], after: [] } })]);
    expect(text).toContain("line 7\n```\n(아래 12줄 생략)\n고쳐 주세요");
    expect(text).not.toContain("line 8");
  });

  it("quotes less when it would be too long, and never cuts what the user wrote", () => {
    const lines = Array.from({ length: 8 }, () => "가".repeat(290));
    const many = Array.from({ length: 12 }, (_, i) => comment({ id: String(i), text: `코멘트 ${i}`, at: { side: "new", start: i, end: i + 8, lines, before: [], after: [] } }));
    const text = reviewMessage("", many);
    expect(byteLength(text)).toBeLessThanOrEqual(MESSAGE_BYTES);
    expect(text).toContain("(아래 6줄 생략)\n코멘트 11");
    expect(byteLength(reviewMessage("", [comment({ text: "가".repeat(20_000) })]))).toBeGreaterThan(60_000);
  });

  it("goes down the files", () => {
    const at = (start: number): LineSpot => ({ side: "new", start, end: start, lines: ["x"], before: [], after: [] });
    expect(inOrder([comment({ id: "1", path: "b" }), comment({ id: "2", at: at(9) }), comment({ id: "3", at: at(2) }), comment({ id: "4", at: undefined })]).map((c) => c.id)).toEqual(["4", "3", "2", "1"]);
    expect([linesLabel(at(2)), linesLabel({ side: "old", start: 2, end: 4 })]).toEqual(["2행", "이전 2~4행"]);
  });
});
