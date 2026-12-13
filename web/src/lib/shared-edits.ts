// Where the UI store says "the user changed a draft or a pin here" without
// knowing who listens: the sync with the Daemon (store/shared-state.ts)
// reads from the UI store, so the UI store cannot import it.

export type SharedEditKind = "drafts" | "pins";

let listener: ((kind: SharedEditKind, session: string, cleared: boolean) => void) | null = null;

/**
 * Called for every draft write or clear and every pin toggle the user makes
 * on this page. `cleared`: the draft is empty now. The store may not hold
 * the new value yet when this is called.
 */
export function noteSharedEdit(kind: SharedEditKind, session: string, cleared = false) {
  listener?.(kind, session, cleared);
}

export function onSharedEdit(fn: (kind: SharedEditKind, session: string, cleared: boolean) => void) {
  listener = fn;
}
