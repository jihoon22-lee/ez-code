import { expect, it } from "vitest";
import { ATTACHMENT_BYTES, fileBytes, fileLimit, outgoingMessage, textUsage } from "./prompt-limits";

it("counts padding and disambiguates a single file, a full set, and their combined payload", () => {
  const file = { name: "f", data: btoa("x"), id: "x", mime: "text/plain" };
  for (let n = 0; n <= 6; n++) expect(fileBytes({ data: btoa("x".repeat(n)) })).toBe(n);
  expect(fileLimit([], ATTACHMENT_BYTES)).toBeUndefined();
  expect(fileLimit([], ATTACHMENT_BYTES + 1)).toContain("파일당");
  expect(fileLimit([file], ATTACHMENT_BYTES)).toContain("합계");
  expect(fileLimit(Array(8).fill(file), 0)).toContain("최대 8개");
});

it("does not count a slash as a native command for queues, unlisted commands or plain messages", () => {
  const commands = [{ id: "lint", name: "검사" }];
  expect(outgoingMessage("/검사\n  test", [], commands, false)).toMatchObject({ body: "  test", command: "lint", count: 1 });
  expect(outgoingMessage("/lint", [], commands, false)).toMatchObject({ body: "/lint", count: 1 });
  expect(outgoingMessage("/unknown", [], commands, false).count).toBe(0);
  expect(outgoingMessage("/lint x", [], commands, true)).toMatchObject({ body: "/lint x", count: 0 });
  expect(textUsage("a")).toEqual({ over: false, hint: "" });
  expect(textUsage("한".repeat(16_001), true)).toMatchObject({ over: true });
});
