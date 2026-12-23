import { expect, test, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// Driven by scripts/native-contract-test.py: seven Providers are running, the
// three official files, three stand-ins that are not pinned files and the
// 2.4.3 file registered --external through a link the suite replaces later.
// One stand-in is treated as 2.4.3; another was named as 2.4.3 and refused;
// the third reports 2.99.0, a version no pin names, and was compared with
// 2.5.1.
const enabled = () => process.env.EZ_CODE_TEST_CONTRACT === "1";
const shots = process.env.EZ_CONTRACT_SCREENSHOTS;

function card(page: Page, id: string) {
  return page.locator("div.rounded-xl.bg-panel").filter({ has: page.getByText(id, { exact: true }) });
}

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  await page.screenshot({ path: join(shots, name) });
}

test.describe("Provider의 배포 확인", () => {
  test.skip(!enabled(), "Run scripts/native-contract-test.py (./scripts/test-stack contract)");

  test("공식 파일, 고정 버전으로 취급한 실행 파일, 거절된 실행 파일, 확인하지 않은 버전을 구분해 보인다 (데스크톱, 390×844)", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await openPrivateBrowser(page);
    await page.getByRole("button", { name: "Provider 9/9 실행 중" }).click();

    for (const size of ["desktop", "mobile"] as const) {
      if (size === "mobile") await page.setViewportSize({ width: 390, height: 844 });
      for (const version of ["2.2.5", "2.4.3", "2.5.1", "2.6.3", "2.6.7"]) {
        await expect(card(page, "official-" + version.replaceAll(".", "-")).getByText(`공식 ${version}`, { exact: true })).toBeVisible();
      }
      await expect(card(page, "stand-in-243").getByText("2.4.3과 같게 취급", { exact: true })).toBeVisible();
      const refused = card(page, "stand-in-225").getByText("2.4.3과 달라 취급하지 않음", { exact: true });
      await expect(refused).toBeVisible();
      await expect(refused).toHaveAttribute("title", /GET \/api\/experimental\/(automation|job)/);
      // A version above every pin: said so, with the pins and what to choose.
      const unpinned = card(page, "stand-in-unpinned");
      await expect(unpinned.getByText("2.99.0", { exact: true })).toBeVisible();
      const notice = unpinned.getByText("확인하지 않은 버전", { exact: true });
      await expect(notice).toBeVisible();
      await expect(notice).toHaveAttribute(
        "title",
        "확인하지 않은 버전입니다(확인한 버전: 2.2.5, 2.4.3, 2.5.1, 2.6.3, 2.6.7). API는 2.6.7에서 쓰는 것을 모두 갖추고 있습니다. " +
          "설정에서 '2.6.7과 같게 취급'을 고르면 대화 압축과 백그라운드 전환을 켤 수 있습니다.",
      );
      // Nothing on the page is wider than the screen.
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await refused.scrollIntoViewIfNeeded();
      await shot(page, `${size}-providers.png`);

      // The choice is offered where it has an effect, and shows what is stored.
      await card(page, "stand-in-225").getByRole("button", { name: "편집" }).click();
      const choice = page.locator("#provider-treat-as");
      await expect(choice).toBeVisible();
      await expect(choice).toHaveValue("2.4.3");
      await expect(choice.locator("option")).toHaveText([
        "취급하지 않음",
        "OpenCode 2.2.5와 같게",
        "OpenCode 2.4.3과 같게",
        "OpenCode 2.5.1과 같게",
        "OpenCode 2.6.3과 같게",
        "OpenCode 2.6.7과 같게",
      ]);
      await choice.scrollIntoViewIfNeeded();
      await shot(page, `${size}-treat-as.png`);
      await page.getByRole("button", { name: "취소" }).click();
      await expect(choice).toBeHidden();

      // An official file has nothing to choose.
      await card(page, "official-2-4-3").getByRole("button", { name: "편집" }).click();
      await expect(page.getByRole("button", { name: "취소" })).toBeVisible();
      await expect(page.locator("#provider-treat-as")).toHaveCount(0);
      await page.getByRole("button", { name: "취소" }).click();
    }
  });
});
