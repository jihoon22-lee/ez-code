import { expect, test, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// Driven by scripts/native-contract-test.py: nine Providers are running, the
// five official OpenCode anchors, three stand-ins (rebuilds of 2.2.5 and 2.4.3,
// plus a proxied 2.99.0 binary reporting above all pins inside major 2), and
// an in-place symlink binary.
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

test.describe("Provider의 호환성 확인", () => {
  test.skip(!enabled(), "Run scripts/native-contract-test.py (./scripts/test-stack contract)");

  test("공식 검증, 검증 구간, 호환 확인·최신 배지와 상세 모달·보안 신뢰 옵트인을 보인다 (데스크톱, 390×844)", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await openPrivateBrowser(page);
    await page.getByRole("button", { name: "Provider 9/9 실행 중" }).click();

    for (const size of ["desktop", "mobile"] as const) {
      if (size === "mobile") await page.setViewportSize({ width: 390, height: 844 });

      // All 5 official anchors report "공식 검증됨" and a clickable feature summary.
      for (const version of ["2.2.5", "2.4.3", "2.5.1", "2.6.3", "2.6.7"]) {
        const anchor = card(page, "official-" + version.replaceAll(".", "-"));
        await expect(anchor.getByText("공식 검증됨", { exact: true })).toBeVisible();
        await expect(anchor.getByRole("button", { name: /호환성 상세 보기/ })).toContainText(/기능 \d+\/\d+/);
      }

      // Non-official stand-ins within the verified range auto-enable passing OpenAPI features.
      await expect(card(page, "stand-in-243").getByText("지원됨 · 검증 구간", { exact: true })).toBeVisible();
      await expect(card(page, "stand-in-225").getByText("지원됨 · 검증 구간", { exact: true })).toBeVisible();

      // A version above every pin within the same major shows "호환 확인 · 최신".
      const unpinned = card(page, "stand-in-unpinned");
      await expect(unpinned.getByText("2.99.0", { exact: true })).toBeVisible();
      await expect(unpinned.getByText("호환 확인 · 최신", { exact: true })).toBeVisible();

      // Nothing on the page is wider than the screen.
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await unpinned.scrollIntoViewIfNeeded();
      await shot(page, `${size}-providers.png`);

      // Open the compatibility detail modal for stand-in-unpinned (features + timeline tabs).
      await unpinned.getByRole("button", { name: /호환성 상세 보기/ }).click();
      const dialog = page.getByRole("dialog");
      await expect(dialog).toBeVisible();
      await expect(dialog.getByText("지원 범위 >= 2.2.5, < 3.0.0")).toBeVisible();
      await expect(dialog.getByText("대화 압축")).toBeVisible();
      await expect(dialog.getByText("읽기 전용 Git 리뷰")).toBeVisible();
      await expect(dialog.getByText("신뢰 필요").first()).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await shot(page, `${size}-compat-features.png`);

      await dialog.getByRole("tab", { name: "버전별 변경 이력" }).click();
      await expect(dialog.getByText("2.6.7", { exact: true }).first()).toBeVisible();
      await expect(dialog.getByText("현재 버전에 포함").first()).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await shot(page, `${size}-compat-timeline.png`);

      // Jump directly to ProviderForm via "설정에서 변경" and verify security-boundary trust switch replaces treatAs.
      await dialog.getByRole("button", { name: "설정에서 변경" }).click();
      await expect(page.locator("#provider-treat-as")).toHaveCount(0);
      const trustLabel = page.getByText("보안 경계 기능 신뢰 (읽기 전용 리뷰 · 프로젝트 경계)");
      await expect(trustLabel).toBeVisible();
      await trustLabel.scrollIntoViewIfNeeded();
      await shot(page, `${size}-security-trust.png`);
      await page.getByRole("button", { name: "취소" }).click();
      await expect(trustLabel).toBeHidden();

      // An official file needs neither treatAs nor manual security-boundary opt-in.
      await card(page, "official-2-4-3").getByRole("button", { name: "편집" }).click();
      await expect(page.getByRole("button", { name: "취소" })).toBeVisible();
      await expect(page.locator("#provider-treat-as")).toHaveCount(0);
      await expect(page.getByText("보안 경계 기능 신뢰 (읽기 전용 리뷰 · 프로젝트 경계)")).toHaveCount(0);
      await page.getByRole("button", { name: "취소" }).click();
    }
  });
});
