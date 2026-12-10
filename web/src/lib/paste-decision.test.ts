import { describe, expect, test } from "vitest";
import { pasteDecision } from "./paste-decision";

describe("pasteDecision", () => {
  test("a pasted file alone is attached and nothing is inserted", () => {
    expect(pasteDecision({ files: 1, text: "", readOnly: false })).toEqual({ attach: true, preventDefault: true });
  });

  test("text pasted together with a file (Office, a web page) is inserted and the file attached", () => {
    expect(pasteDecision({ files: 1, text: "표의 내용", readOnly: false })).toEqual({ attach: true, preventDefault: false });
  });

  test("plain text is left to the browser", () => {
    expect(pasteDecision({ files: 0, text: "그냥 텍스트", readOnly: false })).toEqual({ attach: false, preventDefault: false });
    expect(pasteDecision({ files: 0, text: "", readOnly: false })).toEqual({ attach: false, preventDefault: false });
  });

  test("a read-only review takes no file and never blocks the text", () => {
    expect(pasteDecision({ files: 2, text: "검토 의견", readOnly: true })).toEqual({ attach: false, preventDefault: false });
    expect(pasteDecision({ files: 1, text: "", readOnly: true })).toEqual({ attach: false, preventDefault: false });
  });
});
