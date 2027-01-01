import { expect, test, type Page } from "@playwright/test";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { lowerViews } from "./sidebar-page";

test("다른 브라우저의 예산 변경과 단가 추가는 입력 중인 별도 값을 보존한다", async ({ page, browser }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120_000);
  const { post, root } = await openPrivateBrowser(page);
  const project = await post("/api/projects", { directory: mkdtempSync(join(root, "test-workspaces/budget-")), trust: false });
  const other = await browser.newPage();
  const open = async (view: Page, mobile = false) => {
    await view.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 });
    if (mobile) await view.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션" }).click();
    await lowerViews(view).getByRole("button", { name: "사용량" }).click();
    const card = view.getByRole("region", { name: "개인 지출 예산 및 추정 단가" });
    await card.getByLabel("예산 적용 범위").selectOption(project.id);
    await card.getByRole("button", { name: "예산 설정" }).click();
    return {
      card,
      input: card.getByLabel(/일일 한도/),
      save: card.getByRole("button", { name: project.name + " 예산 저장" }),
    };
  };
  try {
    await openPrivateBrowser(other);
    const first = await open(page);
    const second = await open(other, true);
    await first.input.fill("3");
    await second.input.fill("7");
    await first.save.click();
    await expect(second.card).toContainText("다른 창에서 예산을 변경");
    await expect(second.save).toBeDisabled();
    await expect(second.input).toHaveValue("7");
    const shots = process.env.EZ_PHASE3_SHOTS;
    if (shots) {
      await second.save.scrollIntoViewIfNeeded();
      await other.screenshot({ path: join(shots, "mobile-budget.png") });
    }
    await second.card.getByRole("button", { name: "내 예산 입력 유지" }).click();
    await second.save.click();
    await expect(second.save).toHaveCount(0);
    await expect(first.card).toContainText("$7.00");
    await first.card.getByRole("button", { name: "예산 설정" }).click();
    await expect(first.input).toHaveValue("7");
    await first.input.fill("14");
    await first.card.getByRole("button", { name: /로컬 단가표/ }).click();
    await first.card.getByLabel("모델명 또는 접두사").fill("test-usage-local");
    await first.card.getByLabel("입력 단가").fill("0");
    await first.card.getByLabel("캐시 읽기 단가").fill("1.5");
    await first.card.getByLabel("캐시 쓰기 단가").fill("3.75");
    await first.card.getByRole("button", { name: "단가 추가" }).click();
    await expect(first.card).toContainText("출력 미지정");
    await expect(first.input).toHaveValue("14");
    await second.card.getByRole("button", { name: /로컬 단가표/ }).click();
    const price = second.card.getByRole("listitem").filter({ hasText: "test-usage-local" });
    await expect(price).toContainText("캐시 읽기 1.5");
    await expect(price).toContainText("캐시 쓰기 3.75");
    if (shots) {
      await first.card.getByText("test-usage-local", { exact: true }).scrollIntoViewIfNeeded();
      await page.screenshot({ path: join(shots, "desktop-pricing.png") });
    }
  } finally {
    await other.close();
  }
});
