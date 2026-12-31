import { expect, it } from "vitest";
import { answeredBody, type WaitingTransfer } from "./boundary-transfers";

const now = { epoch: "e2", generation: "g2" };

it("keeps the exact text, files and references, and puts in the answer to this question only", () => {
  const first = { text: "original", requestId: "r1", epoch: "e1", generation: "g1", clearDraft: true, attachments: [{ name: "one" }],
    native: { references: [{ value: "one", kind: "file", workspace: "a" }], delivery: "steer", grants: ["stale"], consent: "remember" } };
  const held = { id: "new", entry: { requestId: "r1", sentBody: first } } as unknown as WaitingTransfer;
  const kept = { text: "original", requestId: "r1", ...now, attachments: first.attachments };
  const native = { references: first.native.references, delivery: "steer" };
  expect(answeredBody(held, now, "once")).toEqual({ ...kept, native: { ...native, grants: ["new"], consent: "once" } });
  expect(answeredBody(held, now, "remember")).toEqual({ ...kept, native: { ...native, grants: ["new"], consent: "remember" } });
  // To be asked anew.
  expect(answeredBody(held, now)).toEqual({ ...kept, native });
  expect(first.native.grants).toEqual(["stale"]);
  held.entry.requestId = "r2";
  expect(() => answeredBody(held, now)).toThrow();
});
