import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";

/** How long after its last sign a hand counts as gone. */
const GONE_AFTER_MS = 2000;
/** How soon to look again whether a button or a menu still holds on. */
const LOOK_AGAIN_MS = 250;

/**
 * `value`, or what it was when the user's hand came to `area`, for as long as
 * the hand is there: a mouse that moves or scrolls over it, a button or finger
 * that is down, an open menu of something in it. A list drawn from it does not put
 * another row under the pointer in the moment of the click.
 *
 * It lets go when the mouse leaves and when nothing moved for a while. When
 * the area is scrolled everything moves anyway: it takes the value of that
 * moment and keeps it from there.
 */
export function useHeld<T>(area: RefObject<HTMLElement | null>, value: T): T {
  const [held, setHeld] = useState<{ value: T } | null>(null);
  const latest = useRef(value);
  useLayoutEffect(() => {
    latest.current = value;
  });
  useEffect(() => {
    const node = area.current;
    if (!node) return;
    let holds = false;
    let pressed = false;
    let at = "";
    let timer = 0;
    const later = (ms: number) => {
      window.clearTimeout(timer);
      timer = window.setTimeout(letGo, ms);
    };
    const letGo = () => {
      if (!holds) return;
      if (pressed || node.querySelector("[data-state=open]")) return later(LOOK_AGAIN_MS);
      window.clearTimeout(timer);
      holds = false;
      setHeld(null);
    };
    const used = () => {
      later(GONE_AFTER_MS);
      if (holds) return;
      holds = true;
      setHeld({ value: latest.current });
    };
    const moved = (e: PointerEvent) => {
      // Rows that move under a mouse at rest can send this as well.
      const now = `${e.clientX},${e.clientY}`;
      if (now === at) return;
      at = now;
      used();
    };
    const down = () => {
      pressed = true;
      used();
    };
    const up = () => {
      if (!pressed) return;
      pressed = false;
      later(GONE_AFTER_MS);
    };
    // A finger that is lifted "leaves" before its click arrives.
    const left = (e: PointerEvent) => {
      if (e.pointerType === "mouse") letGo();
    };
    const scrolled = () => {
      if (holds) setHeld((h) => (h && h.value !== latest.current ? { value: latest.current } : h));
    };
    node.addEventListener("pointermove", moved);
    node.addEventListener("pointerdown", down);
    node.addEventListener("wheel", used, { passive: true });
    node.addEventListener("pointerleave", left);
    node.addEventListener("scroll", scrolled, { passive: true });
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", up);
    return () => {
      window.clearTimeout(timer);
      node.removeEventListener("pointermove", moved);
      node.removeEventListener("pointerdown", down);
      node.removeEventListener("wheel", used);
      node.removeEventListener("pointerleave", left);
      node.removeEventListener("scroll", scrolled);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", up);
    };
  }, [area]);
  return held ? held.value : value;
}
