import { expect, it } from "vitest";
import { markWords } from "./marked-words";

const shown = (text: string, query: string) =>
  markWords(text, query).map((p) => (p.marked ? `[${p.text}]` : p.text)).join("");

it("marks every word of the search wherever it stands, in any case", () => {
  expect(shown("Token 만료와 TOKEN 갱신", "token 만료")).toBe("[Token] [만료]와 [TOKEN] 갱신");
  expect(shown("결제 화면", "로그인")).toBe("결제 화면");
  expect(shown("", "로그인")).toBe("");
});

it("joins words that overlap or touch and takes signs for what they are", () => {
  expect(shown("abcd", "abc bcd")).toBe("[abcd]");
  expect(shown("aaa", "aa")).toBe("[aaa]");
  expect(shown("a.*(b)", ".* (")).toBe("a[.*(]b)");
});

it("keeps its place behind letters whose case has another length", () => {
  expect(shown("İ ß Token", "token")).toBe("İ ß [Token]");
});
