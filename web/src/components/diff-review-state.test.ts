import { describe, expect, it } from "vitest";
import { latestRequests } from "./tools/terminal-state";
import { answersDiffTarget, diffOfSelection, hunkActionRefusal, sameDiffTarget, type DiffTarget, type LoadedDiff } from "./diff-review-state";

const a: DiffTarget = { path: "a.ts", staged: false };
const b: DiffTarget = { path: "b.ts", staged: false };
const hunkA = { patch: "--- a/a.ts\n+++ b/a.ts\n@@ -1 +1 @@\n-x\n+y\n" };
const hunkB = { patch: "--- a/b.ts\n+++ b/b.ts\n@@ -1 +1 @@\n-1\n+2\n" };

describe("diff review state", () => {
  it("compares file and side", () => {
    expect(sameDiffTarget(a, { ...a })).toBe(true);
    expect(sameDiffTarget(a, { ...a, staged: true })).toBe(false);
    expect(sameDiffTarget(a, b)).toBe(false);
    expect(sameDiffTarget(a, null)).toBe(false);
    expect(sameDiffTarget(null, null)).toBe(false);
  });

  it("an older answer that arrives last never becomes the selected file's diff", () => {
    // The user opens a.ts, then b.ts; a.ts answers after b.ts.
    const requests = latestRequests();
    let loaded: LoadedDiff<string> | null = null;
    const land = (request: number, target: DiffTarget, resp: string) => {
      if (requests.isLatest(request)) loaded = { target, resp };
    };
    const first = requests.begin();
    const second = requests.begin();
    land(second, b, "diff of b");
    land(first, a, "diff of a");
    expect(diffOfSelection(loaded, b)).toBe("diff of b");
  });

  it("shows no diff while the loaded one belongs to another file or side", () => {
    const loaded: LoadedDiff<string> = { target: a, resp: "diff of a" };
    expect(diffOfSelection(loaded, a)).toBe("diff of a");
    expect(diffOfSelection(loaded, b)).toBeNull();
    expect(diffOfSelection(loaded, { ...a, staged: true })).toBeNull();
    expect(diffOfSelection(loaded, null)).toBeNull();
    expect(diffOfSelection(null, a)).toBeNull();
  });

  it("does not use a response that names another file or side", () => {
    expect(answersDiffTarget({ path: "a.ts", staged: false, side: "unstaged" }, a)).toBe(true);
    expect(answersDiffTarget({ path: "b.ts", staged: false }, a)).toBe(false);
    expect(answersDiffTarget({ path: "a.ts", staged: true }, a)).toBe(false);
    expect(answersDiffTarget({ path: "a.ts", side: "staged" }, a)).toBe(false);
    // An older Daemon that echoes nothing is taken at its word.
    expect(answersDiffTarget({}, a)).toBe(true);
  });

  it("lets a hunk action run only on the selected file's own diff", () => {
    const shownA = { target: a, hunks: [hunkA] };
    expect(hunkActionRefusal("discard", hunkA, a, a, shownA)).toBeUndefined();
    expect(hunkActionRefusal("stage", hunkA, a, a, shownA)).toBeUndefined();
    // The selection moved to b.ts after the confirmation opened for a.ts.
    expect(hunkActionRefusal("discard", hunkA, a, b, { target: b, hunks: [hunkB] })).toMatch(/선택한 파일/);
    // b.ts is selected but the diff on screen is still a.ts's (its answer has not arrived).
    expect(hunkActionRefusal("discard", hunkA, b, b, shownA)).toMatch(/변경 내용/);
    // The diff reloaded and this hunk is no longer in it.
    expect(hunkActionRefusal("discard", hunkA, a, a, { target: a, hunks: [{ patch: "other" }] })).toMatch(/변경 내용/);
    expect(hunkActionRefusal("discard", hunkA, a, a, null)).toMatch(/변경 내용/);
    expect(hunkActionRefusal("discard", hunkA, a, null, shownA)).toMatch(/선택한 파일/);
  });

  it("matches the action to the side", () => {
    const stagedA = { ...a, staged: true };
    const shown = { target: stagedA, hunks: [hunkA] };
    expect(hunkActionRefusal("unstage", hunkA, stagedA, stagedA, shown)).toBeUndefined();
    expect(hunkActionRefusal("discard", hunkA, stagedA, stagedA, shown)).toBeTruthy();
    expect(hunkActionRefusal("stage", hunkA, stagedA, stagedA, shown)).toBeTruthy();
    expect(hunkActionRefusal("unstage", hunkA, a, a, { target: a, hunks: [hunkA] })).toBeTruthy();
  });
});
