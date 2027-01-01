// The text typed on the new-session screen is a draft like a session
// composer's: kept in the drafts store (persisted, shared between tabs) under
// a key of its own, so leaving the screen, switching tabs or reloading does
// not lose it. It is cleared only once the session holds the prompt (see
// store/draft-launch.ts).

/** Drafts key of the new-session screen of a Project ("" when opened without one). */
export function newSessionDraftKey(projectId: string): string {
  // Session keys are provider~native; this one can never be taken for one.
  return `new-session:${projectId}`;
}

/** The text on the screen without what the session got of it: something may have been added meanwhile. */
export function withoutSent(text: string, sent: string): string {
  const now = text.trimStart();
  return now.startsWith(sent) ? now.slice(sent.length).trimStart() : text;
}

export interface DraftStore {
  getState(): {
    drafts: Record<string, string>;
    setDraft(key: string, text: string): void;
    clearDraft(key: string): void;
  };
}

/**
 * Writes or clears a draft. The state changes before anything is stored, so
 * a full or disabled storage costs persistence only; its error must not
 * escape into a keystroke or a send.
 */
export function writeDraft(store: DraftStore, key: string, text: string) {
  try {
    if (text) store.getState().setDraft(key, text);
    else store.getState().clearDraft(key);
  } catch {
    // Kept in memory; the next save tries again.
  }
}
