import { useLayoutEffect, useState, type KeyboardEvent, type RefObject } from "react";
import { useUI } from "../store/ui-store";

/**
 * The width the strip gets back when the list of all tabs goes: that of its
 * button with the gap beside it, or of the whole box that is there only for it.
 */
function listRoom(strip: HTMLElement | null): number {
  const list = strip?.querySelector<HTMLElement>("[data-overflow-list]");
  const box = list?.parentElement;
  if (!list || !box) return 0;
  if (box !== strip && box.childElementCount === 1) return box.getBoundingClientRect().width;
  return list.getBoundingClientRect().width + (parseFloat(getComputedStyle(box).columnGap) || 0);
}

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
      // The list of all tabs is there only while they do not fit, and would
      // keep itself there by the room it takes.
      const overflowing = el.scrollWidth > el.clientWidth + Math.max(1, Math.ceil(listRoom(el.parentElement)));
      const start = !reducedMotion && overflowing && el.scrollLeft > 1;
      const end = !reducedMotion && overflowing && el.scrollLeft + el.clientWidth < el.scrollWidth - 1;
      setEdges((p) => (p.overflowing === overflowing && p.start === start && p.end === end ? p : { overflowing, start, end }));
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    // A new title makes its tab wider or narrower, and the strip stays as wide as it is.
    for (const tab of el.children) ro.observe(tab);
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
 * another tab and open it. Without `open` they only move the focus, for tabs
 * that load something: one is passed on the way to the next. Returns true when
 * the key was handled.
 */
export function rovingKey(e: KeyboardEvent<HTMLElement>, open = true): boolean {
  const list = e.currentTarget.closest('[role="tablist"]');
  if (!list) return false;
  const tabs = Array.from(list.querySelectorAll<HTMLElement>('[role="tab"]'));
  const i = tabs.indexOf(e.currentTarget);
  const n = tabs.length;
  let next = -1;
  if (e.key === "ArrowRight") next = (i + 1) % n;
  else if (e.key === "ArrowLeft") next = (i - 1 + n) % n;
  else if (e.key === "Home") next = 0;
  else if (e.key === "End") next = n - 1;
  if (next < 0 || i < 0) return false;
  e.preventDefault();
  tabs[next].focus();
  if (open) tabs[next].click();
  return true;
}
