// A session tab whose key is not in the list is held while its provider may
// still be listing: right after a Daemon restart a provider's rows arrive
// late. The snapshot does not say whether a provider has listed, so a provider
// that is up and answering and still lists nothing is given a grace period.
// After it, "nothing listed" is taken to mean "has no session", and its tabs
// are let go instead of showing a pane that can never load.

import type { Provider } from "../lib/types";

export const EMPTY_PROVIDER_GRACE_MS = 30_000;

export function createEmptyProviderWatch(graceMs = EMPTY_PROVIDER_GRACE_MS) {
  const since = new Map<string, { epoch: string; at: number }>();
  return {
    /**
     * Takes one look at the snapshot. Returns the providers that were up,
     * answering and without a listed session at every look for `graceMs`.
     * Pass only the providers that have an open tab: a provider left out
     * starts its wait again the next time it is passed.
     */
    observe(providers: Pick<Provider, "id" | "epoch" | "lifecycle" | "health">[], listed: ReadonlySet<string>, now: number): Set<string> {
      const settled = new Set<string>();
      const waiting = new Set<string>();
      for (const p of providers) {
        if (p.lifecycle !== "running" || !p.health?.api || listed.has(p.id)) continue;
        waiting.add(p.id);
        const seen = since.get(p.id);
        // A new epoch is a restart: the list starts empty again.
        const start = seen && seen.epoch === p.epoch ? seen.at : now;
        since.set(p.id, { epoch: p.epoch, at: start });
        if (now - start >= graceMs) settled.add(p.id);
      }
      for (const id of [...since.keys()]) {
        if (!waiting.has(id)) since.delete(id);
      }
      return settled;
    },
  };
}
