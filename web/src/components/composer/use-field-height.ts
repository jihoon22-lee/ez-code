import { useEffect, type RefObject } from "react";

/** From here on the field scrolls instead of growing. */
const TALLEST = 220;

function fit(field: HTMLTextAreaElement) {
  field.style.height = "auto";
  const target = `${Math.min(field.scrollHeight, TALLEST)}px`;
  if (field.style.height !== target) field.style.height = target;
}

/**
 * Keeps the field as tall as its text, or as what stands there instead of one,
 * also when nothing but the width of the pane changes. Always in a frame of its
 * own: rapid typing would force a layout with every key, and an observer that
 * changes the size it observes is an error to the browser.
 */
export function useFieldHeight(ref: RefObject<HTMLTextAreaElement | null>, text: string, placeholder: string) {
  useEffect(() => {
    const field = ref.current;
    if (!field) return;
    const frame = requestAnimationFrame(() => fit(field));
    return () => cancelAnimationFrame(frame);
  }, [ref, text, placeholder]);

  useEffect(() => {
    const field = ref.current;
    if (!field) return;
    let frame = 0;
    let width = field.offsetWidth;
    const observer = new ResizeObserver(() => {
      if (field.offsetWidth === width) return;
      width = field.offsetWidth;
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => fit(field));
    });
    observer.observe(field);
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
    };
  }, [ref]);
}
