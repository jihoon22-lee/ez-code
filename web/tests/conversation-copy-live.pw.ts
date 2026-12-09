import { expect, test, type Locator, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// Copy and export on a real seeded history (more than one Native page) from
// both pinned binaries: per-turn copy, range copy, selection mode, the
// Daemon-assembled whole conversation, the file export, a native mouse
// selection and the clipboard fallback.

const REPLY =
  "데모 작업을 시작했습니다. 두 Provider는 독립된 환경에서 실행됩니다. 현재 세션의 이벤트를 수집하고 있습니다. Gateway 연결이 끊겨도 작업은 계속됩니다. 로컬 모델 응답을 완료했습니다.";
const PROMPT = "Continue the isolated history.";

test.use({ permissions: ["clipboard-read", "clipboard-write"] });

const clipboard = (page: Page) => page.evaluate(() => navigator.clipboard.readText());

async function openSession(page: Page, key: string) {
  await page.keyboard.press("Control+k");
  await page.locator("[cmdk-input]").fill(key);
  await page.locator("[cmdk-item]").first().click();
  const pane = page.locator(`[data-session-key="${key}"]`);
  await expect(pane.locator("article").filter({ hasText: REPLY }).last()).toBeVisible();
  return pane;
}

async function sessionMenu(page: Page, pane: Locator, item: string) {
  await pane.getByRole("button", { name: "대화 복사·내보내기" }).click();
  await page.getByRole("menuitem", { name: item, exact: true }).click();
}

test("대화를 턴·범위·선택·전체로 복사하고 파일로 내보낸다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_HISTORY !== "1", "Use ./scripts/test-stack history for real seeded history");
  test.setTimeout(120_000);
  const { root, base } = await openPrivateBrowser(page);
  const records = JSON.parse(readFileSync(join(root, "history-browser.json"), "utf8")) as { key: string; earliest: string }[];
  expect(records).toHaveLength(2);

  for (const record of records) {
    const pane = await openSession(page, record.key);
    const reply = pane.locator("article").filter({ hasText: REPLY }).last();
    const prompt = pane.locator("[data-turn-key]").filter({ hasText: PROMPT }).last();

    // One click copies the turn as plain text; the control is visible at rest.
    const copy = reply.getByRole("button", { name: "응답 복사", exact: true });
    await expect(copy).toBeVisible();
    await page.evaluate(() => navigator.clipboard.writeText(""));
    await copy.click();
    await expect(reply.getByRole("button", { name: "복사됨" })).toBeVisible();
    expect(await clipboard(page)).toBe(REPLY);

    await reply.getByRole("button", { name: "응답 복사 옵션" }).click();
    await page.getByRole("menuitem", { name: "Markdown으로 복사" }).click();
    await expect.poll(() => clipboard(page)).toBe(REPLY);

    // From the prompt to the end: two sections with role headings.
    await page.evaluate(() => navigator.clipboard.writeText(""));
    await prompt.getByRole("button", { name: "내 메시지 복사 옵션" }).click();
    await page.getByRole("menuitem", { name: "여기부터 끝까지 복사" }).click();
    await expect.poll(() => clipboard(page)).toContain(REPLY);
    const range = await clipboard(page);
    expect(range.match(/^## /gm)).toHaveLength(2);
    expect(range).toMatch(new RegExp(`^## 사용자 · [0-9-]+ [0-9:]+\\n\\n${PROMPT.replace(".", "\\.")}\\n\\n## 어시스턴트 \\(`));

    // Selection mode: click, Shift-click range, copy as Markdown, Esc leaves.
    await sessionMenu(page, pane, "선택해서 복사");
    const bar = pane.locator("[data-selection-bar]");
    await expect(bar).toContainText("메시지를 선택하세요");
    const boxes = pane.getByRole("checkbox");
    const count = await boxes.count();
    await boxes.nth(count - 1).click();
    await boxes.nth(count - 3).click({ modifiers: ["Shift"] });
    await expect(bar).toContainText("3개 선택");
    await bar.getByRole("button", { name: "Markdown으로 복사" }).click();
    await expect(bar).toBeHidden();
    const selected = await clipboard(page);
    expect(selected.match(/^## /gm)).toHaveLength(3);
    expect(selected.endsWith(REPLY)).toBe(true);
    await sessionMenu(page, pane, "선택해서 복사");
    await expect(bar).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(bar).toBeHidden();

    // Whole conversation, assembled by the Daemon across every page.
    const exported = await page.request.get(`${base}/api/sessions/${encodeURIComponent(record.key)}/export?format=json`);
    expect(exported.ok()).toBeTruthy();
    const messages = (await exported.json()).messages as { role: string; text: string }[];
    expect(messages.length).toBeGreaterThan(100);
    const users = messages.filter((m) => m.role === "user").length;
    await page.evaluate(() => navigator.clipboard.writeText(""));
    await sessionMenu(page, pane, "대화 전체 복사");
    await expect.poll(() => clipboard(page), { timeout: 20_000 }).toContain(REPLY);
    const whole = await clipboard(page);
    expect(whole.startsWith("# Pagination fixture\n")).toBe(true);
    expect(whole).toContain(record.earliest);
    expect(whole.match(/^## 사용자/gm)).toHaveLength(users);

    const [download] = await Promise.all([page.waitForEvent("download"), sessionMenu(page, pane, "Markdown 파일로 내보내기")]);
    expect(download.suggestedFilename()).toMatch(/^Pagination fixture-\d{8}-\d{4}\.md$/);
    const file = readFileSync((await download.path())!, "utf8");
    expect(file.match(/^## 사용자/gm)).toHaveLength(users);
    expect(file.indexOf(record.earliest)).toBeLessThan(file.indexOf(PROMPT));

    // A mouse selection over a turn copies its text without control labels.
    const native = await reply.evaluate((article) => {
      const range = document.createRange();
      range.selectNodeContents(article);
      const selection = window.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
      const text = selection.toString();
      selection.removeAllRanges();
      return text;
    });
    expect(native).toContain(REPLY);
    expect(native).not.toMatch(/복사|재시도/);
  }

  // Above 1 MiB the whole-conversation copy asks first and can save a file instead.
  const big = `# 큰 대화\n\n${"가나다라 ".repeat(260_000)}\n`;
  await page.route("**/export?format=markdown*", (route) =>
    route.fulfill({ status: 200, contentType: "text/markdown; charset=utf-8", body: big }));
  const last = page.locator(`[data-session-key="${records[1].key}"]`);
  await sessionMenu(page, last, "대화 전체 복사");
  const ask = page.getByRole("dialog", { name: "긴 대화를 복사할까요?" });
  await expect(ask).toBeVisible();
  await expect(ask).toContainText("MB");
  const [saved] = await Promise.all([page.waitForEvent("download"), ask.getByRole("button", { name: "파일로 저장" }).click()]);
  expect(saved.suggestedFilename()).toMatch(/^Pagination fixture-\d{8}-\d{4}\.md$/);
  expect(readFileSync((await saved.path())!, "utf8")).toBe(big);
  await expect(ask).toBeHidden();
  await page.unroute("**/export?format=markdown*");

  // Without a usable clipboard the text opens in a select-all dialog.
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
    document.execCommand = () => false;
  });
  await page.reload();
  const pane = await openSession(page, records[0].key);
  await pane.locator("article").filter({ hasText: REPLY }).last().getByRole("button", { name: "응답 복사", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "메시지 복사" });
  await expect(dialog).toBeVisible();
  await expect(page.getByText("클립보드에 복사하지 못했습니다")).toBeVisible();
  await expect(dialog.locator("textarea")).toHaveValue(REPLY);
  expect(await dialog.locator("textarea").evaluate((el: HTMLTextAreaElement) => el.selectionEnd - el.selectionStart)).toBe(REPLY.length);
  await dialog.getByRole("button", { name: "닫기" }).first().click();
  await expect(dialog).toBeHidden();
});
