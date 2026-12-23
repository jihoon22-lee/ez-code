import { describe, expect, it } from "vitest";
import type { WorkDraft } from "../store/work-drafts";
import { excerptText, changeOf, clashes, givenUp, keptOver, leftAfter, linesApart, typed } from "./note-text";

const note = (title: string, body: string, revision = 1) => ({ title, body, revision });
const one = note("규칙", "가");

/** The draft of a note in which texts were typed one after another. */
function draftOf(on: ReturnType<typeof note> | undefined, texts: { title?: string; body?: string }): WorkDraft {
  let draft: WorkDraft | null = null;
  for (const [field, text] of Object.entries(texts)) draft = typed(draft ?? undefined, on, field as "title" | "body", text);
  return draft!;
}

describe("what is typed", () => {
  it("is a draft until it is again what it was", () => {
    const draft = draftOf(one, { body: "가나" });
    expect(changeOf(draft, one)).toEqual({ body: "가나" });
    expect(typed(draft, one, "body", "가")).toBeNull();
    expect(typed(undefined, undefined, "title", "")).toBeNull();
  });

  it("keeps the text it was first typed over when the note changes meanwhile", () => {
    const draft = typed(draftOf(one, { body: "가나" }), note("규칙", "다", 2), "body", "가나다")!;
    expect(clashes(draft, note("규칙", "다", 2))).toEqual(["body"]);
  });
});

describe("a note that was changed elsewhere", () => {
  const draft = draftOf(one, { body: "내 글" });

  it("is no clash when another part of it changed or the same was written", () => {
    expect(clashes(draft, note("새 규칙", "가", 2))).toEqual([]);
    expect(changeOf(draft, note("새 규칙", "가", 2))).toEqual({ body: "내 글" });
    expect(clashes(draft, note("규칙", "내 글", 2))).toEqual([]);
    expect(changeOf(draft, note("규칙", "내 글", 2))).toBeNull();
  });

  it("clashes when the same text changed, until the user has chosen", () => {
    const now = note("규칙", "남의 글", 2);
    expect(clashes(draft, now)).toEqual(["body"]);
    expect(clashes(keptOver(draft, now), now)).toEqual([]);
    expect(changeOf(keptOver(draft, now), now)).toEqual({ body: "내 글" });
    // Changed once more since: the user has not seen that one.
    expect(clashes(keptOver(draft, now), note("규칙", "또 바뀐 글", 3))).toEqual(["body"]);
    expect(givenUp(draft, now)).toBeNull();
  });

  it("takes back only the text that clashes", () => {
    const both = draftOf(one, { title: "내 제목", body: "내 글" });
    const now = note("규칙", "남의 글", 2);
    expect(changeOf(givenUp(both, now)!, now)).toEqual({ title: "내 제목" });
  });
});

describe("after a save", () => {
  const sent = draftOf(one, { title: " 내 제목 ", body: "내 글" });
  const saved = note("내 제목", "내 글", 2);

  it("nothing is left, also when the Daemon trimmed the text", () => {
    expect(leftAfter(sent, sent, saved)).toBeNull();
  });

  it("what was typed on the way is left, over what was saved", () => {
    const later = typed(sent, one, "body", "내 글과 더")!;
    const left = leftAfter(later, sent, saved)!;
    expect(clashes(left, saved)).toEqual([]);
    expect(changeOf(left, saved)).toEqual({ body: "내 글과 더" });
  });
});

it("shows only the lines in which two texts differ", () => {
  expect(linesApart("가\n나\n다", "가\n라\n마\n다")).toEqual({ a: "나", b: "라\n마", before: 1, after: 1 });
  expect(linesApart("가", "가\n\n덧붙인 글")).toEqual({ a: "", b: "\n덧붙인 글", before: 1, after: 0 });
  expect(linesApart("가\n가", "가")).toEqual({ a: "가", b: "", before: 1, after: 0 });
});

it("shows how a note begins without the signs of Markdown", () => {
  expect(excerptText({ title: "토큰 조사", excerpt: "# 토큰 조사 ## 확인한 것 - 지금은 `session` 표에 **평문**으로" })).toBe("확인한 것 지금은 session 표에 평문으로");
  expect(excerptText({ title: "측정값", excerpt: "| 화면 | 전체 | | --- | --- | | 검색 | 5.1초 |" })).toBe("화면 전체 검색 5.1초");
  expect(excerptText({ title: "검토", excerpt: "- [시안](https://example.com/a) 보기 - [ ] 여백 - [x] 색" })).toBe("시안 보기 여백 색");
  expect(excerptText({ title: "빈 메모" })).toBe("");
});
