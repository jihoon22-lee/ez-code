// What does not fit where it stands.
import type { Page } from "@playwright/test";

/** What is cut short with … in a line that has room for more of it. */
export function cutWithRoom(page: Page, scope = "body"): Promise<string[]> {
  return page.evaluate((selector) => {
    const root = document.querySelector(selector);
    if (!root) throw Error("no " + selector);
    return Array.from(root.querySelectorAll<HTMLElement>("*")).flatMap((words) => {
      const missing = words.scrollWidth - words.clientWidth;
      if (missing < 2 || getComputedStyle(words).textOverflow !== "ellipsis" || !words.checkVisibility()) return [];
      const line = words.parentElement!, style = getComputedStyle(line);
      if (!style.display.endsWith("flex") || style.flexDirection !== "row") return [];
      const stands = Array.from(line.children).filter((el) => el.getBoundingClientRect().width > 0 && getComputedStyle(el).position !== "absolute");
      const taken = stands.reduce((sum, el) => sum + el.getBoundingClientRect().width, (stands.length - 1) * (parseFloat(style.columnGap) || 0));
      const free = line.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight) - taken;
      return free > 4 ? [`${words.textContent!.trim().slice(0, 40)}: ${missing}px cut, ${Math.round(free)}px free`] : [];
    });
  }, scope);
}

/** Buttons whose words are on a second line, or over the edge. */
export function crampedButtons(page: Page, scope = "body"): Promise<string[]> {
  return page.evaluate((selector) => {
    const root = document.querySelector(selector);
    if (!root) throw Error("no " + selector);
    return Array.from(root.querySelectorAll('button, [role="tab"], a[href]')).flatMap((button) => {
      const box = button.getBoundingClientRect();
      // Words that are cut short with … are in a box of their own and do not reach over the edge.
      const words = document.createRange();
      words.selectNodeContents(button);
      const text = words.getBoundingClientRect();
      if (box.width < 1 || text.width < 1 || getComputedStyle(button).visibility === "hidden") return [];
      return text.height > box.height + 1 || text.width > box.width + 1 ? [`${(button.getAttribute("aria-label") ?? button.textContent ?? "").trim().slice(0, 40)} ${Math.round(text.width)}x${Math.round(text.height)} in ${Math.round(box.width)}x${Math.round(box.height)}`] : [];
    });
  }, scope);
}

/**
 * Controls that are there in part only: of three points across one, some are
 * cut off or under something else and some are not. Left out are what can be
 * scrolled sideways, and a row whose own buttons stand over its end.
 */
export function partlyHidden(page: Page, scope = "body"): Promise<string[]> {
  return page.evaluate((selector) => {
    const root = document.querySelector(selector);
    if (!root) throw Error("no " + selector);
    const name = (el: Element) => (el.getAttribute("aria-label") ?? el.textContent ?? "").trim().replace(/\s+/g, " ").slice(0, 40) || el.tagName.toLowerCase();
    return Array.from(root.querySelectorAll<HTMLElement>('button, a[href], select, input, textarea, [role="tab"], [role="switch"]')).flatMap((el) => {
      const box = el.getClientRects()[0];
      if (!box || box.width < 6 || box.height < 6 || !el.checkVisibility({ visibilityProperty: true, opacityProperty: true })) return [];
      if (el.closest("[inert], .sr-only") || getComputedStyle(el).pointerEvents === "none") return [];
      for (let up = el.parentElement; up; up = up.parentElement) {
        if (/auto|scroll/.test(getComputedStyle(up).overflowX) && up.scrollWidth > up.clientWidth + 1) return [];
      }
      const middle = (box.top + box.bottom) / 2;
      if (middle < 0 || middle > innerHeight) return [];
      const at = [box.left + 2, (box.left + box.right) / 2, box.right - 2].map((x) => document.elementFromPoint(x, middle));
      const own = at.map((seen) => seen !== null && (el.contains(seen) || Boolean(seen.closest("label")?.contains(el))));
      if (own.every(Boolean) || !own.some(Boolean)) return [];
      if (own[0] && own[1] && at[2] && el.parentElement!.contains(at[2])) return [];
      const over = at[own.indexOf(false)];
      return [`${name(el)}: ${Math.round(box.width)}px wide, partly under ${over ? name(over) : "nothing"}`];
    });
  }, scope);
}
