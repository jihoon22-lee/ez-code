// The settings as the user finds them, for the specs that have to change or
// look at something there: the gear of the app's settings, and the parts of
// those and of a Project's. On a phone the names of the parts are a screen of
// their own.
import { expect, type Page } from "@playwright/test";

/** The settings that are shown: the app's, or a Project's. */
export const settings = (page: Page) => page.locator("[data-settings]");

/** Goes to a part of the settings that are shown. */
export async function showPart(page: Page, name: string) {
  const shown = settings(page);
  await expect(shown).toBeVisible({ timeout: 30_000 });
  const names = shown.getByRole("navigation", { name: / 목록$/ });
  // The button that leads back to the names stands first.
  if (!(await names.isVisible())) await shown.getByRole("button", { name: / 목록$/ }).first().click();
  const part = names.getByRole("button", { name: new RegExp(`^${name}`) });
  const id = await part.getAttribute("data-part");
  await part.click();
  await expect(page.locator(`[data-settings="${id}"]`)).toBeVisible();
  return shown;
}

/** Opens the app's settings at a part. */
export async function openSettings(page: Page, name: string) {
  await page.getByRole("banner").getByRole("button", { name: "설정", exact: true }).click();
  return showPart(page, name);
}
