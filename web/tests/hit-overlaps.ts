// Where a finger could hit the wrong control (the class touch-hit in theme.css).
import type { Page } from "@playwright/test";

export interface HitOverlap {
  a: string;
  b: string;
  width: number;
  height: number;
}

/**
 * The areas a finger can land on in `scope`, and which of them overlap. A
 * control marked touch-hit takes a touch in a 44×44 area around it (an
 * invisible layer, ::after); every other control takes it where it is drawn.
 * Two controls whose areas overlap, where at least one has the wider area and
 * neither holds the other, are an ambiguity: the one drawn later gets the touch.
 */
export async function hitOverlaps(page: Page, scope = "body"): Promise<HitOverlap[]> {
  return page.evaluate((scopeSelector) => {
    const root = document.querySelector(scopeSelector);
    if (!root) throw Error("no " + scopeSelector);
    const INTERACTIVE =
      'button, a[href], input:not([type="hidden"]), select, textarea, summary, [role="tab"], [role="button"], [role="menuitem"], [role="switch"], [role="checkbox"], [role="radio"], [tabindex]:not([tabindex="-1"])';
    const name = (el: Element) =>
      `${el.tagName.toLowerCase()}${el.getAttribute("aria-label") ? `[${el.getAttribute("aria-label")}]` : ""}${el.getAttribute("title") ? `{${el.getAttribute("title")}}` : ""}"${(el.textContent ?? "").trim().slice(0, 20)}"`;
    const items: { el: Element; left: number; top: number; right: number; bottom: number; wide: boolean }[] = [];
    for (const el of Array.from(root.querySelectorAll(INTERACTIVE))) {
      if (el.closest("[inert], [hidden], [aria-hidden='true']")) continue;
      // Another layer (a dialog) over the scope has its own scan.
      if (scopeSelector === "body" && el.closest('[role="dialog"]')) continue;
      const style = getComputedStyle(el);
      if (style.visibility === "hidden" || style.display === "none" || style.pointerEvents === "none") continue;
      const rect = el.getBoundingClientRect();
      if (rect.width < 1 || rect.height < 1) continue;
      let { left, top, right, bottom } = rect;
      const after = getComputedStyle(el, "::after");
      const wide = el.classList.contains("touch-hit") && after.content !== "none";
      if (wide) {
        // The ::after box: 44 px around the centre, never smaller than the control.
        const cx = (rect.left + rect.right) / 2;
        const cy = (rect.top + rect.bottom) / 2;
        left = Math.min(left, cx - 22);
        right = Math.max(right, cx + 22);
        top = Math.min(top, cy - 22);
        bottom = Math.max(bottom, cy + 22);
      }
      items.push({ el, left, top, right, bottom, wide });
    }
    const found: { a: string; b: string; width: number; height: number }[] = [];
    for (let i = 0; i < items.length; i++) {
      for (let j = i + 1; j < items.length; j++) {
        const a = items[i];
        const b = items[j];
        if (!a.wide && !b.wide) continue;
        if (a.el.contains(b.el) || b.el.contains(a.el)) continue;
        const width = Math.min(a.right, b.right) - Math.max(a.left, b.left);
        const height = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
        if (width > 1 && height > 1) found.push({ a: name(a.el), b: name(b.el), width: Math.round(width), height: Math.round(height) });
      }
    }
    return found;
  }, scope);
}
