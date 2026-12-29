// A draft may have parts kept only in the page that selected them. The
// only persisted fact is whether such parts existed. No file names, bytes,
// workspace references, transfer decisions or request IDs are stored here.
import { useSyncExternalStore } from "react";
import { safeStorage, trySetItem } from "../lib/safe-storage";
import { noteSharedEdit } from "../lib/shared-edits";
import { onStoreSwitch, storedSession, visibleKey } from "./session-storage";

export const DRAFT_REFERENCES_KEY = "ez-code-draft-references-v1";
function readFlags(): Set<string> {
  try {
    const raw = JSON.parse(safeStorage()?.getItem(DRAFT_REFERENCES_KEY) ?? "[]");
    if (Array.isArray(raw)) return new Set(raw.filter((key): key is string => typeof key === "string"));
  } catch { /* storage denied or not readable */ }
  return new Set();
}

let flags = readFlags();
const missing = new Set(flags);
const listeners = new Set<() => void>();
const notify = () => { for (const fn of listeners) fn(); };
function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => { listeners.delete(fn); };
}
onStoreSwitch(notify);
if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
  window.addEventListener("storage", (event) => {
    if (event.key !== null && event.key !== DRAFT_REFERENCES_KEY) return;
    const next = readFlags();
    for (const key of next) if (!flags.has(key)) missing.add(key);
    for (const key of flags) if (!next.has(key)) missing.delete(key);
    flags = next;
    notify();
  });
}

function record(owner: string, present: boolean) {
  if (present === flags.has(owner)) return false;
  if (present) flags.add(owner);
  else flags.delete(owner);
  const latest = readFlags();
  if (present) latest.add(owner);
  else latest.delete(owner);
  trySetItem(safeStorage(), DRAFT_REFERENCES_KEY, JSON.stringify([...latest]));
  return true;
}

export function draftPartsChanged(session: string, present: boolean, scope?: string) {
  const owner = storedSession(session, scope);
  if (missing.has(owner)) return; // only the user can resolve a missing part
  if (record(owner, present) && visibleKey(owner)) noteSharedEdit("drafts", session);
}

export function draftPartsEvicted(owner: string) {
  if (flags.has(owner)) {
    missing.add(owner);
    notify();
  }
}

export function dropDraftParts(session: string) {
  const owner = storedSession(session);
  record(owner, false);
  if (missing.delete(owner)) notify();
}

export function adoptDraftParts(session: string, present: boolean) {
  const owner = storedSession(session);
  record(owner, present);
  if (present) missing.add(owner);
  else missing.delete(owner);
  notify();
}

export function resolveDraftParts(session: string, selected: boolean) {
  const owner = storedSession(session);
  if (!missing.delete(owner)) return;
  draftPartsChanged(session, selected);
  notify();
}

export function missingDraftParts(session: string) {
  return missing.has(storedSession(session));
}
export function useMissingDraftParts(session: string) {
  return useSyncExternalStore(subscribe, () => missingDraftParts(session));
}

// The existing sync planner compares strings. Keep the presence bit in
// that comparison even for a draft with no text. The private prefix is
// escaped here and removed before any display, storage or network write.
export function syncDraft(text: string, hasReferences = false) {
  return hasReferences ? "\0r" + text : text.startsWith("\0") ? "\0t" + text : text;
}
export function unpackDraft(value: string) {
  return { text: value.startsWith("\0") ? value.slice(2) : value, hasReferences: value.startsWith("\0r") };
}
export function draftsForSync(texts: Record<string, string>) {
  const values: Record<string, string> = {};
  for (const [key, text] of Object.entries(texts)) values[key] = syncDraft(text);
  for (const owner of flags) {
    const key = visibleKey(owner);
    if (key) values[key] = syncDraft(texts[key] ?? "", true);
  }
  return values;
}
export function markedDrafts() {
  return [...flags].map(visibleKey).filter((key) => key !== undefined);
}
