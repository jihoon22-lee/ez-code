import { expect, test } from "@playwright/test";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { openSettings } from "./settings-page";

test("새 실행을 받지 않게 한 것은 다른 브라우저에도 보이고, 끄면 새 세션을 받는다", async ({ page, browser }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120_000);
  const { base, root, post } = await openPrivateBrowser(page);
  const project = await post("/api/projects", { directory: mkdtempSync(join(root, "test-workspaces/upgrade-")), trust: true });
  const phone = await browser.newPage({ viewport: { width: 390, height: 844 }, hasTouch: true });
  const shots = process.env.EZ_PHASE3_SHOTS;
  try {
    const other = await openPrivateBrowser(phone);
    const { providers } = await (await page.request.get(base + "/api/state")).json();
    const data = {
      project: project.id, workspace: project.workspaces[0].id,
      provider: providers[0].id, model: "demo/demo", agent: "build", title: "일시 중지 해제 후",
    };
    await openSettings(page, "앱");
    const toggle = (view: typeof page) => view.getByRole("switch", { name: "새 실행 받지 않기" });
    await toggle(page).click();
    await expect(toggle(page)).toHaveAttribute("aria-checked", "true");
    await expect(phone.locator("[data-update-mode=paused]")).toContainText("자동으로 업데이트되지 않습니다");
    if (shots) await page.screenshot({ path: join(shots, "desktop-pause.png") });
    await phone.reload();
    await expect(phone.locator("[data-update-mode=paused]")).toBeVisible();
    const refused = await phone.request.post(base + "/api/sessions", { data, headers: other.headers });
    expect(refused.status()).toBe(503);
    expect(refused.headers()["ez-error"]).toBe("update-draining");
    if (shots) await phone.screenshot({ path: join(shots, "mobile-pause.png") });
    await phone.getByRole("button", { name: "업데이트 설정" }).click();
    await expect(toggle(phone)).toBeInViewport();
    await expect(toggle(phone)).toHaveAttribute("aria-checked", "true");
    if (shots) await phone.screenshot({ path: join(shots, "mobile-resume.png") });
    await phone.getByRole("button", { name: "교체 준비 상태 확인" }).click();
    await expect(phone.getByRole("button", { name: "교체 준비 상태 확인" })).toBeEnabled({ timeout: 30_000 });
    await toggle(phone).click();
    await expect(toggle(page)).toHaveAttribute("aria-checked", "false");
    await expect(phone.locator("[data-update-mode]")).toHaveCount(0);
    const created = await other.post("/api/sessions", data);
    const result = await (await phone.request.get(base + "/api/sessions/" + encodeURIComponent(created.key))).json();
    expect(result.session.project).toBe(project.id);
  } finally {
    await post("/api/system/updates/drain", { enabled: false });
    await phone.close();
  }
});
