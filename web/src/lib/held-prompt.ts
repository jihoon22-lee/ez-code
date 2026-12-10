import type { ComposerReference, RestoredPrompt } from "../store/composer-memory";
import { mergeDraft } from "./draft-merge";

// A prompt that was not sent (a new session's first prompt whose send failed,
// or that waited for a setting) is put into the session's composer. Drafts
// are stored across reloads, unlike the failed bubble, so the text survives
// one. Text the user already had there stays. What keeps a reload from
// sending the prompt twice is in lib/held-request.ts.

export interface HoldDeps {
  draft(sessionKey: string): string;
  setDraft(sessionKey: string, text: string): void;
  memory(sessionKey: string): { attachments: RestoredPrompt["attachments"]; references: ComposerReference[] };
  remember(sessionKey: string, restored: RestoredPrompt): void;
}

/**
 * Puts `text` into the composer of `sessionKey`. With `pendingKey`, the
 * failed bubble of the same prompt: an otherwise empty composer is linked to
 * it, so sending the composer retries the bubble under its request ID instead
 * of sending the prompt a second time. A composer holding anything else is
 * not linked, because that retry would send only the bubble's text and drop
 * the rest.
 */
export function holdPrompt(deps: HoldDeps, sessionKey: string, text: string, pendingKey?: string) {
  const current = deps.draft(sessionKey);
  const next = mergeDraft(current, text);
  if (next !== current) deps.setDraft(sessionKey, next);
  if (!pendingKey || current.trim()) return;
  const { attachments, references } = deps.memory(sessionKey);
  if (attachments.length > 0 || references.length > 0) return;
  deps.remember(sessionKey, { key: pendingKey, draft: next, attachments, references });
}
