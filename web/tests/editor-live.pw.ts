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
  const a = await holdResponse(fileURL + "?view=edit&path=a.txt");
  await panel.getByRole("button", { name: "a.txt", exact: true }).click();
  await a.ready;
  await panel.getByRole("button", { name: "b.txt", exact: true }).click();
  const editor = panel.locator(".cm-content");
  await expect(editor).toHaveText("original B");
  const late = page.waitForResponse(fileURL + "?view=edit&path=a.txt");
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

test("다른 브라우저의 저장을 비활성 탭이 확인하고 로컬 수정과 비교한다", async ({ page, browser }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120_000);
  const { base, root, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/editor-tabs-"));
  writeFileSync(join(dir, "guide.txt"), "처음 저장한 안내");
  writeFileSync(join(dir, "other.txt"), "진행 중인 작업");
  const project = await post("/api/projects", { directory: dir, trust: true });
  const title = "안내 문구 점검 " + project.id;
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: providers[0].id, model: "demo/demo", agent: "build", title });
  const other = await browser.newPage();
  const shots = process.env.EZ_PHASE3_SHOTS;
  try {
    await openPrivateBrowser(other);
    const open = async (view: typeof page) => {
      await view.setViewportSize({ width: 1440, height: 900 });
      await view.getByText(title, { exact: true }).first().click();
      const panel = view.locator("#right-sidebar");
      if (!(await panel.isVisible())) await view.getByRole("button", { name: "우측 도구", exact: true }).click();
      await panel.getByRole("tab", { name: "파일", exact: true }).click();
      await panel.getByRole("button", { name: "guide.txt", exact: true }).click();
      await expect(panel.locator(".cm-content")).toHaveText("처음 저장한 안내");
      return panel;
    };
    const a = await open(page);
    const b = await open(other);
    const saveOther = async (value: string, name: string) => {
      await b.locator(".cm-content").fill(value);
      await b.getByRole("button", { name: "저장*" }).click();
      await expect.poll(() => readFileSync(join(dir, "guide.txt"), "utf8")).toBe(value);
      writeFileSync(join(dir, name), "트리 변경");
      await expect(a.getByRole("button", { name, exact: true })).toBeVisible();
    };
    await a.getByRole("button", { name: "other.txt", exact: true }).click();
    await saveOther("다른 브라우저에서 수정한 첫 번째 안내", "update.txt");
    await a.getByRole("tab", { name: "guide.txt" }).click();
    await expect(a.locator(".cm-content")).toHaveText("다른 브라우저에서 수정한 첫 번째 안내");
    await a.locator(".cm-content").fill("이 탭에서 작성 중인 안내");
    await a.getByRole("button", { name: "other.txt", exact: true }).click();
    await saveOther("다른 브라우저에서 저장한 최종 안내", "latest.txt");
    await a.getByRole("button", { name: "guide.txt 삭제" }).click();
    const warning = page.getByRole("dialog", { name: "파일 / 폴더 삭제" });
    await expect(warning).toContainText("저장하지 않은 변경도");
    if (shots) await page.screenshot({ path: join(shots, "desktop-delete-inactive.png") });
    await warning.getByRole("button", { name: "취소" }).click();
    await a.getByRole("tab", { name: "guide.txt" }).click();
    await expect(a.locator(".cm-content")).toHaveText("이 탭에서 작성 중인 안내");
    await a.getByRole("button", { name: "디스크 내용 비교" }).click();
    const dialog = page.getByRole("dialog", { name: /파일 비교/ });
    await expect(dialog).toContainText("이 탭에서 작성 중인 안내");
    await expect(dialog).toContainText("다른 브라우저에서 저장한 최종 안내");
    if (shots) {
      await page.screenshot({ path: join(shots, "desktop-compare.png") });
      await page.keyboard.press("Escape");
      await page.setViewportSize({ width: 390, height: 844 });
      await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경" }).click();
      await page.getByRole("tab", { name: "파일", exact: true }).click();
      await page.getByRole("button", { name: "디스크 내용 비교" }).click();
      await expect(dialog).toContainText("이 탭에서 작성 중인 안내");
      await page.screenshot({ path: join(shots, "mobile-compare.png") });
    }
    expect(readFileSync(join(dir, "guide.txt"), "utf8")).toBe("다른 브라우저에서 저장한 최종 안내");
  } finally {
    await other.close();
  }
});
