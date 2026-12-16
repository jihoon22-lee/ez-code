import { useEffect, useRef, type RefObject } from "react";

/** Places where Escape belongs to what the user is typing in, not to the overlay around it. */
const KEEPS_ESCAPE = ".xterm, .cm-editor";

/**
 * Whether a keydown inside the phone's drawer or tools sheet closes it: an
 * Escape that nothing inside took first. A menu or dialog opened from the
 * overlay closes itself on Escape and marks the event handled, a terminal
 * or code editor uses the key itself, and an IME uses it to drop what is
 * being composed.
 */
export function closesOverlay(e: {
  key: string;
  defaultPrevented: boolean;
  isComposing?: boolean;
  target: unknown;
}): boolean {
  if (e.key !== "Escape" || e.defaultPrevented || e.isComposing) return false;
  const target = e.target as { closest?: (selector: string) => unknown } | null;
  return !target?.closest?.(KEEPS_ESCAPE);
}

/**
 * Moves focus into an overlay when it opens and back to what had it (the
 * control that opened it) when it closes. The overlay element itself takes
 * focus (it needs tabIndex -1): its content may still be loading.
 */
export function useOverlayFocus(open: boolean, overlay: RefObject<HTMLElement | null>) {
  const opener = useRef<HTMLElement | null>(null);
  useEffect(() => {
    if (!open) return;
    const node = overlay.current;
    const active = document.activeElement;
    opener.current = active instanceof HTMLElement && !node?.contains(active) ? active : null;
    node?.focus({ preventScroll: true });
    return () => {
      const back = opener.current;
      opener.current = null;
      // Only when focus is still in the overlay (or was dropped with it):
      // a control the user moved to meanwhile keeps it.
      const now = document.activeElement;
      const lost = !now || now === document.body || Boolean(node?.contains(now));
      if (back?.isConnected && lost) back.focus({ preventScroll: true });
    };
  }, [open, overlay]);
}

const TABBABLE =
  'a[href], button, input, select, textarea, summary, [tabindex], [contenteditable=""], [contenteditable="true"]';

/**
 * Where a Tab or Shift+Tab goes when the overlay keeps focus inside: the
 * element to focus instead of the browser's own next stop, or null to let the
 * browser move on. `items` are the overlay's tab stops in order; `active` is
 * what has focus now; `overlay` is the dialog element, which takes focus when
 * it opens.
 */
export function tabWrapTarget<T>(items: readonly T[], active: unknown, shift: boolean, overlay: T): T | null {
  if (items.length === 0) return overlay;
  const first = items[0];
  const last = items[items.length - 1];
  // On the overlay itself the browser's own order is right going forward and
  // would leave the overlay going back.
  if (active === overlay) return shift ? last : null;
  if (shift && active === first) return last;
  if (!shift && active === last) return first;
  return null;
}

/** The overlay's tab stops that can take focus now. */
function tabStops(overlay: HTMLElement): HTMLElement[] {
  return Array.from(overlay.querySelectorAll<HTMLElement>(TABBABLE)).filter(
    (node) =>
      node.tabIndex >= 0 &&
      !(node as HTMLButtonElement).disabled &&
      !node.closest("[inert], [hidden]") &&
      node.getClientRects().length > 0 &&
      getComputedStyle(node).visibility !== "hidden",
  );
}

/**
 * Keeps Tab and Shift+Tab inside an open drawer or sheet. A keydown from a
 * menu or dialog that opened from the overlay (rendered elsewhere in the
 * page) is theirs: they keep focus in themselves. Returns whether it moved focus.
 */
export function keepTabInside(e: { key: string; shiftKey: boolean; defaultPrevented: boolean; isComposing?: boolean; target: unknown; preventDefault(): void }, overlay: HTMLElement): boolean {
  if (e.key !== "Tab" || e.defaultPrevented || e.isComposing) return false;
  const target = e.target as Node | null;
  if (!target || !overlay.contains(target)) return false;
  const next = tabWrapTarget(tabStops(overlay), target, e.shiftKey, overlay);
  if (!next) return false;
  e.preventDefault();
  next.focus({ preventScroll: true });
  return true;
}
