import { mergeDraft } from "../../lib/draft-merge";
import { onStoreSwitch, sessionStorageView, mergeValues, visibleValues, storedSession, updateInactive, sessionScope } from "../session-storage";
import { noteSharedEdit } from "../../lib/shared-edits";
import { adoptDraftValues, applyDraftChanges, DRAFT_LIMIT, parseDrafts, sameDrafts } from "../draft-sync";
import { heldDraftChanged } from "../held-requests";
import { withheldQueueTexts } from "../withheld-queue-texts";
import type { UISlice, UIStore } from "./state";

/**
 * Per-session text drafts: in memory, stored under their own key (bounded
 * LRU) and shared with the other tabs of this browser (see draft-sync.ts).
 */
export interface DraftsSlice {
  drafts: Record<string, string>;
  setDraft: (sessionKey: string, text: string) => void;
  clearDraft: (sessionKey: string) => void;
}

export const DRAFTS_STORAGE_KEY = "ez-code-drafts-v1";
let draftSaveTimer: number | null = null;

// The store this slice is part of, for the drafts other tabs or the Daemon hand over.
let store: UIStore | null = null;

function loadStoredDrafts(): Record<string, string> {
  if (typeof window === "undefined") return {};
  try {
    const raw = sessionStorageView(window.localStorage)?.getItem(DRAFTS_STORAGE_KEY) ?? null;
    if (raw) {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === "object") return parsed as Record<string, string>;
    }
    // Migrate legacy drafts from ez-code-ui-v4 if present
    const legacy = window.localStorage.getItem("ez-code-ui-v4");
    if (legacy) {
      const parsed = JSON.parse(legacy) as { state?: { drafts?: Record<string, string> } };
      if (parsed?.state?.drafts && typeof parsed.state.drafts === "object") {
        // Nothing is stored under the drafts key yet: these count as this
        // tab's edits, so the first save stores them instead of dropping them.
        for (const [key, text] of Object.entries(parsed.state.drafts)) {
          if (typeof text === "string" && text) draftChanges.set(key, text);
        }
        return parsed.state.drafts;
      }
    }
  } catch { /* ignore storage errors */ }
  return {};
}

// What this tab typed or cleared since it last saved (see draft-sync.ts).
const draftChanges = new Map<string, string | null>();

function readStoredDrafts(): Record<string, string> {
  return parseDrafts(sessionStorageView(window.localStorage)?.getItem(DRAFTS_STORAGE_KEY) ?? null);
}

/** Saves this tab's draft edits into what is stored now, other tabs' drafts included. */
export function flushDrafts() {
  if (typeof window === "undefined") return;
  if (draftSaveTimer !== null) window.clearTimeout(draftSaveTimer);
  draftSaveTimer = null;
  if (draftChanges.size === 0) return;
  try {
    const stored = readStoredDrafts();
    const merged = applyDraftChanges(stored, draftChanges);
    if (!sameDrafts(stored, merged)) sessionStorageView(window.localStorage)?.setItem(DRAFTS_STORAGE_KEY, JSON.stringify(merged));
    draftChanges.clear();
  } catch {
    // Storage is full or unavailable: the edits stay for the next save.
    return;
  }
  adoptStoredDrafts();
}

/** Shows the drafts other tabs stored; what this tab has not saved yet stays on top. */
export function adoptStoredDrafts() {
  if (typeof window === "undefined" || !store) return;
  let merged: Record<string, string>;
  try {
    // Only a save drops drafts over the limit; showing what is stored does not.
    merged = adoptDraftValues(readStoredDrafts(), draftChanges);
  } catch {
    return;
  }
  if (!sameDrafts(store.getState().drafts, merged)) store.setState({ drafts: merged });
}

/**
 * Takes over drafts as the Daemon holds them ("" removes one). This is not
 * an edit of this tab: it goes straight into what is stored, where the
 * other tabs of this browser find it.
 */
export function adoptSharedDrafts(changes: ReadonlyMap<string, string>) {
  const fromDaemon = new Map<string, string | null>();
  for (const [key, text] of changes) fromDaemon.set(key, text || null);
  let stored = false;
  if (typeof window !== "undefined") {
    try {
      const before = readStoredDrafts();
      const merged = adoptDraftValues(before, fromDaemon);
      if (!sameDrafts(before, merged)) sessionStorageView(window.localStorage)?.setItem(DRAFTS_STORAGE_KEY, JSON.stringify(merged));
      stored = true;
    } catch {
      // Storage is full or unavailable: they are shown from memory.
    }
  }
  if (stored) adoptStoredDrafts();
  else store?.setState((s) => ({ drafts: adoptDraftValues(s.drafts, fromDaemon) }));
}

function noteDraftChange(sessionKey: string, text: string | null) {
  // A held first prompt's request ID is stored only while the draft is it,
  // and text put back after an unfollowed queue add is held back as long.
  heldDraftChanged(sessionKey, text ?? "");
  withheldQueueTexts.draftChanged(sessionKey, text ?? "");
  noteSharedEdit("drafts", sessionKey, text === null);
  if (typeof window === "undefined") return;
  // Re-inserting keeps the edits in the order they were made.
  draftChanges.delete(sessionKey);
  draftChanges.set(sessionKey, text);
  if (draftSaveTimer !== null) window.clearTimeout(draftSaveTimer);
  draftSaveTimer = window.setTimeout(flushDrafts, 300);
}

// If a save was refused, park the edit in this tab as well. A switch
// must never offer the previous store's draft to the new session.
let pendingByStore: Record<string, string | null> = {};

/** A refused request or a successful queue edit can land after the user
 * changed stores. Recover in its original namespace without editing the
 * current draft or starting shared sync on the wrong session. */
export function restoreInactiveDraft(key: string, scope: string, text: string): boolean {
  if (sessionScope(key) === scope) return false;
  const owner = storedSession(key, scope);
  let next = mergeDraft(pendingByStore[owner] ?? "", text);
  if (next && !updateInactive<string>(DRAFTS_STORAGE_KEY, owner, (stored) => {
    next = mergeDraft(stored ?? "", next);
    return next;
  })) {
    pendingByStore[owner] = next;
  } else {
    delete pendingByStore[owner];
  }
  return true;
}

onStoreSwitch(() => {
  flushDrafts();
  pendingByStore = mergeValues(pendingByStore, Object.fromEntries(draftChanges));
  draftChanges.clear();
}, "before");
onStoreSwitch(() => {
  for (const [key, value] of Object.entries(visibleValues(pendingByStore))) draftChanges.set(key, value);
  let saved: Record<string, string> = {};
  try { saved = readStoredDrafts(); } catch { /* keep pending edits */ }
  store?.setState({ drafts: adoptDraftValues(saved, draftChanges) });
});

export const createDraftsSlice: UISlice<DraftsSlice> = (set, _get, api) => {
  store = api;
  return {
    drafts: loadStoredDrafts(),
    setDraft: (sessionKey, text) =>
      set((s) => {
        const next = { ...s.drafts };
        // Always delete first so re-inserting refreshes MRU order (true LRU eviction).
        delete next[sessionKey];
        if (text) {
          next[sessionKey] = text;
          const keys = Object.keys(next);
          if (keys.length > DRAFT_LIMIT) {
            delete next[keys[0]];
          }
        }
        noteDraftChange(sessionKey, text || null);
        return { drafts: next };
      }),
    clearDraft: (sessionKey) =>
      set((s) => {
        // Noted even when this tab holds no draft: another tab may have stored one.
        noteDraftChange(sessionKey, null);
        if (!(sessionKey in s.drafts)) return s;
        const next = { ...s.drafts };
        delete next[sessionKey];
        return { drafts: next };
      }),
  };
};
