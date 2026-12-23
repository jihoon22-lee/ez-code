import { listAll } from "../src/lib/session-list";
import type { Session } from "../src/lib/types";

/** The sessions in the three forms the store keeps them in, for a test that puts them there itself. */
export function sessionState(sessions: Session[]) {
  return { sessions, sessionsByKey: Object.fromEntries(sessions.map((s) => [s.key, s])), listed: listAll([], sessions, {}) };
}
