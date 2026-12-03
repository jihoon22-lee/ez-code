import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

test("두 Native 버전의 긴 기록에서 브라우저가 첫 메시지까지 불러온다", async ({
  page,
}) => {
  test.skip(
    process.env.EZ_CODE_TEST_HISTORY !== "1",
    "Use ./scripts/test-stack history for real seeded history",
  );
  test.setTimeout(90_000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  expect(root).not.toBe(join(homedir(), ".local/share/ez-code-dev"));
  const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  expect(access.Public).toBe(0);
  const records = JSON.parse(
    readFileSync(join(root, "history-browser.json"), "utf8"),
  ) as { key: string; earliest: string }[];
  expect(records).toHaveLength(2);
  await page.goto("http://localhost:" + access.Local);
  await page
    .getByLabel("페어링 코드")
    .fill(
      execFileSync(resolve("../scripts/dev"), ["pair"], {
        encoding: "utf8",
      }).trim(),
    );
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(
    page.getByRole("heading", { name: "전체 프로젝트", exact: true }),
  ).toBeVisible();
  for (const record of records) {
    await page.keyboard.press("Control+k");
    const palette = page.getByRole("dialog", { name: "명령 팔레트" });
    await palette.getByRole("combobox").fill(record.key);
    await palette.getByRole("option").first().click();
    const pane = page.locator(`[data-session-key="${record.key}"]`);
    const older = pane.getByRole("button", {
      name: "이전 메시지 불러오기",
      exact: true,
    });
    await expect(older).toBeVisible();
    let pages = 0;
    do {
      const fetch = page.waitForResponse(
        (r) =>
          new URL(r.url()).pathname.endsWith("/messages") &&
          new URL(r.url()).searchParams.has("cursor"),
      );
      await older.click();
      const response = await fetch;
      expect(response.ok()).toBeTruthy();
      const payload = await response.json();
      pages++;
      if (!payload.older) break;
    } while (pages < 12);
    expect(pages).toBeLessThan(12);
    await expect(older).toBeHidden();
    await pane.locator(".history").evaluate((node) => node.scrollTo(0, 0));
    await expect(
      pane.locator("article").getByText(record.earliest, { exact: true }),
    ).toHaveCount(1);
    await expect(
      pane.locator("article").getByText(record.earliest, { exact: true }),
    ).toBeVisible();
  }
});
