import { expect, test } from "@playwright/test";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { sessionMenu } from "./session-page";

test("협업 생성과 첫 전송의 응답을 잃어도 하나의 세션에서 한 번만 실행한다", async ({ page, browser }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(130_000);
  const { root, base, post } = await openPrivateBrowser(page);
  const project = await post("/api/projects", { directory: mkdtempSync(join(root, "test-workspaces/collaboration-")), trust: true });
  const title = "협업 복구 " + project.id;
  const state = async () => (await page.request.get(base + "/api/state")).json();
  const { providers } = await state();
  const original = await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id,
    provider: providers[0].id, model: "demo/demo", agent: "build", title });
  const observer = await browser.newPage();
  const shots = process.env.EZ_PHASE3_SHOTS;
  try {
    await openPrivateBrowser(observer);
    for (const view of [page, observer]) {
      await view.setViewportSize({ width: 1440, height: 900 });
      await view.getByText(title, { exact: true }).first().click();
      await view.getByRole("button", { name: "메시지에 추가" }).click();
      await expect(view.locator('[data-menu-id="rich-ui"]')).toBeEnabled();
    }
    // The observer's menu stays open and follows what the other page does.
    const remote = observer.locator('[data-menu-id="rich-ui"]');
    const own = page.locator('[data-menu-id="rich-ui"]');
    await expect(remote).toHaveAttribute("aria-checked", "true");
    await own.click();
    await expect(remote).toHaveAttribute("aria-checked", "false", { timeout: 15_000 });
    await page.route("**/api/ui-guide", async (route) => route.request().method() === "PUT"
      ? route.fulfill({ status: 503, body: "설정 저장 일시 중단" }) : route.continue());
    await page.getByRole("button", { name: "메시지에 추가" }).click();
    await own.click();
    await expect(page.getByText("A2UI 카드 설정을 바꿨는지 확인하지 못했습니다", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "메시지에 추가" }).click();
    await expect(own).toHaveAttribute("aria-checked", "false");
    await expect(remote).toHaveAttribute("aria-checked", "false");
    for (const view of [page, observer]) await view.keyboard.press("Escape");
    await page.unroute("**/api/ui-guide");
    const opened: string[] = [];
    const ids: string[] = [];
    const prompts: string[] = [];
    await page.route("**/api/sessions", async (route) => {
      if (route.request().method() !== "POST") return route.continue();
      const response = await route.fetch();
      if (!response.ok()) return route.fulfill({ response });
      ids.push(route.request().postDataJSON().requestId);
      opened.push((await response.json()).key);
      if (opened.length === 1) return route.abort("failed");
      await route.fulfill({ response });
    });
    await page.route("**/api/sessions/*/prompt", async (route) => {
      const response = await route.fetch();
      if (!response.ok()) return route.fulfill({ response });
      prompts.push(route.request().postDataJSON().text);
      await route.abort("failed");
    });
    await sessionMenu(page.locator(`[data-session-key="${original.key}"]`), "협업", "세션 이어가기");
    const dialog = page.getByRole("dialog", { name: "다른 Provider와 협업" });
    await dialog.getByRole("button", { name: /세션 이어가기/ }).click();
    const instruction = "첫 지시를 한 번만 처리해 주세요.";
    await dialog.getByLabel("전달할 지시").fill(instruction);
    await expect(dialog.locator("[data-collaboration-preview]")).toHaveText(instruction);
    if (shots) await page.screenshot({ path: join(shots, "desktop-handoff.png") });
    await dialog.getByRole("button", { name: "지금 전송" }).click();
    const recover = dialog.getByRole("button", { name: "세션 생성 다시 확인" });
    await expect(recover).toBeEnabled({ timeout: 30_000 });
    if (shots) {
      await page.setViewportSize({ width: 390, height: 844 });
      await recover.scrollIntoViewIfNeeded();
      await page.screenshot({ path: join(shots, "mobile-recovery.png") });
      await page.setViewportSize({ width: 1440, height: 900 });
    }
    await recover.click();
    await expect.poll(() => prompts.length, { timeout: 30_000 }).toBe(1);
    const check = dialog.getByRole("button", { name: "전송 결과 확인" });
    if (await check.isVisible()) await check.click();
    await expect(dialog).toBeHidden({ timeout: 30_000 });
    expect(ids).toHaveLength(2);
    expect(ids[0]).toMatch(/^[a-f0-9]{32}$/);
    expect(ids[1]).toBe(ids[0]);
    expect(opened).toEqual([opened[0], opened[0]]);
    expect(prompts).toEqual([instruction]);
    const summary = await state();
    expect(summary.sessions.filter((row: { project: string }) => row.project === project.id)).toHaveLength(2);
    await expect.poll(async () => {
      const result = await page.request.get(base + "/api/sessions/" + encodeURIComponent(opened[0]));
      const detail = await result.json();
      return detail.messages.filter((item: { role: string }) => item.role === "user").length;
    }, { timeout: 30_000 }).toBe(1);
  } finally {
    await observer.close();
  }
});
