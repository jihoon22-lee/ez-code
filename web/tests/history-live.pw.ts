import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import { openPrivateBrowser, registeredProviders } from "./private-browser";
import { sessionMenu } from "./session-page";

test("모든 고정 Native 버전의 긴 기록에서 브라우저가 첫 메시지까지 불러온다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_HISTORY !== "1", "Use ./scripts/test-stack history for real seeded history");
  test.setTimeout(90_000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  expect(root).not.toBe(join(homedir(), ".local/share/ez-code-dev"));
  const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  expect(access.Public).toBe(0);
  const records = JSON.parse(readFileSync(join(root, "history-browser.json"), "utf8")) as {
    key: string;
    earliest: string;
  }[];
  expect(records).toHaveLength(registeredProviders(root));
  await page.goto("http://localhost:" + access.Local);
  await page.locator("#pair-code").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  for (const record of records) {
    await page.keyboard.press("Control+k");
    await page.locator('[cmdk-input]').fill(record.key);
    await page.locator('[cmdk-item]').first().click();
    const pane = page.locator(`[data-session-key="${record.key}"]`);
    const older = pane.getByRole("button", { name: /이전 메시지 불러오기/ });
    await expect(older).toBeVisible();
    const scroller = pane.locator("[data-conversation-history]");
    await sessionMenu(pane, "메시지 선택…");
    let pages = 0;
    do {
      await scroller.evaluate((el) => { el.scrollTop = 0; });
      const row = scroller.locator('[data-transcript-row][data-index="1"] [data-selectable-turn]');
      const box = row.locator("[data-selection-checkbox]");
      await box.click();
      const key = await row.getAttribute("data-selectable-turn");
      expect(key).toBeTruthy();
      const selected = scroller.locator(`[data-selectable-turn="${key}"]`);
      await expect(selected.locator("[data-selection-checkbox]")).toHaveAttribute("aria-checked", "true");
      const y = await selected.evaluate((el) => el.getBoundingClientRect().top);
      const fetch = page.waitForResponse(
        (r) => new URL(r.url()).pathname.endsWith("/messages") && new URL(r.url()).searchParams.has("cursor"),
      );
      await older.click();
      const response = await fetch;
      expect(response.ok()).toBeTruthy();
      const payload = await response.json();
      pages++;
      if (payload.older) await expect(older).toBeEnabled();
      else await expect(older).toBeHidden();
      // A selected row stays in place as it acquires a new index, even
      // on the final page when the button above the list disappears.
      await expect.poll(() => selected.evaluate((el) => Number(el.closest("[data-index]")?.getAttribute("data-index")))).toBeGreaterThan(1);
      await expect.poll(async () => Math.abs(await selected.evaluate((el) => el.getBoundingClientRect().top) - y)).toBeLessThanOrEqual(2);
      await expect(selected.locator("[data-selection-checkbox]")).toHaveAttribute("aria-checked", "true");
      await expect(pane.locator("[data-selection-bar]")).toContainText(`${pages}개 선택`);
      if (!payload.older) break;
    } while (pages < 12);
    expect(pages).toBeLessThan(12);
    await expect(older).toBeHidden();
    await sessionMenu(pane, "메시지 선택 끝내기");
    await scroller.evaluate((el) => { el.scrollTop = 0; });
    await expect(pane.getByText(record.earliest, { exact: true })).toBeVisible();
  }
});

test("알림 링크와 새로고침은 선택한 세션으로 바로 연결한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_HISTORY !== "1", "Use ./scripts/test-stack history for real seeded history");
  const { root, base } = await openPrivateBrowser(page);
  const records = JSON.parse(readFileSync(join(root, "history-browser.json"), "utf8")) as { key: string }[];
  const key = records[0].key;
  const linked = await page.context().newPage();
  const status: string[] = [];
  const streams: string[][] = [];
  linked.on("request", (request) => {
    const url = new URL(request.url());
    if (url.pathname === "/api/surfaces/status") status.push(url.pathname);
    if (url.pathname === "/api/events") streams.push(url.searchParams.getAll("session"));
  });
  const pane = linked.locator(`[data-session-key="${key}"]`);
  for (const reload of [false, true]) {
    const before = streams.length;
    if (reload) await linked.reload();
    else await linked.goto(base + "/?session=" + encodeURIComponent(key));
    await expect(pane.locator("[data-transcript-row]").first()).toBeVisible();
    await expect(pane.locator("textarea")).toBeVisible();
    await expect.poll(() => streams.length).toBeGreaterThan(before);
    expect(streams[before]).toEqual([key]);
    expect(status).toEqual([]);
    // The address stays that of the session, and the reload opens it from there.
    expect(new URL(linked.url()).searchParams.get("session")).toBe(key);
  }
  await linked.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
  await expect(linked.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  await expect.poll(() => status.length).toBeGreaterThan(0);
  await linked.close();
});
