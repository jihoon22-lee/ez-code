import { describe, expect, it } from "vitest";
import { fileEditBlock } from "./files-state";

describe("fileEditBlock", () => {
  it("lets a whole text file with a version be edited", () => {
    expect(fileEditBlock({ content: "hello", etag: "abc" })).toBeUndefined();
    // An empty file has a version too.
    expect(fileEditBlock({ content: "", etag: "e3b0" })).toBeUndefined();
  });

  it("opens a file without a version read-only: saving it could overwrite a newer one", () => {
    expect(fileEditBlock({ content: "hello" })).toMatch(/읽기 전용/);
    expect(fileEditBlock({ content: "hello", etag: "" })).toMatch(/읽기 전용/);
  });

  it("opens a file whose preview was cut read-only, whether or not it came with a version", () => {
    expect(fileEditBlock({ content: "first part", truncated: true })).toMatch(/일부만/);
    expect(fileEditBlock({ content: "first part", truncated: true, etag: "abc" })).toMatch(/일부만/);
    // Over the read limit the Daemon sends no text at all.
    expect(fileEditBlock({ truncated: true } as never)).toMatch(/표시할 수 없습니다/);
  });

  it("never edits a binary file", () => {
    expect(fileEditBlock({ content: "", binary: true, etag: "abc" })).toMatch(/바이너리/);
  });
});
