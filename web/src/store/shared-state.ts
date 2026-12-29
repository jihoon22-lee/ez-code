// The pins and composer drafts this user's browsers share through the
// Daemon (lib/shared-sync.ts has the rules, lib/shared-sync-engine.ts runs
// them). This file gives the engine the page: the UI store's drafts and
// pins, the Daemon's routes, the stream, and a place for the books.
import { api } from "../lib/api";
import { safeStorage, trySetItem } from "../lib/safe-storage";
import { onSharedEdit } from "../lib/shared-edits";
import { createSharedSync, type SharedAnswer, type SharedKind, type SharedWriteAnswer } from "../lib/shared-sync-engine";
import { parseBook, type SyncBook } from "../lib/shared-sync";
import { streamBus, useAppStore } from "./app-store";
import { adoptDraftParts, draftsForSync, syncDraft, unpackDraft } from "./draft-references";
import { readMemory } from "./composer-memory";
import { heldRequestText } from "./held-requests";
import { mergeValues, onStoreSwitch, sessionScope, visibleValues } from "./session-storage";
import { keepsSessionState } from "./session-lifecycle";
import { adoptSharedDrafts, adoptSharedPins, useUI } from "./ui-store";
import { withheldQueueTexts } from "./withheld-queue-texts";

/** A Daemon with GET /api/shared, PUT /api/sessions/{key}/draft and /pin, and the `shared` event. */
export const SHARED_STATE_FEATURE = "shared-state-v1";
/**
 * A Daemon whose `shared` events carry a pin or a cleared draft, that reads
 * one session's rows, and that clears a session's draft as it takes a prompt
 * sent with `clearDraft`. Without it (a v0.9.0 Daemon) the page reads the
 * whole list for every event and clears a sent draft with its own request.
 */
export const SHARED_ROWS_FEATURE = "shared-state-v2";
/** What this browser has seen of the Daemon's copy and what it has still to send; one for all its tabs. */
export const SHARED_BOOKS_STORAGE_KEY = "ez-code-shared-sync-v1";
/** How long the page waits after sessions appear before it sends what it held back for them. */
const LISTED_SYNC_MS = 1_000;
/** The longest draft sent with keepalive: at most three bytes a character, well under the browser's 64 KiB. */
const KEEPALIVE_DRAFT_CHARS = 8_000;

// Storage that is blocked or full keeps the books for this page only.
// Cache the parsed books in memory so keystrokes don't re-read + JSON.parse
// localStorage on every character; invalidated on storage events & store switch.
let memoryBooks: unknown = null;
let storageRefused = false;
let rawCacheLoaded = false;

function invalidateRawBooksCache() {
  rawCacheLoaded = false;
}

function rawBooks(): unknown {
  if (storageRefused) return memoryBooks;
  if (rawCacheLoaded) return memoryBooks;
  try {
    const raw = safeStorage()?.getItem(SHARED_BOOKS_STORAGE_KEY);
    memoryBooks = raw ? JSON.parse(raw) : null;
    rawCacheLoaded = true;
  } catch {
    // Unreadable: what this page remembers.
  }
  return memoryBooks;
}

function loadBooks() {
  const all = rawBooks() as Partial<Record<SharedKind, SyncBook>> | null;
  const active = (raw: unknown) => {
    const book = parseBook(raw);
    return { seen: visibleValues(book.seen), dirty: visibleValues(book.dirty) };
  };
  return { drafts: active(all?.drafts), pins: active(all?.pins) };
}

function saveBooks(books: Record<SharedKind, SyncBook>) {
  const all = rawBooks() as Partial<Record<SharedKind, SyncBook>> | null;
  const merge = (kind: SharedKind) => {
    const old = parseBook(all?.[kind]);
    return { seen: mergeValues(old.seen, books[kind].seen), dirty: mergeValues(old.dirty, books[kind].dirty) };
  };
  memoryBooks = { drafts: merge("drafts"), pins: merge("pins") };
  rawCacheLoaded = true;
  // What is stored is older than the page's copy from the first refused write on.
  storageRefused = !trySetItem(safeStorage(), SHARED_BOOKS_STORAGE_KEY, JSON.stringify(memoryBooks));
}

const sessionPath = (session: string, part: string) => `/api/sessions/${encodeURIComponent(session)}/${part}`;

async function readShared(path: string) {
  const result = await api<SharedAnswer & { stores?: Record<string, string> }>(path);
  if (result.stores && Object.entries(result.stores).some(([id, scope]) => sessionScope(id + "~") !== scope)) {
    throw new Error("세션 저장소 변경 확인 중");
  }
  return {
    ...result,
    drafts: result.drafts?.map((row) => ({ ...row, text: syncDraft(row.text, row.hasReferences) })),
  };
}

export const sharedSync = createSharedSync({
  enabled: () => {
    const { authState, features } = useAppStore.getState();
    return authState === "authenticated" && features.includes(SHARED_STATE_FEATURE);
  },
  read: () => readShared("/api/shared"),
  writeDraft: (session, value, ifAbsent, leaving) => {
    const { text, hasReferences } = unpackDraft(value);
    return api<SharedWriteAnswer>(sessionPath(session, "draft"), {
      method: "PUT", sessionStore: sessionScope(session),
      body: { text, ifAbsent, ...(hasReferences && { hasReferences }) },
      // A browser lets a request outlive its page only while all such
      // requests stay under 64 KiB; a longer draft is sent the plain way.
      keepalive: leaving && text.length <= KEEPALIVE_DRAFT_CHARS,
    });
  },
  writePin: (session, pinned, ifAbsent, leaving) =>
    api<SharedWriteAnswer>(sessionPath(session, "pin"), { method: "PUT", sessionStore: sessionScope(session), body: { pinned, ifAbsent }, keepalive: leaving }),
  drafts: () => draftsForSync(useUI.getState().drafts),
  pins: () => useUI.getState().pinnedSessions,
  adoptDrafts: (changes) => {
    const texts = new Map<string, string>();
    for (const [key, value] of changes) {
      const { text, hasReferences } = unpackDraft(value);
      adoptDraftParts(key, hasReferences);
      texts.set(key, text);
    }
    adoptSharedDrafts(texts);
  },
  adoptPins: adoptSharedPins,
  // The composer holds the text of a prompt whose send failed, linked to its
  // request ID (in this page, or stored for after a reload), or the text of
  // a queue add whose outcome is unknown and not followed. On another device
  // it would be a plain draft, sent again under a new ID.
  withheld: (session, value) => {
    const { text } = unpackDraft(value);
    return readMemory(session).restored?.draft === text || heldRequestText(session) === text || withheldQueueTexts.withheld(session, text);
  },
  known: (session) => session in useAppStore.getState().sessionsByKey,
  loadBooks,
  saveBooks,
  setTimer: (fn, ms) => setTimeout(fn, ms),
  clearTimer: (id) => clearTimeout(id as ReturnType<typeof setTimeout>),
  rows: () => useAppStore.getState().features.includes(SHARED_ROWS_FEATURE),
  readSession: (session) => readShared(`/api/shared?session=${encodeURIComponent(session)}`),
});

let started = false;

/** Connects the sync to the page. Called once, when the app starts. */
export function startSharedState() {
  if (started) return;
  started = true;
  onStoreSwitch(() => {
    invalidateRawBooksCache();
    sharedSync.stop();
    queueMicrotask(() => void sharedSync.sync());
  }, "before");
  onSharedEdit((kind, session, cleared) => sharedSync.edited(kind, session, cleared));
  streamBus.onShared((change) => void sharedSync.changed(change));
  // What changed while the stream was out is read again.
  streamBus.onResync(() => void sharedSync.sync());
  keepsSessionState({ name: "shared pins and drafts", partitioned: true, drop: sharedSync.forget, sessions: () => sharedSync.sessions() });

  let listed: ReturnType<typeof setTimeout> | null = null;
  useAppStore.subscribe((state, before) => {
    // Signed in, or the Daemon's features are known now (they arrive with the state).
    if (state.authState !== before.authState || state.features.join() !== before.features.join()) void sharedSync.sync();
    // Sessions appeared that something was held back for.
    if (state.sessionsByKey !== before.sessionsByKey && sharedSync.waiting() && listed === null) {
      listed = setTimeout(() => {
        listed = null;
        void sharedSync.sync();
      }, LISTED_SYNC_MS);
    }
  });
  void sharedSync.sync();

  if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
    window.addEventListener("storage", (e) => {
      if (e.key === SHARED_BOOKS_STORAGE_KEY || e.key === null) invalidateRawBooksCache();
    });
    // An edit still resting is sent before the page goes away. A phone that
    // puts the browser in the background often gives no pagehide, and may
    // never run the page's timers again: hidden counts as going away. If the
    // request does not make it, the books say so to the next page.
    window.addEventListener("pagehide", () => sharedSync.flush());
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", () => {
        if (document.visibilityState === "hidden") sharedSync.flush();
      });
    }
  }
}
