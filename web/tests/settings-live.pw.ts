import { expect, test, type Page } from "@playwright/test";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { settings, showPart } from "./settings-page";

test("두 브라우저에서 바꾼 서로 다른 설정은 합쳐지고, 같은 설정은 검토할 때까지 쓰던 값을 지킨다", async ({ page, browser }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120_000);
  const { base, post, root } = await openPrivateBrowser(page);
  const project = await post("/api/projects", { directory: mkdtempSync(join(root, "test-workspaces/settings-")), trust: false });
  const other = await browser.newPage();
  const saved = async () => {
    const state = await (await page.request.get(base + "/api/state")).json();
    return state.projects.find((item: { id: string }) => item.id === project.id);
  };
  /** The Project's settings, from its card among all Projects: the field of its name. */
  const open = async (view: Page) => {
    await view.setViewportSize({ width: 1440, height: 900 });
    await view.locator("div").filter({ has: view.getByText(project.name, { exact: true }) })
      .filter({ has: view.getByRole("button", { name: "세션" }) }).last().getByTitle("프로젝트 설정").click();
    const name = settings(view).getByRole("textbox", { name: "이름", exact: true });
    await expect(name).toHaveValue(project.name);
    return name;
  };
  try {
    await openPrivateBrowser(other);
    const mine = await open(page);
    const theirs = await open(other);

    // Different settings: each is kept at once, and shows in the other window without a reload.
    const next = "개발 도구 " + project.name;
    await settings(other).getByRole("switch", { name: "즐겨찾기" }).click();
    await expect(settings(page).getByRole("switch", { name: "즐겨찾기" })).toBeChecked();
    await mine.fill(next);
    await mine.press("Enter");
    await expect(theirs).toHaveValue(next);
    expect(await saved()).toMatchObject({ name: next, favorite: true });

    // The same one: what is being typed stays, beside what was kept meanwhile.
    await theirs.fill("편집 중인 이름");
    await mine.fill("다른 창에서 저장한 이름");
    await mine.press("Enter");
    const conflict = settings(other).getByRole("alert").filter({ hasText: "같은 설정" });
    await expect(conflict).toContainText("다른 창에서 저장한 이름");
    await expect(theirs).toHaveValue("편집 중인 이름");
    const shots = process.env.EZ_PHASE3_SHOTS;
    if (shots) {
      await other.screenshot({ path: join(shots, "desktop-conflict.png") });
      await other.setViewportSize({ width: 390, height: 844 });
      await showPart(other, "기본");
      await expect(conflict).toBeVisible();
      await expect(theirs).toHaveValue("편집 중인 이름");
      await other.screenshot({ path: join(shots, "mobile-conflict.png") });
      await other.setViewportSize({ width: 1440, height: 900 });
    }
    // Until the user has chosen, nothing that is typed or left here goes over it.
    await theirs.press("Enter");
    await theirs.blur();
    await expect(conflict).toBeVisible();
    expect(await saved()).toMatchObject({ name: "다른 창에서 저장한 이름", favorite: true });
    await conflict.getByRole("button", { name: "내 수정값으로 계속" }).click();
    await expect(conflict).toHaveCount(0);
    await expect(mine).toHaveValue("편집 중인 이름");
    expect(await saved()).toMatchObject({ name: "편집 중인 이름", favorite: true });
  } finally {
    await other.close();
  }
});
