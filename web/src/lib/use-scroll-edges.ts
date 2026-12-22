import { useLayoutEffect, useState, type RefObject } from "react";
import { useUI } from "../store/ui-store";

/**
 * Tracks whether a horizontal scroller overflows and which edges have hidden
 * content, so the edge fade appears only where there is more to scroll to.
 * `items` is how many tabs the scroller holds: measured again when it changes.
 */
export function useScrollEdges(ref: RefObject<HTMLDivElement | null>, items: number) {
  const reducedMotion = useUI((s) => s.reducedMotion);
  const [edges, setEdges] = useState({ overflowing: false, start: false, end: false });
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => {
      const overflowing = el.scrollWidth > el.clientWidth + 1;
      const start = !reducedMotion && overflowing && el.scrollLeft > 1;
      const end = !reducedMotion && overflowing && el.scrollLeft + el.clientWidth < el.scrollWidth - 1;
      setEdges((p) => (p.overflowing === overflowing && p.start === start && p.end === end ? p : { overflowing, start, end }));
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    if (!reducedMotion) {
      el.addEventListener("scroll", measure, { passive: true });
    }
    return () => {
      ro.disconnect();
      if (!reducedMotion) el.removeEventListener("scroll", measure);
    };
  }, [ref, items, reducedMotion]);
  return edges;
}

/**
 * Roving focus inside a tablist: ←/→ (wrapping), Home and End move focus to
 * another tab and activate it. Returns true when the key was handled.
 */
