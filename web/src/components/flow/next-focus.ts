// Where the focus goes when the button that had it went with the step it took.
import type { FlowRowName } from "./flow-step";

/** That row of the card, or the heading of a card that is folded. */
export function flowRow(name: FlowRowName): HTMLElement | null {
  // The card of a task lies over the one of the change tool, and comes later in the page.
  return Array.from(document.querySelectorAll<HTMLElement>(`[data-flow-row="${name}"], [data-flow-fold]`)).at(-1) ?? null;
}

/**
 * Gives a focus that was lost to the button for what comes next in `place`, or
 * else to `or`, once the page has drawn what is there now.
 */
export function focusNext(place: HTMLElement | null, or = place) {
  requestAnimationFrame(() => {
    if (document.activeElement !== document.body) return;
    (place?.querySelector<HTMLElement>("[data-next-step]") ?? or)?.focus({ preventScroll: true });
  });
}
