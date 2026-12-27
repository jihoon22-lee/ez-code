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
  const project = await post("/api/projects", { directory: dir, trust: true });
  const title = "편집기 검토 " + project.id;
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: providers[0].id, model: "demo/demo", agent: "build", title });
  await page.getByText(title, { exact: true }).first().click();
  const panel = page.locator("#right-sidebar");
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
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
  await expect(panel.getByRole("tab", { name: "b.txt" })).toHaveAttribute("aria-selected", "true");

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

test("저장하지 않은 편집은 작업 경로·세션 전환 뒤에도 남고 떠나기 전에 경고한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  const shots = process.env.EZ_PHASE3_SHOTS;
  if (shots) mkdirSync(shots, { recursive: true });
  const { root, base, post } = await openPrivateBrowser(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  const sessions: { title: string; dir: string; workspace: string }[] = [];
  for (const name of ["first", "second"]) {
    const dir = mkdtempSync(join(root, `test-workspaces/unsaved-${name}-`));
    writeFileSync(join(dir, `${name}.txt`), `original ${name}`);
    writeFileSync(join(dir, `${name}-other.txt`), "other");
    const project = await post("/api/projects", { directory: dir, trust: true });
    const title = `저장 안 됨 검토 ${name} ${project.id}`;
    await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: providers[0].id, model: "demo/demo", agent: "build", title });
    sessions.push({ title, dir, workspace: project.workspaces[0].id });
  }
  const panel = page.locator("#right-sidebar");
  const filesTab = panel.getByRole("tab", { name: "파일", exact: true });
  const editor = panel.locator(".cm-content");
  await page.getByText(sessions[0].title, { exact: true }).first().click();
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  await filesTab.click();
  await panel.getByRole("button", { name: "first.txt", exact: true }).click();
  await expect(editor).toHaveText("original first");
  await editor.fill("unsaved first edit");
  await expect(panel.getByText("저장 안 됨", { exact: true })).toBeVisible();
  await expect(filesTab).toHaveAttribute("title", /^저장 안 됨: first\.txt \(unsaved-first-/);

  // Opening another file keeps the dirty tab intact; closing the dirty tab asks first.
  await panel.getByRole("button", { name: "first-other.txt", exact: true }).click();
  await expect(editor).toHaveText("other");
  await panel.getByRole("button", { name: "first.txt 탭 닫기" }).click();
  const confirm = page.getByRole("dialog", { name: "저장하지 않은 변경 사항" });
  await expect(confirm).toContainText("first.txt");
  if (shots) await page.screenshot({ path: join(shots, "desktop-unsaved-confirm.png") });
  await confirm.getByRole("button", { name: "취소" }).click();
  await panel.getByRole("tab", { name: "first.txt" }).click();
  await expect(editor).toHaveText("unsaved first edit");

  // Focus another session: the panel follows its workspace and unmounts the editor.
  await page.getByText(sessions[1].title, { exact: true }).first().click();
  await expect(panel.getByRole("button", { name: "second.txt", exact: true })).toBeVisible();
  await expect(filesTab).toHaveAttribute("title", /^저장 안 됨: first\.txt \(unsaved-first-/);
  await panel.getByRole("button", { name: "second.txt", exact: true }).click();
  await expect(editor).toHaveText("original second");
  if (shots) await page.screenshot({ path: join(shots, "desktop-unsaved-other-workspace.png") });

  // Back: the buffer is restored with its baseline and saves normally.
  await page.getByText(sessions[0].title, { exact: true }).first().click();
  await expect(editor).toHaveText("unsaved first edit");
  await expect(panel.getByText("저장 안 됨", { exact: true })).toBeVisible();
  if (shots) await page.screenshot({ path: join(shots, "desktop-unsaved-restored.png") });
  await panel.getByRole("button", { name: "저장*" }).click();
  await expect.poll(() => readFileSync(join(sessions[0].dir, "first.txt"), "utf8")).toBe("unsaved first edit");
  await expect(filesTab).not.toHaveAttribute("title", /저장 안 됨/);

  // An external change while the panel was away still conflicts on save.
  await editor.fill("second unsaved edit");
  await page.getByText(sessions[1].title, { exact: true }).first().click();
  await expect(editor).toHaveText("original second");
  writeFileSync(join(sessions[0].dir, "first.txt"), "changed elsewhere");
  await page.getByText(sessions[0].title, { exact: true }).first().click();
  await expect(editor).toHaveText("second unsaved edit");
  await panel.getByRole("button", { name: "저장*" }).click();
  await expect(page.getByText("파일 저장 실패", { exact: true }).first()).toBeVisible();
  expect(readFileSync(join(sessions[0].dir, "first.txt"), "utf8")).toBe("changed elsewhere");

  if (shots) {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경" }).click();
    const sheet = page.getByRole("tab", { name: "파일", exact: true });
    await sheet.click();
    await expect(page.getByText("저장 안 됨", { exact: true })).toBeVisible();
    await page.screenshot({ path: join(shots, "mobile-unsaved.png") });
    await page.getByRole("button", { name: "우측 도구 닫기" }).click();
    await page.setViewportSize({ width: 1440, height: 900 });
  }

  // Leaving the page while unsaved asks the browser to confirm.
  const dialog = new Promise<string>((done) => page.once("dialog", (d) => { done(d.type()); void d.dismiss(); }));
  await page.close({ runBeforeUnload: true });
  expect(await dialog).toBe("beforeunload");
});

test("편집기가 TypeScript 파일을 문법에 따라 칠한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/highlight-"));
  writeFileSync(join(dir, "answer.ts"), "export const answer: number = 42; // the answer\n");
  await page.setViewportSize({ width: 1440, height: 900 });
  const project = await post("/api/projects", { directory: dir, trust: true });
  const title = "문법 강조 검토 " + project.id;
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: providers[0].id, model: "demo/demo", agent: "build", title });
  await page.getByText(title, { exact: true }).first().click();
  const panel = page.locator("#right-sidebar");
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  await panel.getByRole("tab", { name: "파일", exact: true }).click();
  await panel.getByRole("button", { name: "answer.ts", exact: true }).click();
  const editor = panel.locator(".cm-content");
  await expect(editor).toHaveText("export const answer: number = 42; // the answer");
  // The grammar is a chunk of its own, loaded when the file opens; a chunk
  // that fails to load leaves the text plain.
  await expect(editor.locator(".tok-keyword").first()).toHaveText("export");
  await expect(editor.locator(".tok-number")).toHaveText("42");
  await expect(editor.locator(".tok-comment")).toHaveText("// the answer");
});
