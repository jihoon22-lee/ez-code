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
