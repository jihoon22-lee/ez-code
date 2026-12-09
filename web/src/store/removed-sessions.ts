// Sessions the Daemon has definitely removed (its "remove" event). A snapshot
// without a key is not proof on its own: a provider whose list has not loaded
// yet also has no rows. The remove event is, so pruning honours it even then.

const LIMIT = 500;
const removed = new Set<string>();

export function noteSessionRemoved(key: string) {
  removed.delete(key);
  removed.add(key);
  if (removed.size > LIMIT) removed.delete(removed.values().next().value as string);
}

export function wasSessionRemoved(key: string): boolean {
  return removed.has(key);
}

/** A key seen again in a snapshot is live (a fork or import may reuse it). */
export function forgetRemovedSessions(present: Iterable<string>) {
  for (const key of present) removed.delete(key);
}
