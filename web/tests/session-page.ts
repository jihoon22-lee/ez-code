// The frame of a session as the user finds it, for the specs that have to
// reach something through it: the menu of the line below the tabs, and the
// tools by their names.
import { expect, type Locator } from "@playwright/test";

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
