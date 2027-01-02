// Buttons whose words do not fit in them: on a second line, or over the edge.
import type { Page } from "@playwright/test";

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
