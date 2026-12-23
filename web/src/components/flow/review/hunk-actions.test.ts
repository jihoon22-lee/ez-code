import { expect, it } from "vitest";
import { hunkRefusal } from "./hunk-actions";

const a = { patch: "--- a/a.ts\n+++ b/a.ts\n@@ -1 +1 @@\n-x\n+y\n" };
const b = { patch: "--- a/b.ts\n+++ b/b.ts\n@@ -1 +1 @@\n-x\n+y\n" };

it("runs only on a hunk that is still on screen", () => {
  expect(hunkRefusal("discard", a.patch, "unstaged", [b, a])).toBeUndefined();
  // The same change in another file, a diff that was read again, none at all.
  expect(hunkRefusal("discard", a.patch, "unstaged", [b])).toMatch(/변경 내용/);
  expect(hunkRefusal("stage", a.patch, "unstaged", [])).toMatch(/변경 내용/);
});

it("matches the action to the side", () => {
  expect(hunkRefusal("stage", a.patch, "unstaged", [a])).toBeUndefined();
  expect(hunkRefusal("unstage", a.patch, "staged", [a])).toBeUndefined();
  for (const [action, side] of [["discard", "staged"], ["stage", "staged"], ["unstage", "unstaged"], ["discard", "base"], ["stage", "base"], ["unstage", "base"]] as const) {
    expect(hunkRefusal(action, a.patch, side, [a]), `${action} ${side}`).toMatch(/사용할 수 없는/);
  }
});
