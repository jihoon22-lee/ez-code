import { useSyncExternalStore } from "react";

// One query and one listener, however many components ask.
const query = typeof window !== "undefined" ? window.matchMedia?.("(pointer: coarse)") : undefined;
let coarse = Boolean(query?.matches);
const listeners = new Set<() => void>();
query?.addEventListener("change", (e) => {
  coarse = e.matches;
  for (const changed of listeners) changed();
});
function subscribe(changed: () => void) {
  listeners.add(changed);
  return () => listeners.delete(changed);
}

/** True on a touch-first device. */
export function useCoarsePointer(): boolean {
  return useSyncExternalStore(subscribe, () => coarse, () => false);
}
