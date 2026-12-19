// What the page keeps per session, and the one place it is cleaned from.
//
// A session ends for the page in two ways: the Daemon reports its removal, or
// a state arrives that proves it gone (`sessionSurvival`). Each store that
// keeps something per session says so here, so both ways clean all of them,
// and a store added later cannot be forgotten by one of the two.
import { onStoreSwitch } from "./session-storage";
import { noteSessionRemoved, providerOfSessionKey, sessionSurvival } from "./removed-sessions";

export interface SessionKeptState {
  /** What is kept, for messages and tests. */
  name: string;
  /** Storage-backed stores retain inactive entries in their own namespaces. */
  partitioned?: boolean;
  /** Forgets one session. */
  drop(sessionKey: string): void;
  /**
   * The sessions something is kept for. A store that leaves this out is
   * cleaned only when the Daemon reports a removal: it is small and bounded,
   * and a list of sessions is not what its entries live by.
   */
  sessions?(): Iterable<string>;
}

const kept: SessionKeptState[] = [];

onStoreSwitch((changed) => {
  for (const state of kept) {
    if (!state.sessions || state.partitioned) continue;
    for (const key of [...state.sessions()]) if (changed.has(providerOfSessionKey(key))) state.drop(key);
  }
}, "before");

/** Registers a store; returns how to take it out again (for tests). */
export function keepsSessionState(state: SessionKeptState): () => void {
  kept.push(state);
  return () => {
    const at = kept.indexOf(state);
    if (at >= 0) kept.splice(at, 1);
  };
}

/** The names of the registered stores. */
export function sessionKeptStates(): string[] {
  return kept.map((state) => state.name);
}

/** The Daemon reported the session removed (or the user deleted it here). */
export function sessionRemoved(sessionKey: string) {
  noteSessionRemoved(sessionKey);
  for (const state of kept) state.drop(sessionKey);
}

/**
 * A whole state arrived. Whatever is kept for a session it proves gone is
 * dropped; returns the rule that decided, for the caller's own use.
 */
export function sessionsListed(sessionKeys: Iterable<string>, registeredProviders: Iterable<string>): (sessionKey: string) => boolean {
  const survives = sessionSurvival(sessionKeys, registeredProviders);
  for (const state of kept) {
    if (!state.sessions) continue;
    for (const key of [...state.sessions()]) if (!survives(key)) state.drop(key);
  }
  return survives;
}
