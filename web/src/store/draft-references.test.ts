// @vitest-environment happy-dom
import { afterEach, expect, it } from "vitest";
import { DRAFT_REFERENCES_KEY, adoptDraftParts, draftsForSync, draftPartsChanged, draftPartsEvicted, dropDraftParts,
  markedDrafts, missingDraftParts, resolveDraftParts, syncDraft, unpackDraft } from "./draft-references";
import { selectSessionStores, storedSession } from "./session-storage";

const key = "pv~ses_local";
const scope = "c".repeat(64);
afterEach(() => {
  dropDraftParts(key);
  selectSessionStores([{ id: "pv" }]);
  dropDraftParts(key);
  localStorage.clear();
});

it("keeps literal user text and the presence bit distinct even with a prefix or no text", () => {
  for (const text of ["", "안내", "\0r", "\0tmessage", "\0\0참조"]) {
    for (const hasReferences of [true, false]) {
      expect(unpackDraft(syncDraft(text, hasReferences))).toEqual({ text, hasReferences });
    }
  }
});

it("keeps reference flags bound to the Native store across tab storage events and eviction", () => {
  selectSessionStores([{ id: "pv", storageScope: scope }]);
  draftPartsChanged(key, true);
  expect(JSON.parse(localStorage.getItem(DRAFT_REFERENCES_KEY)!)).toEqual([storedSession(key)]);
  expect(missingDraftParts(key)).toBe(false);
  draftPartsEvicted(storedSession(key));
  expect(missingDraftParts(key)).toBe(true);
  selectSessionStores([{ id: "pv" }]);
  expect(markedDrafts()).toEqual([]);
  expect(draftsForSync({ [key]: "other" })[key]).toBe("other");
  selectSessionStores([{ id: "pv", storageScope: scope }]);
  expect(missingDraftParts(key)).toBe(true);
  resolveDraftParts(key, false);
  expect(markedDrafts()).toEqual([]);
  localStorage.setItem(DRAFT_REFERENCES_KEY, JSON.stringify([storedSession(key)]));
  window.dispatchEvent(new StorageEvent("storage", { key: DRAFT_REFERENCES_KEY }));
  expect(missingDraftParts(key)).toBe(true);
  localStorage.clear();
  window.dispatchEvent(new StorageEvent("storage"));
  expect(missingDraftParts(key)).toBe(false);
});

it("never treats a partially reselected attachment as approval to send", () => {
  adoptDraftParts(key, true);
  draftPartsChanged(key, true);
  draftPartsChanged(key, false);
  expect(missingDraftParts(key)).toBe(true);
  resolveDraftParts(key, true);
  expect(missingDraftParts(key)).toBe(false);
  expect(markedDrafts()).toContain(key);
  draftPartsChanged(key, false);
  expect(markedDrafts()).toEqual([]);
});
