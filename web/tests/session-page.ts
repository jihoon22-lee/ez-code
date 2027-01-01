// The frame of a session as the user finds it, for the specs that have to
// reach something through it: the menu of the line below the tabs, and the
// tools by their names.
import { expect, type Locator, type Page } from "@playwright/test";

const begins = (words: string) => new RegExp(`^${words.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`);

/** An entry of the open menu. A key hint or a note may follow its name. */
export const menuEntry = (pane: Locator, name: string) => pane.page().getByRole("menuitem", { name: begins(name) });

/** An entry that leads to others, and has nothing but its name. */
export const subMenu = (pane: Locator, name: string) => pane.page().getByRole("menuitem", { name, exact: true });

/** Opens the menu of the line below the tabs. */
export async function openSessionMenu(pane: Locator) {
  await pane.getByRole("button", { name: "세션 메뉴", exact: true }).click();
  await expect(pane.page().getByRole("menu").first()).toBeVisible();
}

/** Presses an entry of that menu. Names before the last one are the submenus on the way to it. */
export async function sessionMenu(pane: Locator, ...path: string[]) {
  await openSessionMenu(pane);
  for (const name of path.slice(0, -1)) await subMenu(pane, name).click();
  await menuEntry(pane, path.at(-1)!).click();
}

/**
 * Presses a key in an open menu and waits until the focus has moved. The menu
 * moves it a moment after the key, and a key that comes before that would be
 * counted from the entry left behind.
 */
async function move(page: Page, key: string) {
  const was = await page.evaluateHandle(() => document.activeElement);
  await page.keyboard.press(key);
  await page.waitForFunction((entry) => document.activeElement !== entry, was, { timeout: 5_000 });
}

/** Goes through an open menu with the keyboard, down from its top or up from its end, until the entry has the focus. */
export async function focusEntry(entry: Locator, from: "top" | "end" = "top") {
  const page = entry.page();
  await expect(page.locator('[role^="menuitem"]:focus')).toHaveCount(1);
  if (from === "end") await move(page, "End");
  while (!(await entry.evaluate((el) => el === document.activeElement))) await move(page, from === "end" ? "ArrowUp" : "ArrowDown");
}

/** Shows a tool. The ones of fewer days have a name only once 더보기 has opened them. */
export async function openTool(tools: Locator, name: string) {
  const tab = tools.getByRole("tab", { name, exact: true });
  if ((await tab.count()) > 0) await tab.click();
  else {
    await tools.getByRole("button", { name: "도구 더보기" }).click();
    await menuEntry(tools, name).click();
  }
  await expect(tab).toHaveAttribute("aria-selected", "true");
}

/**
 * Waits until the page has made its own steps in the browser's history, with
 * `covers` entries over the screen. A step back in the same moment as one of
 * the page's own leads to the same entry as that, and is lost.
 */
export const atRest = (page: Page, covers = 0) =>
  expect.poll(() => page.evaluate(() => (history.state as { depth?: number } | null)?.depth), { timeout: 20_000 }).toBe(covers);
