import { describe, expect, test } from "vitest";
import { pasteDecision } from "./paste-decision";

const attachOnly = { attach: true, preventDefault: true };
const attachAndInsert = { attach: true, preventDefault: false };

describe("pasteDecision", () => {
  test("a pasted file alone is attached and nothing is inserted", () => {
    expect(pasteDecision({ files: ["a.png"], text: "", readOnly: false })).toEqual(attachOnly);
  });

  test("text pasted together with a file (Office, a web page) is inserted and the file attached", () => {
    expect(pasteDecision({ files: ["image.png"], text: "표의 내용", readOnly: false })).toEqual(attachAndInsert);
  });

  test("text pasted with a screenshot is inserted even when it mentions the image's name among other words", () => {
    expect(pasteDecision({ files: ["image.png"], text: "image.png 를 보세요", readOnly: false })).toEqual(attachAndInsert);
    expect(pasteDecision({ files: ["image.png"], text: "image.png\n설명 한 줄", readOnly: false })).toEqual(attachAndInsert);
  });

  test("a file copied in Finder carries only its name, which is not inserted", () => {
    expect(pasteDecision({ files: ["보고서.pdf"], text: "보고서.pdf", readOnly: false })).toEqual(attachOnly);
    expect(pasteDecision({ files: ["a.txt"], text: "  a.txt \n", readOnly: false })).toEqual(attachOnly);
  });

  test("a file copied on GNOME carries its path or file URI, which is not inserted", () => {
    expect(pasteDecision({ files: ["a.png"], text: "/home/u/사진/a.png", readOnly: false })).toEqual(attachOnly);
    expect(pasteDecision({ files: ["a.png"], text: "~/사진/a.png", readOnly: false })).toEqual(attachOnly);
    expect(pasteDecision({ files: ["a.png"], text: "C:\\Users\\u\\a.png", readOnly: false })).toEqual(attachOnly);
    expect(pasteDecision({ files: ["a b.png"], text: "file:///home/u/a%20b.png", readOnly: false })).toEqual(attachOnly);
  });

  test("several copied files with one reference line each are not inserted", () => {
    const files = ["a.png", "b.txt", "c.pdf"];
    expect(pasteDecision({ files, text: "/tmp/a.png\r\nfile:///tmp/b.txt\nc.pdf\n", readOnly: false })).toEqual(attachOnly);
    expect(pasteDecision({ files: ["a.png", "b.txt"], text: "a.png\rb.txt", readOnly: false })).toEqual(attachOnly);
  });

  test("a path that does not end in a pasted file's name is real text", () => {
    expect(pasteDecision({ files: ["a.png"], text: "/home/u/other.png", readOnly: false })).toEqual(attachAndInsert);
    expect(pasteDecision({ files: ["a.png"], text: "src/a.png", readOnly: false })).toEqual(attachAndInsert);
  });

  test("plain text is left to the browser", () => {
    expect(pasteDecision({ files: [], text: "그냥 텍스트", readOnly: false })).toEqual({ attach: false, preventDefault: false });
    expect(pasteDecision({ files: [], text: "", readOnly: false })).toEqual({ attach: false, preventDefault: false });
  });

  test("a read-only review takes no file and never blocks the text", () => {
    expect(pasteDecision({ files: ["a.png", "b.png"], text: "검토 의견", readOnly: true })).toEqual({ attach: false, preventDefault: false });
    expect(pasteDecision({ files: ["a.png"], text: "a.png", readOnly: true })).toEqual({ attach: false, preventDefault: false });
  });
});
