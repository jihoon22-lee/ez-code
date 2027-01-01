// Going back to a screen shows the part of it that was seen last. Opened anew,
// it starts at its top.
import { useCallback } from "react";
import { cameBack } from "../store/navigation";

/** How far each screen was scrolled when it was seen last. */
const tops = new Map<string, number>();

/** How long a list that is read again may take to be as long as it was. */
const WAIT_MS = 3000;

/** For the part of a screen that scrolls. What shows there by another name has a place of its own. */
export function useKeptScroll(screen: string) {
  return useCallback((box: HTMLElement | null) => {
    if (!box) return;
    const top = cameBack() ? (tops.get(screen) ?? 0) : 0;
    tops.set(screen, top);
    const began = performance.now();
    let frame = 0;
    const show = () => {
      box.scrollTop = top;
      frame = box.scrollTop < top - 1 && performance.now() - began < WAIT_MS ? requestAnimationFrame(show) : 0;
    };
    show();

    const listening = new AbortController();
    const on = (kind: string, run: () => void) => box.addEventListener(kind, run, { passive: true, signal: listening.signal });
    on("scroll", () => {
      if (!frame) tops.set(screen, box.scrollTop);
    });
    // The user looks elsewhere already.
    const leave = () => {
      cancelAnimationFrame(frame);
      frame = 0;
    };
    for (const kind of ["wheel", "touchstart", "pointerdown", "keydown"]) on(kind, leave);
    return () => {
      leave();
      listening.abort();
    };
  }, [screen]);
}
