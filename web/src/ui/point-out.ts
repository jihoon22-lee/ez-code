/**
 * Brings a part of the screen in sight, has it stand out for a moment (its
 * `data-found:` classes) and gives it the focus, for which it needs a tabindex:
 * its buttons come next.
 */
export function pointOut(part: HTMLElement) {
  part.scrollIntoView({ block: "nearest" });
  part.dataset.found = "";
  setTimeout(() => delete part.dataset.found, 1800);
  // After the sheet of a phone has taken it, or a dialog that closes has given it back.
  requestAnimationFrame(() => setTimeout(() => part.focus({ preventScroll: true })));
}
