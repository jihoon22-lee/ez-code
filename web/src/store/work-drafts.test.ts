// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";

const STORAGE_KEY = "ez-code-work-drafts-v1";
/** The store as a tab that was just loaded has it. */
async function loaded() {
  vi.resetModules();
  return import("./work-drafts");
}

beforeEach(() => sessionStorage.clear());

it("gives back after a reload what was typed, and nothing that was saved", async () => {
  const { draftKey, keepWorkDraft } = await loaded();
  keepWorkDraft(draftKey("note", "n1"), { base: 3, fields: { body: "쓰던 글" } });
  keepWorkDraft(draftKey("task", ""), { base: 0, fields: { title: "새 작업" } });
  keepWorkDraft(draftKey("comment", "t1"), { base: 0, fields: { text: "보낸 글" } });
  keepWorkDraft(draftKey("comment", "t1"), null);
  window.dispatchEvent(new Event("pagehide"));
  const { workDraft } = await loaded();
  expect(workDraft("note:n1")).toEqual({ base: 3, fields: { body: "쓰던 글" } });
  expect(workDraft("task:new")?.fields).toEqual({ title: "새 작업" });
  expect(workDraft("comment:t1")).toBeUndefined();
});

it("keeps the fifty that were typed last", async () => {
  const { keepWorkDraft, workDraft } = await loaded();
  for (let i = 0; i < 52; i += 1) keepWorkDraft(`note:${i}`, { base: 1, fields: { body: String(i) } });
  keepWorkDraft("note:2", { base: 1, fields: { body: "다시" } });
  keepWorkDraft("note:new", { base: 0, fields: { body: "하나 더" } });
  expect([0, 1, 3].map((i) => workDraft(`note:${i}`))).toEqual([undefined, undefined, undefined]);
  expect(["2", "4", "51", "new"].every((id) => workDraft(`note:${id}`))).toBe(true);
});

it("begins without what it cannot read", async () => {
  sessionStorage.setItem(STORAGE_KEY, JSON.stringify({ good: { base: 1, fields: { body: "글", n: 3 } }, bad: { fields: { body: "글" } }, none: null, empty: { base: 1, fields: {} } }));
  const first = await loaded();
  expect(["good", "bad", "none", "empty"].map(first.workDraft)).toEqual([{ base: 1, fields: { body: "글" } }, undefined, undefined, undefined]);
  sessionStorage.setItem(STORAGE_KEY, "{");
  expect((await loaded()).workDraft("good")).toBeUndefined();
});

it("reuses the saved ID only for the same creation in the same project", async () => {
  const s = await loaded();
  const key = s.draftKey("note", "");
  const body = { title: "메모" };
  s.keepWorkDraft(key, { base: 0, fields: body });
  const first = s.attemptCreation(key, "p", body);
  const after = await loaded();
  expect(after.attemptCreation(key, "p", body)).toEqual(first);
  const moved = after.attemptCreation(key, "q", body);
  expect(moved.id).not.toBe(first.id);
  expect(after.attemptCreation(key, "q", { title: "새 메모" }).id).not.toBe(moved.id);
});

it("keeps a pending line across reload, but only the live tab can be sending it", async () => {
  const { keepWorkDraft, attemptCreation } = await loaded();
  const fields = { title: "결과를 기다리는 중", project: "p" };
  const creation = attemptCreation("task:line", "p", { title: fields.title });
  keepWorkDraft("pending-task:" + creation.id, { base: 0, fields, creation, sending: true });
  const { workDraft } = await loaded();
  expect(workDraft("pending-task:" + creation.id)).toEqual({ base: 0, fields, creation });
});
