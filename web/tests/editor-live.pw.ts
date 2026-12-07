import { expect, test } from "@playwright/test";
import { openPrivateBrowser } from "./private-browser";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

test("늦은 파일 응답과 저장 응답이 현재 편집 내용을 덮어쓰지 않는다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/editor-"));
  writeFileSync(join(dir, "a.txt"), "original A");
  writeFileSync(join(dir, "b.txt"), "original B");
  const deep = join(dir, "src", "deep");
  mkdirSync(deep, { recursive: true });
  writeFileSync(join(deep, "watched.txt"), "initial deep file");
  await page.setViewportSize({ width: 1440, height: 900 });
  const project = await post("/api/projects", { directory: dir });
  const title = "편집기 검토 " + project.id;
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: providers[0].id, model: "demo/demo", agent: "build", title });
  await page.getByText(title, { exact: true }).first().click();
  const panel = page.locator("#right-sidebar");
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 컨텍스트 사이드바 전환" }).click();
  await panel.getByRole("tab", { name: "파일", exact: true }).click();

  // Fetch the real response first so only delivery order is controlled.
  const holdResponse = async (url: string) => {
    let release!: () => void;
    let received!: () => void;
    const gate = new Promise<void>((done) => { release = done; });
    const ready = new Promise<void>((done) => { received = done; });
    await page.route(url, async (route) => {
      const response = await route.fetch();
      received();
      await gate;
      await route.fulfill({ response });
    }, { times: 1 });
    return { ready, release };
  };
  const fileURL = base + "/api/workspaces/" + project.workspaces[0].id + "/file";
  const a = await holdResponse(fileURL + "?path=a.txt");
  await panel.getByRole("button", { name: "a.txt", exact: true }).click();
  await a.ready;
  await panel.getByRole("button", { name: "b.txt", exact: true }).click();
  const editor = panel.locator(".cm-content");
  await expect(editor).toHaveText("original B");
  const late = page.waitForResponse(fileURL + "?path=a.txt");
  a.release();
  await (await late).finished();
  await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))));
  await expect.soft(editor).toHaveText("original B");
  await expect(panel.getByLabel("최근 파일 전환")).toHaveValue("b.txt");

  const save = await holdResponse(fileURL);
  await editor.fill("first save");
  await panel.getByRole("button", { name: "저장*" }).click();
  await save.ready;
  await editor.fill("typed while saving");
  const saved = page.waitForResponse(fileURL);
  save.release();
  await (await saved).finished();
  await expect.soft.poll(() => readFileSync(join(dir, "b.txt"), "utf8")).toBe("first save");
  expect.soft(readFileSync(join(dir, "a.txt"), "utf8")).toBe("original A");
  await expect(editor).toHaveText("typed while saving");
  await panel.getByRole("button", { name: "저장*" }).click();
  await expect.poll(() => readFileSync(join(dir, "b.txt"), "utf8")).toBe("typed while saving");

  for (const name of ["src", "deep", "watched.txt"]) await panel.getByRole("button", { name, exact: true }).click();
  await expect(editor).toHaveText("initial deep file");
  writeFileSync(join(deep, "watched.txt"), "external update");
  await expect(editor).toHaveText("external update");
  await editor.fill("unsaved local edit");
  writeFileSync(join(deep, "watched.txt"), "external conflict");
  writeFileSync(join(deep, "new.txt"), "new");
  await expect(panel.getByRole("button", { name: "new.txt", exact: true })).toBeVisible();
  await expect(editor).toHaveText("unsaved local edit");
  await panel.getByRole("button", { name: "저장*" }).click();
  await expect(page.getByText("파일 저장 실패", { exact: true })).toBeVisible();
  expect(readFileSync(join(deep, "watched.txt"), "utf8")).toBe("external conflict");
});
