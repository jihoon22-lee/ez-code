import { providerOfSessionKey } from "./removed-sessions";
import { onStoreSwitch, sessionStorageView, storedSession, updateInactive } from "./session-storage";
import {
  heldRequestFor,
  parseHeldRequests,
  withHeldRequest,
  type HeldBubble,
  type HeldRequest,
} from "../lib/held-request";
import { safeStorage, trySetItem, type StorageLike } from "../lib/safe-storage";
import { readMemory, writeMemory, type ComposerMemory, type RestoredPrompt } from "./composer-memory";
import { checkFailed, getPendingPrompts, onPendingChange, restoreFailed } from "./pending-prompts";

// Keeps the request ID of a held first prompt next to its draft (see
// lib/held-request.ts), and puts the failed bubble and its link to the
// composer back after a reload or in another tab.

export const HELD_REQUESTS_STORAGE_KEY = "ez-code-held-prompts-v1";

export interface HeldRequestDeps {
  storage: () => StorageLike | null;
  pending: (sessionKey: string) => readonly (HeldBubble & { key: string })[];
  onPendingChange: (sessionKey: string, fn: () => void) => () => void;
  restoreFailed: (sessionKey: string, requestId: string, text: string) => string;
  /** Asks the Daemon what became of a failed bubble; the bubble adopts a stored receipt. */
  check: (sessionKey: string, pendingKey: string) => Promise<unknown>;
  memory: (sessionKey: string) => ComposerMemory;
  remember: (sessionKey: string, restored: RestoredPrompt) => void;
}

export function createHeldRequests(deps: HeldRequestDeps) {
  // The bubbles this page follows, by session: its key, the text it holds and
  // the draft as last seen.
  const followed = new Map<string, { pendingKey: string; text: string; draft: string; off: () => void }>();

  function stored(): Record<string, HeldRequest> {
    try {
      return parseHeldRequests(deps.storage()?.getItem(HELD_REQUESTS_STORAGE_KEY) ?? null);
    } catch {
      return {};
    }
  }

  function store(sessionKey: string, held: HeldRequest | null) {
    const all = stored();
    const current = all[sessionKey];
    if (!held && !current) return;
    if (held && current && current.requestId === held.requestId && current.text === held.text) return;
    // A storage that refuses the write costs the protection across a reload
    // only: within the page the bubble itself is the link.
    trySetItem(deps.storage(), HELD_REQUESTS_STORAGE_KEY, JSON.stringify(withHeldRequest(all, sessionKey, held)));
  }

  function unfollow(sessionKey: string) {
    followed.get(sessionKey)?.off();
    followed.delete(sessionKey);
  }

  function sync(sessionKey: string) {
    const link = followed.get(sessionKey);
    if (!link) return;
    const bubble = deps.pending(sessionKey).find((p) => p.key === link.pendingKey);
    if (!bubble) {
      // Its message reached history, or the user discarded it.
      unfollow(sessionKey);
      store(sessionKey, null);
      return;
    }
    store(sessionKey, heldRequestFor(link.draft, link.text, bubble));
  }

  /** Follows the failed bubble the composer of `sessionKey` was just linked to. */
  function follow(sessionKey: string, pendingKey: string, text: string, draft: string) {
    unfollow(sessionKey);
    const off = deps.onPendingChange(sessionKey, () => sync(sessionKey));
    followed.set(sessionKey, { pendingKey, text, draft, off });
    sync(sessionKey);
  }

  /** Every draft write and clear passes through here. */
  function draftChanged(sessionKey: string, draft: string) {
    const link = followed.get(sessionKey);
    if (link) {
      link.draft = draft;
      sync(sessionKey);
    }
  }

  /**
   * Called when the composer of `sessionKey` appears, with its draft. If the
   * draft is still a held prompt whose outcome was open, its failed bubble
   * and the link are put back, and the Daemon is asked what became of it.
   */
  function rehydrate(sessionKey: string, draft: string) {
    if (followed.has(sessionKey)) return;
    const held = stored()[sessionKey];
    if (!held) return;
    if (draft !== held.text) {
      store(sessionKey, null);
      return;
    }
    const memory = deps.memory(sessionKey);
    // A composer holding anything else is not linked (see lib/held-prompt.ts).
    if (memory.restored || memory.attachments.length > 0 || memory.references.length > 0) return;
    const pendingKey = deps.restoreFailed(sessionKey, held.requestId, held.text);
    deps.remember(sessionKey, { key: pendingKey, draft: held.text, attachments: memory.attachments, references: memory.references });
    follow(sessionKey, pendingKey, held.text, draft);
    // Stored already: the bubble becomes the delivered prompt and the composer
    // clears the draft. Unreadable now: it stays failed, and a retry asks again.
    void deps.check(sessionKey, pendingKey).catch(() => undefined);
  }

  /** The text of the prompt stored as held for `sessionKey`, or null. */
  function heldText(sessionKey: string): string | null {
    return stored()[sessionKey]?.text ?? null;
  }

  function pause(providers: ReadonlySet<string>) {
    for (const key of followed.keys()) if (providers.has(providerOfSessionKey(key))) unfollow(key);
  }

  return { follow, draftChanged, rehydrate, heldText, pause };
}

const held = createHeldRequests({
  storage: () => sessionStorageView(safeStorage()),
  pending: (sessionKey) => getPendingPrompts(sessionKey).pending,
  onPendingChange,
  restoreFailed,
  check: checkFailed,
  memory: readMemory,
  remember: (sessionKey, restored) => writeMemory(sessionKey, { restored }),
});

onStoreSwitch(held.pause, "before");
// The first prompt can fail after its pane switched stores. Keep its
// receipt link beside the restored draft, without subscribing the new pane.
export function retainInactiveFirstPrompt(key: string, scope: string, pending: string, text: string) {
  const bubble = getPendingPrompts(key, scope).pending.find((p) => p.key === pending);
  if (!bubble) return;
  const request = heldRequestFor(text, text, bubble);
  if (request) updateInactive(HELD_REQUESTS_STORAGE_KEY, storedSession(key, scope), () => request);
  writeMemory(key, { restored: { key: pending, draft: text, attachments: [], references: [] } }, scope);
}

export const followHeldRequest = held.follow;
export const heldDraftChanged = held.draftChanged;
export const rehydrateHeldRequest = held.rehydrate;
export const heldRequestText = held.heldText;
