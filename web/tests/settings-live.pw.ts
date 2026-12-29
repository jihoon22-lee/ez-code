import { expect, test, type Page } from "@playwright/test";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

test("두 브라우저에서 독립적인 설정은 합치고 같은 설정의 수정본은 검토 때까지 보존한다", async ({ page, browser }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120_000);
  const { base, post, root } = await openPrivateBrowser(page);
  const project = await post("/api/projects", { directory: mkdtempSync(join(root, "test-workspaces/settings-")), trust: false });
  const other = await browser.newPage();
  const saved = async () => {
    const state = await (await page.request.get(base + "/api/state")).json();
    return state.projects.find((item: { id: string }) => item.id === project.id);
  };
  const open = async (view: Page, name: string) => {
    await view.setViewportSize({ width: 1440, height: 900 });
    await view.locator("div").filter({ has: view.getByText(name, { exact: true }) })
      .filter({ has: view.getByRole("button", { name: "세션" }) }).last().getByTitle("프로젝트 설정").click();
    const dialog = view.getByRole("dialog", { name: /프로젝트 설정/ });
    const field = dialog.getByLabel("표시 이름");
    await expect(field).toHaveValue(name);
    return { dialog, field, save: dialog.getByRole("button", { name: "설정 저장", exact: true }) };
  };
  try {
    await openPrivateBrowser(other);
    const a = await open(page, project.name);
    const b = await open(other, project.name);
    const next = "개발 도구 " + project.name;
    await b.dialog.getByRole("button", { name: "즐겨찾기" }).click();
    await a.field.fill(next);
    await a.save.click();
    await expect(b.field).toHaveValue(next);
    await b.save.click();
    await expect.poll(saved).toMatchObject({ name: next, favorite: true });
    const first = await open(page, next);
    const second = await open(other, next);
    await first.field.fill("다른 창에서 저장한 이름");
    await second.field.fill("편집 중인 이름");
    await first.save.click();
    await expect(second.dialog.getByRole("alert").filter({ hasText: "같은 설정" })).toContainText("다른 창에서 저장한 이름");
    await expect(second.field).toHaveValue("편집 중인 이름");
    await expect(second.save).toBeDisabled();
    const shots = process.env.EZ_PHASE3_SHOTS;
    if (shots) {
      await other.getByText("프로젝트 설정을 저장했습니다", { exact: true }).waitFor({ state: "hidden" });
      await other.screenshot({ path: join(shots, "desktop-conflict.png") });
      await other.setViewportSize({ width: 390, height: 844 });
      await expect(second.save).toBeDisabled();
      await other.screenshot({ path: join(shots, "mobile-conflict.png") });
    }
    await second.dialog.getByRole("button", { name: "내 수정값으로 계속" }).click();
    expect(await saved()).toMatchObject({ name: "다른 창에서 저장한 이름", favorite: true });
    await second.save.click();
    await expect.poll(saved).toMatchObject({ name: "편집 중인 이름", favorite: true });
  } finally {
    await other.close();
  }
});
