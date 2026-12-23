// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { LineSpot } from "../lib/review-comments";

const STORAGE_KEY = "ez-code-review-comments-v1";
const at: LineSpot = { side: "new", start: 3, end: 3, lines: ["x"], before: [], after: [] };
const place = { path: "a.go", from: "base" as const, at };

/** The store as a tab that was just loaded has it. */
async function loaded() {
  vi.resetModules();
  return import("./review-comments");
}

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
});
afterEach(() => vi.unstubAllGlobals());

it("keeps comments by Workspace over a reload, until they are dropped", async () => {
  const first = await loaded();
  first.keepComment("w1", { id: "1", ...place, text: "하나" });
  first.keepComment("w1", { id: "2", path: "b.go", from: "unstaged", text: "둘" });
  first.keepComment("w2", { id: "3", ...place, text: "셋" });
  first.keepComment("w1", { id: "1", ...place, text: "고친 하나" });
  first.dropComments("w2", ["3"]);
  const { reviewComments } = await loaded();
  expect(reviewComments("w1").map((c) => c.text)).toEqual(["고친 하나", "둘"]);
  expect(reviewComments("w2")).toEqual([]);
});

it("does not undo what another tab did", async () => {
  const one = await loaded();
  const two = await loaded();
  one.keepComment("w", { id: "1", ...place, text: "첫 탭" });
  two.keepComment("w", { id: "2", ...place, text: "둘째 탭" });
  window.dispatchEvent(new StorageEvent("storage", { key: STORAGE_KEY }));
  expect(one.reviewComments("w").map((c) => c.id)).toEqual(["1", "2"]);
  one.dropComments("w", ["1"]);
  expect(two.reviewComments("w").map((c) => c.id)).toEqual(["1", "2"]);
  two.renumberComments("w", new Map([["1", { start: 9, end: 9 }], ["2", { start: 7, end: 7 }]]));
  expect(two.reviewComments("w")).toMatchObject([{ id: "2", at: { start: 7, end: 7, lines: ["x"] } }]);
});

it("goes on in memory when the browser refuses to store, and says so once", async () => {
  const { keepComment, reviewComments } = await loaded();
  const { useToasts } = await import("./toast-store");
  vi.stubGlobal("localStorage", {
    getItem: () => null,
    setItem() {
      throw new DOMException("full", "QuotaExceededError");
    },
  });
  keepComment("w", { id: "1", ...place, text: "하나" });
  keepComment("w", { id: "2", ...place, text: "둘" });
  expect(reviewComments("w").map((c) => c.id)).toEqual(["1", "2"]);
  expect(useToasts.getState().items.map((t) => t.title)).toEqual(["코멘트를 이 브라우저에 저장하지 못했습니다"]);
});

it("begins without what it cannot read", async () => {
  const good = { id: "1", ...place, text: "글" };
  localStorage.setItem(STORAGE_KEY, JSON.stringify({ w: [good, { ...good, text: 3 }, { ...good, at: { start: 1 } }, null], x: "no", y: null }));
  expect((await loaded()).reviewComments("w")).toEqual([good]);
  localStorage.setItem(STORAGE_KEY, "{");
  expect((await loaded()).reviewComments("w")).toEqual([]);
});

it("loses nothing that was typed when another box opens", async () => {
  const { openComment, typeComment, moveOpenComment, saveOpenComment, reviewComments } = await loaded();
  openComment("w", place);
  typeComment("w", " 여기 ");
  moveOpenComment("w", { ...place, at: { ...at, end: 5 } });
  openComment("w", { path: "b.go", from: "base" });
  expect(reviewComments("w")).toMatchObject([{ path: "a.go", at: { start: 3, end: 5 }, text: "여기" }]);
  // Nothing typed in the second one.
  const [kept] = reviewComments("w");
  openComment("w", kept, kept.text);
  expect(reviewComments("w")).toHaveLength(1);
  typeComment("w", "  ");
  saveOpenComment("w");
  expect(reviewComments("w")).toEqual([kept]);
  openComment("w", kept, kept.text);
  typeComment("w", "고침");
  saveOpenComment("w");
  expect(reviewComments("w")).toEqual([{ ...kept, text: "고침" }]);
});
