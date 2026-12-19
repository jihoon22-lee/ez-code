import { sessionStorageView } from "./session-storage";
import { safeStorage, trySetItem, type StorageLike } from "../lib/safe-storage";

// Text put back into a session's composer after a queue add whose outcome
// could not be established, when too many such adds are kept already to keep
// this one too (store/unsettled-queue.ts). The Daemon may have queued it. On
// another device it would be a plain draft, and sent once more, so it is not
// handed to the drafts this user's browsers share (store/shared-state.ts) for
// exactly as long as the composer holds that text, as a held first prompt is
// not (store/held-requests.ts). Any change of the draft releases it: an edit,
// clearing it, or sending it.

export const WITHHELD_QUEUE_TEXTS_STORAGE_KEY = "ez-code-withheld-queue-texts-v1";
/** At most this many sessions keep one; the oldest goes first. */
export const WITHHELD_QUEUE_TEXT_LIMIT = 16;

export function createWithheldQueueTexts(storage: () => StorageLike | null) {
  // Without storage the page itself still holds the text back.
  let memory: Record<string, string> = {};

  function read(): Record<string, string> {
    const store = storage();
    if (!store) return memory;
    try {
      const parsed: unknown = JSON.parse(store.getItem(WITHHELD_QUEUE_TEXTS_STORAGE_KEY) ?? "{}");
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
      return Object.fromEntries(Object.entries(parsed).filter((e): e is [string, string] => typeof e[1] === "string" && e[1] !== ""));
    } catch {
      return {};
    }
  }

  function write(next: Record<string, string>) {
    const keys = Object.keys(next);
    for (const key of keys.slice(0, Math.max(0, keys.length - WITHHELD_QUEUE_TEXT_LIMIT))) delete next[key];
    memory = next;
    trySetItem(storage(), WITHHELD_QUEUE_TEXTS_STORAGE_KEY, JSON.stringify(next));
  }

  /** Holds `text` back for `session`, before it is put into the composer. */
  function hold(session: string, text: string) {
    if (!text) return;
    const next = { ...read() };
    delete next[session];
    next[session] = text;
    write(next);
  }

  /** Every draft write and clear passes through here: a draft that is no longer the text releases it. */
  function draftChanged(session: string, draft: string) {
    const all = read();
    if (all[session] === undefined || all[session] === draft) return;
    const next = { ...all };
    delete next[session];
    write(next);
  }

  /** Whether `draft` is the text held back for `session`. */
  function withheld(session: string, draft: string): boolean {
    return draft !== "" && read()[session] === draft;
  }

  return { hold, draftChanged, withheld };
}

export const withheldQueueTexts = createWithheldQueueTexts(() => sessionStorageView(safeStorage()));
