import { expect, test, type Locator, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser, registeredProviders } from "./private-browser";

// Copy and export on the "Export fixture" sessions that history-test.py
// imports into every pinned binary: 330 Native rows over four pages, a
// failing webfetch step and an errored reply in Session.StructuredError shape,
// and a last answer with a heading, a code fence and a table.

const RICH_HEADING = "설치 절차";
const RICH_FENCE = "```bash\npnpm install\n```";
const RICH_TABLE = "| 단계 | 명령 |";

interface CopyRecord {
  key: string;
  prompt: string;
  toolError: string;
  replyError: string;
}

test.use({ permissions: ["clipboard-read", "clipboard-write"] });

const clipboard = (page: Page) => page.evaluate(() => navigator.clipboard.readText());
const clearClipboard = (page: Page) => page.evaluate(() => navigator.clipboard.writeText(""));
const roleHeadings = (text: string) => text.match(/^## (사용자|어시스턴트)/gm)?.length ?? 0;

function records(root: string): CopyRecord[] {
  const list = JSON.parse(readFileSync(join(root, "copy-browser.json"), "utf8")) as CopyRecord[];
  expect(list).toHaveLength(registeredProviders(root));
  return list;
}

async function openSession(page: Page, key: string) {
  await page.keyboard.press("Control+k");
  await page.locator("[cmdk-input]").fill(key);
  await page.locator("[cmdk-item]").first().click();
  const pane = page.locator(`[data-session-key="${key}"]`);
  const rich = pane.locator("article").filter({ hasText: "pnpm install" }).last();
  await expect(rich).toBeVisible();
  return { pane, rich };
}

async function sessionMenu(page: Page, pane: Locator, item: string) {
  await pane.getByRole("button", { name: "대화 복사·내보내기" }).click();
  await page.getByRole("menuitem", { name: item, exact: true }).click();
}

/** Product of the element's and every ancestor's opacity: 1 means visible at rest. */
const effectiveOpacity = (target: Locator) =>
  target.evaluate((el) => {
    let value = 1;
    for (let node: Element | null = el; node; node = node.parentElement) value *= Number(getComputedStyle(node).opacity);
    return value;
  });

test("메시지를 Markdown·텍스트·도구 단계로 복사하고, 질문과 함께·선택·전체로 복사하고 파일로 저장한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_HISTORY !== "1", "Use ./scripts/test-stack history for real seeded history");
  test.setTimeout(180_000);
  const { root, base } = await openPrivateBrowser(page);
  const status = page.locator("[data-copy-status]");

  for (const record of records(root)) {
    const { pane, rich } = await openSession(page, record.key);
    await page.mouse.move(0, 0);

    // The fence is highlighted by Shiki (both themes as CSS variables), not
    // left as the plain text shown when a grammar or theme fails to load.
    const fence = rich.locator('.ez-code-block[data-lang="bash"] pre.shiki');
    await expect(fence).toHaveText("pnpm install");
    await expect(fence.locator('span[style*="--shiki-dark"]').filter({ hasText: "pnpm" }).first()).toBeVisible();

    // The transcript shows both StructuredError messages.
    const toolCard = rich.locator("[data-tool-card]").filter({ hasText: record.toolError }).first();
    await expect(toolCard).toBeVisible();
    // V2 repeats the message in the call's content; it shows once, as the error.
    await expect(toolCard.getByText(record.toolError, { exact: true })).toHaveCount(1);
    await expect(pane.getByText(record.replyError).first()).toBeVisible();

    // The copy control is visible at rest (no hover), through every ancestor.
    const copy = rich.getByRole("button", { name: "응답 복사 (Markdown)", exact: true });
    const menu = rich.getByRole("button", { name: "응답 복사 옵션" });
    expect(await effectiveOpacity(copy)).toBe(1);
    expect(await effectiveOpacity(menu)).toBe(1);
    // On a desktop the header shows the model and the token count.
    await expect(rich.getByText(/\d+(\.\d)?k tok/)).toBeVisible();
    await expect(rich.getByText("demo-extended-reasoning-preview-2026-12-09")).toBeVisible();

    // Keyboard: from the answer's first line, Shift+Tab reaches the menu and
    // then the copy button; Enter copies Markdown and the result is announced.
    await rich.getByText("먼저 확인해 볼게요.").click();
    await page.keyboard.press("Shift+Tab");
    await expect(menu).toBeFocused();
    await page.keyboard.press("Shift+Tab");
    await expect(copy).toBeFocused();
    await clearClipboard(page);
    await page.keyboard.press("Enter");
    await expect.poll(() => clipboard(page)).toContain(RICH_FENCE);
    const markdown = await clipboard(page);
    expect(markdown).toContain(`## ${RICH_HEADING}`);
    expect(markdown).toContain(RICH_TABLE);
    expect(markdown).not.toContain(record.toolError);
    await expect(copy).toContainText("복사됨");
    await expect(status).toContainText("응답을 Markdown으로 복사했습니다 ·");

    // Shift+F10 on the focused turn opens its menu, marked on the turn; Esc gives focus back.
    await page.keyboard.press("Shift+F10");
    const turnMenu = page.getByRole("menu");
    await expect(turnMenu.getByRole("menuitem", { name: "질문과 함께 복사" })).toBeVisible();
    await expect(rich).toHaveAttribute("data-state", "open");
    await page.keyboard.press("Escape");
    await expect(turnMenu).toHaveCount(0);
    await expect(copy).toBeFocused();
    await expect(rich).not.toHaveAttribute("data-state", "open");

    // A link and a code block's own controls keep the browser's menu: ours does not open.
    const link = rich.getByRole("link", { name: "설치 안내" });
    await expect(link).toHaveAttribute("data-native-menu", "");
    await link.click({ button: "right" });
    await expect(turnMenu).toHaveCount(0);
    await rich.locator(".ez-code-actions button").first().click({ button: "right" });
    await expect(turnMenu).toHaveCount(0);
    await page.keyboard.press("Escape");

    // Plain text drops the Markdown syntax; tool steps add the failing call.
    await menu.click();
    await page.getByRole("menuitem", { name: "텍스트로 복사 (서식 없이)" }).click();
    await expect.poll(() => clipboard(page)).not.toBe(markdown);
    const plain = await clipboard(page);
    expect(plain).toContain("pnpm install");
    expect(plain).toContain(RICH_HEADING);
    expect(plain).not.toContain("```");
    expect(plain).not.toMatch(/^## /m);
    await expect(status).toContainText("응답을 텍스트로 복사했습니다");

    await menu.click();
    await page.getByRole("menuitem", { name: "도구 단계 포함해 복사" }).click();
    await expect.poll(() => clipboard(page)).toContain("> **도구** `webfetch` · 오류");
    expect(await clipboard(page)).toContain(`> 오류: ${record.toolError}`);

    // The question with its answer, in one action.
    await menu.click();
    await page.getByRole("menuitem", { name: "질문과 함께 복사" }).click();
    await expect.poll(() => clipboard(page)).toContain(`## 사용자`);
    const pair = await clipboard(page);
    expect(roleHeadings(pair)).toBe(2);
    expect(pair.indexOf(record.prompt)).toBeLessThan(pair.indexOf(RICH_FENCE));
    await expect(page.getByText("메시지 2개를 Markdown으로 복사했습니다 ·").first()).toBeVisible();

    // A real Ctrl+C over the rendered answer copies its text, not the controls.
    await clearClipboard(page);
    await rich.evaluate((article) => {
      const range = document.createRange();
      range.selectNodeContents(article);
      window.getSelection()!.removeAllRanges();
      window.getSelection()!.addRange(range);
    });
    await page.keyboard.press("Control+c");
    await expect.poll(() => clipboard(page)).toContain("pnpm install");
    const native = await clipboard(page);
    expect(native).toContain(RICH_HEADING);
    expect(native).toContain("make build");
    expect(native).not.toMatch(/복사|재시도/);
    await page.evaluate(() => window.getSelection()!.removeAllRanges());

    // Selection mode keeps turns mounted: a step card closed before stays closed.
    await toolCard.getByRole("button").first().click();
    const errorLine = rich.getByText(record.toolError, { exact: true });
    await expect(errorLine).toHaveCount(0);

    // Keyboard into selection mode from the answer's menu: the answer's
    // checkbox takes focus, checked, and the mode is announced.
    await menu.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("menuitem").first()).toBeFocused();
    await page.keyboard.press("End");
    await expect(page.getByRole("menuitem", { name: "메시지 선택…" })).toBeFocused();
    await page.keyboard.press("Enter");
    const bar = pane.locator("[data-selection-bar]");
    await expect(bar).toBeVisible();
    await expect(status).toContainText("메시지 선택: 복사할 메시지를 고르세요");
    const boxes = pane.getByRole("checkbox");
    const count = await boxes.count();
    const last = boxes.nth(count - 1);
    await expect(last).toBeFocused();
    await expect(last).toHaveAttribute("aria-checked", "true");
    await expect(last).toHaveAccessibleName(/^응답 선택 · .+: 먼저 확인해 볼게요\./);
    await expect(errorLine).toHaveCount(0);
    await expect(bar).toContainText("1개 선택");

    // Shift+Space on an earlier checkbox selects the range from the anchor.
    // The boxes are found by turn: focusing one scrolls the virtualized list,
    // which mounts other turns and shifts positions.
    const last3 = [count - 3, count - 2, count - 1];
    const names = await Promise.all(last3.map((i) => boxes.nth(i).getAttribute("aria-label")));
    expect(new Set(names).size).toBe(3);
    const turnKeys = await Promise.all(last3.map((i) => boxes.nth(i).evaluate((el) => el.closest("[data-selectable-turn]")!.getAttribute("data-selectable-turn")!)));
    const range = turnKeys.map((key) => pane.locator(`[data-selectable-turn="${key}"] [data-selection-checkbox]`));
    await range[0].focus();
    await page.keyboard.press("Shift+Space");
    await expect(bar).toContainText("3개 선택");
    for (const box of range) await expect(box).toHaveAttribute("aria-checked", "true");

    // Esc in the search box closes the search only.
    await page.keyboard.press("Control+f");
    const search = pane.getByPlaceholder("대화 내용 검색…");
    await expect(search).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(search).toBeHidden();
    await expect(bar).toBeVisible();

    // Older pages are not loaded: the bar says so and offers the whole conversation.
    await expect(bar.locator("[data-selection-partial]")).toContainText("이전 메시지는 불러온 만큼만 포함됩니다");

    // "복사" on the bar copies the three as Markdown and leaves the mode;
    // focus returns to the menu button that started it.
    await clearClipboard(page);
    await bar.getByRole("button", { name: "복사", exact: true }).click();
    await expect(bar).toBeHidden();
    await expect.poll(() => clipboard(page)).toContain(RICH_FENCE);
    expect(roleHeadings(await clipboard(page))).toBe(3);
    await expect(page.getByText("메시지 3개를 Markdown으로 복사했습니다 ·").first()).toBeVisible();
    await expect(errorLine).toHaveCount(0);

    // Esc returns focus to where the mode began.
    await menu.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("menuitem").first()).toBeFocused();
    await page.keyboard.press("End");
    await expect(page.getByRole("menuitem", { name: "메시지 선택…" })).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(bar).toBeVisible();
    await expect(boxes.last()).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(bar).toBeHidden();
    await expect(menu).toBeFocused();

    // The labelled "선택" button toggles the mode; "불러온 메시지 모두 선택",
    // then the hint's whole-conversation copy, assembled across every page.
    const select = pane.getByRole("button", { name: "선택", exact: true });
    await select.click();
    await expect(select).toHaveAttribute("aria-pressed", "true");
    // In selection mode a right-click on a turn opens the same menu; "메시지 선택…" adds that turn.
    await expect(bar.locator("[data-selection-count]")).toHaveText("메시지를 선택하세요");
    await rich.locator(":scope > div").first().click({ button: "right", position: { x: 200, y: 8 } });
    await page.getByRole("menuitem", { name: "메시지 선택…" }).click();
    await expect(bar.locator("[data-selection-count]")).toHaveText("1개 선택");
    await bar.getByRole("button", { name: "불러온 메시지 모두 선택" }).click();
    // Every loaded turn, including the ones the virtual list has not rendered.
    const rendered = await pane.locator("[data-selection-checkbox]:not([disabled])").count();
    await expect(bar.locator("[data-selection-count]")).toHaveText(/^\d+개 선택$/);
    const enabled = Number((await bar.locator("[data-selection-count]").innerText()).replace(/\D/g, ""));
    expect(enabled).toBeGreaterThan(rendered);

    const exported = await page.request.get(`${base}/api/sessions/${encodeURIComponent(record.key)}/export?format=json`);
    expect(exported.ok()).toBeTruthy();
    const messages = (await exported.json()).messages as { role: string }[];
    expect(messages.length).toBeGreaterThan(enabled);
    const users = messages.filter((m) => m.role === "user").length;
    await clearClipboard(page);
    await bar.getByRole("button", { name: "대화 전체 복사" }).click();
    await expect.poll(() => clipboard(page), { timeout: 20_000 }).toContain(RICH_FENCE);
    const whole = await clipboard(page);
    expect(whole.startsWith("# Export fixture\n")).toBe(true);
    expect(whole.match(/^## 사용자/gm)).toHaveLength(users);
    expect(whole).toContain(record.replyError);
    await bar.getByRole("button", { name: "완료" }).click();
    await expect(bar).toBeHidden();
    await expect(select).toHaveAttribute("aria-pressed", "false");
    await expect(select).toBeFocused();

    // While the Daemon assembles the conversation, a progress toast stays and
    // the session entries are disabled; it then names format and size.
    await page.route("**/export?format=markdown*", async (route) => {
      await new Promise((resolve) => setTimeout(resolve, 1500));
      await route.continue();
    });
    await clearClipboard(page);
    await sessionMenu(page, pane, "대화 전체 복사 (Markdown)");
    await expect(page.getByText("대화 전체를 불러오는 중…").first()).toBeVisible();
    await pane.getByRole("button", { name: "대화 복사·내보내기" }).click();
    await expect(page.getByRole("menuitem", { name: "대화 전체 복사 (Markdown)" })).toHaveAttribute("data-disabled", "");
    await page.keyboard.press("Escape");
    await expect.poll(() => clipboard(page), { timeout: 20_000 }).toContain(RICH_FENCE);
    await expect(page.getByText(/^대화 전체를 Markdown으로 복사했습니다 · /).first()).toBeVisible();
    await page.unroute("**/export?format=markdown*");

    const [download] = await Promise.all([page.waitForEvent("download"), sessionMenu(page, pane, "Markdown 파일로 내보내기")]);
    expect(download.suggestedFilename()).toMatch(/^Export fixture-\d{8}-\d{4}\.md$/);
    const file = readFileSync((await download.path())!, "utf8");
    expect(file.match(/^## 사용자/gm)).toHaveLength(users);
    expect(file).toContain(record.replyError);
  }

  // Above 1 MiB the whole-conversation copy asks first and can save a file instead.
  const big = `# 큰 대화\n\n${"가나다라 ".repeat(260_000)}\n`;
  await page.route("**/export?format=markdown*", (route) =>
    route.fulfill({ status: 200, contentType: "text/markdown; charset=utf-8", body: big }));
  const list = records(root);
  // The session the loop opened last is the one on screen.
  const lastPane = page.locator(`[data-session-key="${list[list.length - 1].key}"]`);
  await sessionMenu(page, lastPane, "대화 전체 복사 (Markdown)");
  const ask = page.getByRole("dialog", { name: "긴 대화를 복사할까요?" });
  await expect(ask).toBeVisible();
  await expect(ask).toContainText("MB");
  const [saved] = await Promise.all([page.waitForEvent("download"), ask.getByRole("button", { name: "파일로 저장" }).click()]);
  expect(saved.suggestedFilename()).toMatch(/^Export fixture-\d{8}-\d{4}\.md$/);
  expect(readFileSync((await saved.path())!, "utf8")).toBe(big);
  await expect(ask).toBeHidden();
  await page.unroute("**/export?format=markdown*");

  // Without a usable clipboard the text opens in a select-all dialog, the
  // failure is announced as an alert, and a failed "다시 복사" says so.
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
    document.execCommand = () => false;
  });
  await page.reload();
  const { rich } = await openSession(page, list[0].key);
  await rich.getByRole("button", { name: "응답 복사 (Markdown)", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "메시지 복사" });
  await expect(dialog).toBeVisible();
  await expect(page.locator("[data-copy-alert]")).toContainText("클립보드에 복사하지 못했습니다");
  const area = dialog.locator("textarea");
  await expect(area).toHaveValue(/```bash\npnpm install\n```/);
  const length = (await area.inputValue()).length;
  expect(await area.evaluate((el: HTMLTextAreaElement) => el.selectionEnd - el.selectionStart)).toBe(length);
  await dialog.getByRole("button", { name: "다시 복사" }).click();
  await expect(dialog).toContainText(/복사하지 못했습니다 · (⌘C|Ctrl\+C)를 누르세요/);
  await dialog.getByRole("button", { name: "닫기" }).first().click();
  await expect(dialog).toBeHidden();
});

for (const colorScheme of ["dark", "light"] as const) {
  test.describe(`390 px touch, ${colorScheme}`, () => {
    test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, colorScheme });

    test("복사 컨트롤과 선택 막대는 터치로 누르기 충분히 크고, 응답 머리글은 한 줄이다", async ({ page }) => {
      test.skip(process.env.EZ_CODE_TEST_HISTORY !== "1", "Use ./scripts/test-stack history for real seeded history");
      test.setTimeout(90_000);
      const { root } = await openPrivateBrowser(page);
      const [record] = records(root);
      const { pane, rich } = await openSession(page, record.key);
      expect(await page.evaluate(() => matchMedia("(pointer: coarse)").matches)).toBe(true);

      const big = async (target: Locator) => {
        const box = (await target.boundingBox())!;
        expect(box, await target.evaluate((el) => el.outerHTML.slice(0, 120))).toBeTruthy();
        expect(box.height).toBeGreaterThanOrEqual(36);
        expect(box.width).toBeGreaterThanOrEqual(36);
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(390);
      };
      const copy = rich.getByRole("button", { name: "응답 복사 (Markdown)", exact: true });
      const menu = rich.getByRole("button", { name: "응답 복사 옵션" });
      expect(await effectiveOpacity(copy)).toBe(1);
      await big(copy);
      await big(menu);

      // Every rendered answer keeps its name, time, 재시도, 복사 and "…" on one row,
      // including answers that report usage and the one with a long model name.
      const richHeader = rich.locator(":scope > div").first();
      await expect(richHeader).toContainText(/\d+(\.\d)?k tok/);
      const headers = pane.locator("article[data-turn-key] > div:first-child");
      const count = await headers.count();
      expect(count).toBeGreaterThan(1);
      for (let i = 0; i < count; i++) {
        const header = headers.nth(i);
        if (!(await header.isVisible())) continue;
        expect((await header.boundingBox())!.height, await header.innerText()).toBeLessThan(44);
      }
      const retry = rich.getByRole("button", { name: "재시도" });
      if (await retry.count()) await big(retry);

      // Long-press: on the answer's text it stays the platform's text selection;
      // on the header it opens the same menu as the "…".
      const cdp = await page.context().newCDPSession(page);
      const longPress = async (target: Locator) => {
        await target.scrollIntoViewIfNeeded();
        const b = (await target.boundingBox())!;
        const p = { x: Math.round(b.x + Math.min(b.width / 2, 40)), y: Math.round(b.y + b.height / 2) };
        await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [p] });
        await page.waitForTimeout(900);
        await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
      };
      await longPress(rich.getByText("먼저 확인해 볼게요."));
      await expect(page.getByRole("menu")).toHaveCount(0);
      await longPress(rich.locator(":scope > div").first().getByText("OpenCode"));
      await expect(page.getByRole("menuitem", { name: "질문과 함께 복사" })).toBeVisible();
      const shots = process.env.EZ_PHASE6_SHOTS;
      if (shots) await page.screenshot({ path: `${shots}/conversation-turn-long-press-390-${colorScheme}.png` });
      await page.keyboard.press("Escape");
      await expect(page.getByRole("menu")).toHaveCount(0);
      await page.evaluate(() => window.getSelection()?.removeAllRanges());

      await clearClipboard(page);
      await copy.tap();
      await expect.poll(() => clipboard(page)).toContain(RICH_FENCE);

      await pane.getByRole("button", { name: "선택", exact: true }).tap();
      const bar = pane.locator("[data-selection-bar]");
      await expect(bar).toBeVisible();
      const box = pane.getByRole("checkbox").last();
      await big(box);
      await box.tap();
      await expect(bar).toContainText("1개 선택");
      for (const name of ["불러온 메시지 모두 선택", "복사", "텍스트로 복사", "파일로 저장", "완료"]) {
        const button = bar.getByRole("button", { name, exact: true });
        await expect(button).toBeVisible();
        await big(button);
      }
      // The session has older pages, so the bar says only loaded messages are included.
      await expect(bar.locator("[data-selection-partial]")).toContainText("이전 메시지는 불러온 만큼만 포함됩니다");
      await big(bar.getByRole("button", { name: "대화 전체 복사" }));
      await bar.getByRole("button", { name: "완료" }).tap();
      await expect(bar).toBeHidden();
    });
  });
}
