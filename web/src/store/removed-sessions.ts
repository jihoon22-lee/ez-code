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

/** The provider part of a session key ("provider~native"); "" when there is none. */
export function providerOfSessionKey(key: string): string {
  const at = key.indexOf("~");
  return at < 0 ? "" : key.slice(0, at);
}

/**
 * The check "may this session still exist?" against one snapshot, for state
 * held per session key (pending prompts, unsettled queue adds). A key in the
 * snapshot exists. A missing key is gone only when that is proven: its
 * provider is not registered, its provider did list sessions (just not this
 * one), or the Daemon reported the removal. A registered provider without any
 * row has not listed yet (for example right after a Daemon restart) and keeps
 * its keys.
 */
export function sessionSurvival(snapshotKeys: Iterable<string>, registeredProviders: Iterable<string>): (key: string) => boolean {
  const known = new Set(snapshotKeys);
  const registered = new Set(registeredProviders);
  const listed = new Set([...known].map(providerOfSessionKey));
  return (key) => {
    if (known.has(key)) return true;
    const provider = providerOfSessionKey(key);
    return registered.has(provider) && !listed.has(provider) && !wasSessionRemoved(key);
  };
}

/** A key seen again in a snapshot is live (a fork or import may reuse it). */
export function forgetRemovedSessions(present: Iterable<string>) {
  for (const key of present) removed.delete(key);
}
