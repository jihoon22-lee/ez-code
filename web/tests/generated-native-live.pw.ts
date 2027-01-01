import { expect, test } from "@playwright/test";
import { openPrivateBrowser } from "./private-browser";
import { searchList } from "./sidebar-page";

test("Native Surface를 소유 세션에서 열고 양식 결과를 전달한다", async ({ page }) => {
  test.skip(!process.env.EZ_CODE_TEST_SURFACE_SESSIONS, "Run scripts/test-stack surfaces");
  test.setTimeout(120_000);
  const { base } = await openPrivateBrowser(page);
  const sessions: Record<string, Record<string, string>> = JSON.parse(process.env.EZ_CODE_TEST_SURFACE_SESSIONS!);
  for (const [provider, scenes] of Object.entries(sessions)) {
    for (const [kind, key] of Object.entries(scenes)) {
      // Three Providers' scenes are more rows than the sidebar draws at
      // once: it is narrowed to the session.
      await searchList(page, `UI ${provider} ${kind}`);
      await page.getByText(`UI ${provider} ${kind}`, { exact: true }).first().click();
      const pane = page.locator(`[data-session-key="${key}"]`);
      const { surfaces } = await (await page.request.get(base + "/api/sessions/" + key + "/surfaces")).json();
      expect(surfaces).toHaveLength(1);
      expect(surfaces[0].session).toBe(key);
      await expect(pane.getByText(surfaces[0].title, { exact: true }).first()).toBeVisible();
      if (kind === "form") {
        const form = pane.locator("form").filter({ has: page.getByPlaceholder("Color 입력") });
        await form.getByPlaceholder("Color 입력").fill("sapphire");
        await form.getByRole("combobox").selectOption("full");
        await form.getByRole("button", { name: "urgent" }).click();
        await form.getByLabel("Reviewed").check();
        await form.getByRole("button", { name: "보내기", exact: true }).click();
        await expect(form).toBeHidden();
      }
    }
  }
});
