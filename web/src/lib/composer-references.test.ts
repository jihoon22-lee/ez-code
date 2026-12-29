import { expect, it } from "vitest";
import { containsReference, keepReferences, queueWithReferences } from "./composer-references";

it("matches user paths literally and keeps independently selected chips", () => {
  expect(containsReference("다음 @api-ui/view.ts", "api")).toBe(false);
  expect(containsReference("a@b.com", "b.com")).toBe(false);
  expect(containsReference("이전 @api-test\n@api\n", "api")).toBe(true);
  expect(containsReference("@팀 문서/[new].md 안내", "팀 문서/[new].md")).toBe(true);
  const manual = { kind: "file", value: "a.txt" } as const;
  const inline = { kind: "file", value: "b.txt", inline: true } as const;
  expect(keepReferences([inline, manual], "다른 문장")).toEqual([manual]);
  expect(queueWithReferences([manual, manual, inline], "설명 @b.txt")).toBe("@a.txt 설명 @b.txt");
});
