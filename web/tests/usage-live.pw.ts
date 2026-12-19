import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// Seeded by scripts/usage-test.py, one record per registered Native binary.
interface Seeded {
  project: string;
  fixture: string;
  parent: string;
  child: string;
  deleted: string;
  fork: string;
}

function seeded(root: string): Seeded[] {
  return JSON.parse(readFileSync(join(root, "usage-browser.json"), "utf8"));
}

function registeredCount(root: string): number {
  return (JSON.parse(readFileSync(join(root, "providers.json"), "utf8")) as unknown[]).length;
}

async function openUsage(page: Page, mobile = false) {
  if (mobile) {
    await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션", exact: true }).click();
  }
  await page.getByRole("navigation", { name: "핵심 보기" }).getByRole("button", { name: "사용량", exact: true }).click();
  await expect(page.getByRole("heading", { name: "사용량", exact: true })).toBeVisible();
  await expect(page.getByText("총 토큰", { exact: true })).toBeVisible();
}

function chartRows(page: Page) {
  return page.locator('svg[role="group"]').locator("xpath=..").locator("table tbody tr");
}

test("사용량 보기: 타일·차트·표, 정렬, 기간 전환, 행 클릭 (데스크톱)", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_USAGE !== "1", "Use ./scripts/test-stack usage for a seeded ledger");
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const { root } = await openPrivateBrowser(page);
  const records = seeded(root);
  expect(records.length).toBeGreaterThanOrEqual(2);
  expect(records).toHaveLength(registeredCount(root));
  await openUsage(page);

  // Tiles carry real non-zero totals and the chart draws stacked bars.
  await expect(page.locator('[data-kpi="총 토큰"] [data-kpi-value]')).toHaveText(/^[1-9][\d.,]*[KMB]?$/);
  await expect(page.locator("[data-usage-performance]")).toBeVisible();
  await expect(page.locator('svg[role="group"] rect[fill^="var(--series"], svg[role="group"] path[fill^="var(--series"]').first()).toBeVisible();
  await expect(chartRows(page)).toHaveCount(30);
  if (process.env.EZ_USAGE_SCREENSHOT_DIR) {
    await page.screenshot({ path: join(process.env.EZ_USAGE_SCREENSHOT_DIR, "usage-desktop.png"), fullPage: false });
  }

  // Every seeded session is in the table; the sub-agent nests under its root.
  for (const r of records) {
    await expect(page.locator(`tr[data-session="${r.fixture}"]`)).toBeVisible();
    const parent = page.locator(`tr[data-session="${r.parent}"]`);
    await expect(parent).toBeVisible();
    await expect(page.locator(`tr[data-session="${r.child}"]`)).toHaveCount(0);
    await parent.getByRole("button", { name: /서브에이전트 1개 펼치기/ }).click();
    await expect(page.locator(`tr[data-session="${r.child}"]`)).toBeVisible();
    await expect(page.locator(`tr[data-session="${r.deleted}"]`)).toContainText("삭제된 세션");
    await expect(page.locator(`tr[data-session="${r.fork}"]`)).toContainText("분기");
  }

  // Sorting by 합계 flips the order.
  const total = page.getByRole("columnheader", { name: /합계/ });
  await expect(total).toHaveAttribute("aria-sort", "descending");
  const firstDesc = await page.locator("tbody tr[data-session]").first().getAttribute("data-session");
  await total.getByRole("button").click();
  await expect(total).toHaveAttribute("aria-sort", "ascending");
  await expect(page.locator("tbody tr[data-session]").first()).not.toHaveAttribute("data-session", firstDesc!);

  // The range switch updates the chart buckets.
  const today = page.waitForResponse((r) => r.url().includes("/api/usage/summary") && r.ok());
  await page.getByRole("radio", { name: "오늘" }).click();
  await today;
  await expect(chartRows(page)).toHaveCount(1);
  await page.getByRole("radio", { name: "7일" }).click();
  await expect(chartRows(page)).toHaveCount(7);

  // Grouping by model relabels the legend with the imported model ids.
  await page.getByRole("radio", { name: "모델" }).click();
  await expect(page.getByRole("button", { name: /claude-sonnet-4-5/ }).first()).toBeVisible();

  // A row opens its session; Ctrl+click opens another (the newest binary's) in the other pane.
  const other = records[records.length - 1];
  await page.locator(`tr[data-session="${records[0].fixture}"]`).getByRole("button", { name: "Usage fixture run" }).click();
  await expect(page.locator(`[data-session-key="${records[0].fixture}"]`)).toBeVisible();
  const badge = page.locator(`[data-session-key="${records[0].fixture}"] [data-turn-perf]`).first();
  await badge.click();
  await expect(page.locator(`[data-session-key="${records[0].fixture}"] [data-turn-perf-detail]`).first()).toBeVisible();
  await expect(badge).toHaveAttribute("aria-expanded", "true");
  if (process.env.EZ_USAGE_SCREENSHOT_DIR) {
    await page.screenshot({ path: join(process.env.EZ_USAGE_SCREENSHOT_DIR, "chat-perf-desktop.png"), fullPage: false });
  }
  await openUsage(page);
  await page.getByRole("radio", { name: "7일" }).click();
  await page.locator(`tr[data-session="${other.fixture}"]`).getByRole("button", { name: "Usage fixture run" }).click({ modifiers: ["Control"] });
  await expect(page.locator(`[data-session-key="${other.fixture}"]`)).toBeVisible();
  await expect(page.locator(`[data-session-key="${records[0].fixture}"]`)).toBeVisible();
});

test("사용량 보기: 모바일 390×844에서 카드로 표시된다", async ({ browser }) => {
  test.skip(process.env.EZ_CODE_TEST_USAGE !== "1", "Use ./scripts/test-stack usage for a seeded ledger");
  test.setTimeout(90_000);
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
  const page = await context.newPage();
  const { root } = await openPrivateBrowser(page);
  const records = seeded(root);
  await openUsage(page, true);
  await expect(page.locator("[data-usage-performance]")).toBeVisible();
  if (process.env.EZ_USAGE_SCREENSHOT_DIR) {
    await page.screenshot({ path: join(process.env.EZ_USAGE_SCREENSHOT_DIR, "usage-mobile.png"), fullPage: false });
  }
  await expect(page.locator('svg[role="group"]')).toBeVisible();
  await expect(page.locator("table tr[data-session]")).toHaveCount(0);
  const cards = page.getByRole("region", { name: "세션별 사용량" });
  await expect(cards.getByText("Usage import parent").first()).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);

  // Every filter control is on screen (the bar wraps instead of scrolling).
  for (const name of ["30일", "모델", "Provider", "출력", "캐시"]) {
    const box = await page.getByRole("radio", { name, exact: true }).boundingBox();
    expect(box && box.x >= 0 && box.x + box.width <= 390, name).toBe(true);
  }
  await expect(page.getByLabel("정렬 기준")).toBeVisible();

  // A tap pins a bar's details; they stay after the finger lifts until closed.
  const bar = page.locator("svg[role=group] rect[data-bucket]").last();
  await bar.tap();
  const tip = page.locator('[data-chart-tooltip="pin"]');
  await expect(tip).toBeVisible();
  await page.waitForTimeout(600);
  await expect(tip).toBeVisible();
  await tip.getByRole("button", { name: "닫기" }).tap();
  await expect(tip).toHaveCount(0);

  await cards.getByRole("button", { name: /^Usage fixture run 열기$/ }).first().click();
  const pane = page.locator(records.map((r) => `[data-session-key="${r.fixture}"]`).join(", ")).first();
  await expect(pane).toBeVisible();
  const badge = pane.locator("[data-turn-perf]").first();
  await badge.tap();
  await expect(badge).toHaveAccessibleName(/응답 성능 상세/);
  const detail = pane.locator("[data-turn-perf-detail]");
  await expect(detail).toBeVisible();
  await expect(detail).toContainText("TTFA");
  expect(await detail.evaluate((el) => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
  await badge.tap();
  await expect(detail).toHaveCount(0);
  await context.close();
});
