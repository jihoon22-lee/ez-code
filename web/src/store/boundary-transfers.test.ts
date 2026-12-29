import { expect, it } from "vitest";
import { approvedBody, transferStatus, type WaitingTransfer } from "./boundary-transfers";

it("keeps the exact text, files and references, never a grant remembered for the path", () => {
  const first = { text: "original", requestId: "r1", clearDraft: true, attachments: [{ name: "one" }],
    native: { references: [{ value: "one", kind: "file", workspace: "a" }], grants: ["stale"] } };
  const held = { id: "new", entry: { requestId: "r1", sentBody: first } } as unknown as WaitingTransfer;
  expect(approvedBody(held)).toEqual({ text: "original", requestId: "r1", attachments: first.attachments,
    native: { ...first.native, grants: ["new"] } });
  expect(first.native.grants).toEqual(["stale"]);
  held.entry.requestId = "r2";
  expect(() => approvedBody(held)).toThrow();
});

it("distinguishes rejection, a changed material, use and expiry", () => {
  expect(transferStatus("rejected")).toContain("거절");
  expect(transferStatus("changed")).toContain("바뀌");
  expect(transferStatus("used")).toContain("사용");
  expect(transferStatus()).toContain("만료");
});
