import { expect, test, type Page } from "@playwright/test";
import { openPrivateBrowser } from "./private-browser";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { dockTerm } from "../src/lib/pane-terms";

const shots = process.env.EZ_TERMINAL_SCREENSHOTS;

async function shot(page: Page, name: string) {
  if (shots) {
    mkdirSync(shots, { recursive: true });
    await page.screenshot({ path: join(shots, name + ".png") });
  }
}

async function type(page: Page, text: string) {
  await page.locator(".xterm:visible").first().click();
  await page.keyboard.type(text + "\n");
}

test("터미널 탭은 exit와 닫기 버튼으로 사라지고 비정상 종료는 다시 시작할 수 있다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120000);
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/terminal-"));
  await page.setViewportSize({ width: 1440, height: 900 });
  const project = await post("/api/projects", { directory: dir, trust: true });
  const title = "터미널 수명 " + project.id;
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: providers[0].id, model: "demo/demo", agent: "build", title });
  await page.getByText(title, { exact: true }).first().click();
  const panel = page.locator("#right-sidebar");
  const terminals = project.workspaces[0].id;
  const list = async () =>
    (await (await page.request.get(base + "/api/workspaces/" + terminals + "/terminals")).json()).items as { status: string }[];
  const tabs = () => page.getByRole("button", { name: /^터미널 \d+ 닫기$/ });
  const empty = () => page.getByText("열려 있는 터미널이 없습니다.");
  // Closing a running shell asks first; an ended tab closes at once.
  const closeConfirm = page.getByRole("dialog", { name: "실행 중인 터미널 닫기" });
  const confirmClose = () => closeConfirm.getByRole("button", { name: "터미널 닫기", exact: true }).click();

  const openTerminalTab = async () => {
    if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
    await panel.getByRole("tab", { name: "터미널", exact: true }).click();
  };
  await openTerminalTab();
  await expect(empty()).toBeVisible();
  await shot(page, "desktop-empty");

  // exit 0 closes the tab by itself, and the Daemon forgets it.
  await panel.getByRole("button", { name: "새 터미널 열기" }).click();
  await expect(tabs()).toHaveCount(1);
  await type(page, "exit 0");
  await expect(tabs()).toHaveCount(0);
  await expect(empty()).toBeVisible();
  await expect.poll(async () => (await list()).length).toBe(0);

  // A non-zero exit keeps the tab with restart and close actions.
  await panel.getByRole("button", { name: "새 터미널 열기" }).click();
  await expect(tabs()).toHaveCount(1);
  await shot(page, "desktop-running");
  await type(page, "exit 3");
  const ended = panel.getByRole("status").filter({ hasText: "종료됨 (코드 3)" });
  await expect(ended).toBeVisible();
  await expect(tabs()).toHaveCount(1);
  await shot(page, "desktop-ended");
  await ended.getByRole("button", { name: "다시 시작" }).click();
  await expect(panel.getByRole("status")).toHaveCount(0);
  await expect(tabs()).toHaveCount(1);
  await expect.poll(async () => (await list()).map((t) => t.status)).toEqual(["running"]);

  // The close button of a running tab asks first and names the terminal; cancelling keeps the shell.
  await tabs().first().click();
  await expect(closeConfirm).toContainText("터미널 1에서 실행 중인 작업(서버, 빌드 등)이 끝납니다.");
  await shot(page, "desktop-close-confirm");
  await closeConfirm.getByRole("button", { name: "취소" }).click();
  await expect(tabs()).toHaveCount(1);
  await expect.poll(async () => (await list()).map((t) => t.status)).toEqual(["running"]);
  // Confirmed (one Enter: the focus is on the confirm button), the tab goes at once and stays gone after reload.
  await tabs().first().click();
  await expect(closeConfirm.getByRole("button", { name: "터미널 닫기", exact: true })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(tabs()).toHaveCount(0);
  await expect.poll(async () => (await list()).length).toBe(0);
  await page.reload();
  await page.getByText(title, { exact: true }).first().click();
  await openTerminalTab();
  await expect(empty()).toBeVisible();
  await expect(tabs()).toHaveCount(0);

  // Dark and light themes keep the ended state readable.
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await panel.getByRole("button", { name: "새 터미널 열기" }).click();
    await expect(tabs()).toHaveCount(1);
    await type(page, "exit 3");
    await expect(panel.getByRole("status").filter({ hasText: "종료됨 (코드 3)" })).toBeVisible();
    await shot(page, "desktop-ended-" + scheme);
    await panel.getByRole("status").getByRole("button", { name: "닫기", exact: true }).click();
    await expect(tabs()).toHaveCount(0);
  }

  // The sidebar and the bottom dock are separate instances: a close in one leaves no stale tab in the other.
  await panel.getByRole("button", { name: "새 터미널 열기" }).click();
  await expect(tabs()).toHaveCount(1);
  await panel.getByRole("button", { name: "새 터미널", exact: true }).click();
  await expect(tabs()).toHaveCount(2);
  await page.getByRole("button", { name: dockTerm(false) }).click();
  await expect(tabs()).toHaveCount(2);
  await tabs().first().click();
  await confirmClose();
  await expect(tabs()).toHaveCount(1);
  await expect.poll(async () => (await list()).length).toBe(1);
  await page.getByRole("button", { name: dockTerm(true) }).click();
  await openTerminalTab();
  await expect(tabs()).toHaveCount(1);
  await tabs().first().click();
  await confirmClose();
  await expect(tabs()).toHaveCount(0);
  await expect.poll(async () => (await list()).length).toBe(0);

  // Mobile sheet.
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경" }).click();
  await page.getByRole("tab", { name: "터미널", exact: true }).click();
  await expect(empty()).toBeVisible();
  await shot(page, "mobile-empty");
  await page.getByRole("button", { name: "새 터미널 열기" }).click();
  await expect(tabs()).toHaveCount(1);
  await shot(page, "mobile-running");
  await type(page, "exit 3");
  await expect(page.getByRole("status").filter({ hasText: "종료됨 (코드 3)" })).toBeVisible();
  await shot(page, "mobile-ended");
  await tabs().first().click();
  await expect(tabs()).toHaveCount(0);
  await expect.poll(async () => (await list()).length).toBe(0);
});

test("1 MiB 붙여넣기는 한 바이트도 빠지지 않고 순서대로 셸에 도착한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120000);
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/terminal-paste-"));
  await page.setViewportSize({ width: 1440, height: 900 });
  const project = await post("/api/projects", { directory: dir, trust: true });
  const title = "터미널 붙여넣기 " + project.id;
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: providers[0].id, model: "demo/demo", agent: "build", title });
  await page.getByText(title, { exact: true }).first().click();
  const panel = page.locator("#right-sidebar");
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  await panel.getByRole("tab", { name: "터미널", exact: true }).click();
  await panel.getByRole("button", { name: "새 터미널 열기" }).click();
  const tabs = () => page.getByRole("button", { name: /^터미널 \d+ 닫기$/ });
  await expect(tabs()).toHaveCount(1);

  // ASCII and Korean, a little over 1 MiB, without a newline: xterm sends a
  // pasted newline as a carriage return, which would change the bytes.
  const unit = "paste 붙여넣기 한글 확인 0123456789 ";
  const paste = unit.repeat(Math.ceil((1 << 20) / Buffer.byteLength(unit)));
  const size = Buffer.byteLength(paste);
  const want = createHash("sha256").update(paste, "utf8").digest("hex");
  // Raw mode without echo (a canonical line stops at 4096 bytes) and bracketed
  // paste off in xterm, so the shell's file holds exactly the pasted bytes.
  await type(page, `stty raw -echo; printf '\\033[?2004lpas%s\\n' te-ready; head -c ${size} > paste.bin; sha256sum paste.bin > paste.sum; stty sane`);
  await expect(panel.locator(".xterm:visible .xterm-rows")).toContainText("paste-ready", { timeout: 15000 });

  // A real paste event: xterm hands the whole text over as one input.
  await panel.locator(".xterm:visible textarea").first().evaluate((textarea, text) => {
    const data = new DataTransfer();
    data.setData("text/plain", text);
    textarea.dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true, cancelable: true }));
  }, paste);

  const sum = join(dir, "paste.sum");
  await expect.poll(() => (existsSync(sum) ? readFileSync(sum, "utf8").split(" ")[0] : ""), { timeout: 60000 }).toBe(want);
  await expect(page.getByText("터미널 입력을 전달하지 못했습니다")).toHaveCount(0);

  await type(page, "exit 0");
  await expect(tabs()).toHaveCount(0);
});

test("숨긴 셸의 출력을 다시 읽고 확인 중에 추가된 탭을 남긴다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120_000);
  await page.addInitScript(() => { Object.assign(window, { __ezTerminalDormantMs: 500 }); });
  const { root, base, post } = await openPrivateBrowser(page);
  const directory = mkdtempSync(join(root, "test-workspaces/terminal-quote-"));
  const project = await post("/api/projects", { directory, trust: true });
  const workspace = project.workspaces[0].id;
  const path = `/api/workspaces/${workspace}/terminals`;
  const list = async () => (await (await page.request.get(base + path)).json()).items as { id: string; status: string }[];
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  const { key } = await post("/api/sessions", { project: project.id, workspace, provider: providers[0].id, model: "demo/demo", agent: "build", title: "출력 인용 확인" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(base + "/?session=" + encodeURIComponent(key));
  const composer = page.locator("textarea[placeholder^='메시지 입력']").first();
  await composer.fill("진단 메모");
  const panel = page.locator("#right-sidebar");
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  await panel.getByRole("tab", { name: "터미널", exact: true }).click();
  await panel.getByRole("button", { name: "새 터미널 열기" }).click();
  const tabs = panel.locator("[data-terminal-id]");
  await expect(tabs).toHaveCount(1);
  const kept = (await list())[0].id;
  const original = panel.locator(`[data-terminal-id="${kept}"]`);
  await type(page, `PS1='demo$ '; seq -f 'output %03g' 1 80; echo test-"marker"`);
  await expect(panel.locator(".xterm-rows")).toContainText("test-marker");
  await panel.getByRole("button", { name: "새 터미널", exact: true }).click();
  await expect(tabs).toHaveCount(2);
  await expect(panel.locator(`[data-terminal-dormant="${kept}"]`)).toHaveCount(1);
  let attempts = 0;
  await page.route("**/terminals/*/history?*", (route) =>
    ++attempts === 1 ? route.fulfill({ status: 503, body: "잠시 중단" }) : route.continue());
  await original.click({ button: "right" });
  await page.locator('[data-menu-id="quote-output"]').click();
  const retry = page.getByRole("button", { name: "다시 읽기", exact: true });
  await expect(retry).toBeVisible();
  await expect(composer).toHaveValue("진단 메모");
  await shot(page, "desktop-terminal-retry");
  await retry.click();
  await expect(composer).toHaveValue(/진단 메모[\s\S]+test-marker/);
  expect((await composer.inputValue()).match(/test-marker/g)).toHaveLength(1);
  expect(attempts).toBe(2);
  await shot(page, "desktop-terminal-quote");

  await original.click({ button: "right" });
  await page.locator('[data-menu-id="close-others"]').click();
  const question = page.getByRole("dialog", { name: "다른 터미널 닫기" });
  await expect(question).toContainText("출력 기록");
  const late = await post(path, { cols: 100, rows: 28 });
  await question.getByRole("button", { name: "1개 닫기" }).click();
  await expect.poll(async () => (await list()).map((t) => t.id).sort()).toEqual([kept, late.id].sort());
  await expect(tabs).toHaveCount(2);
  await panel.locator(`[data-terminal-id="${late.id}"]`).getByRole("button", { name: /^터미널 \d+$/ }).click();
  await type(page, "exit 3");
  await expect(panel.getByRole("status").filter({ hasText: "코드 3" })).toBeVisible();
  await original.click({ button: "right" });
  await page.locator('[data-menu-id="close-others"]').click();
  await expect(tabs).toHaveCount(1);
  await expect(question).toHaveCount(0);
  await tabs.first().getByRole("button", { name: /1 닫기/ }).click();
  await page.getByRole("button", { name: "터미널 닫기", exact: true }).click();
  await expect.poll(async () => (await list()).length).toBe(0);
});
