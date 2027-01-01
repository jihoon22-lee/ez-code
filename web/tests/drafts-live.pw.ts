import { expect, test } from "@playwright/test";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

test("첨부를 선택한 창은 유지하고 새 브라우저와 새로고침 후에는 전송 전 누락을 표시한다", async ({ page, browser }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120_000);
  const { base, root, post } = await openPrivateBrowser(page);
  const project = await post("/api/projects", { directory: mkdtempSync(join(root, "test-workspaces/draft-")), trust: true });
  const title = "첨부 문서 검토 " + project.id;
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  const session = await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id,
    provider: providers[0].id, model: "demo/demo", agent: "build", title });
  const shared = async () => {
    const data = await (await page.request.get(base + "/api/shared?session=" + encodeURIComponent(session.key))).json();
    return data.drafts.find((item: { session: string }) => item.session === session.key);
  };
  const draft = "첨부한 파일의 내용을 비교해 주세요.";
  const shots = process.env.EZ_PHASE3_SHOTS;
  const edit = page.locator("textarea[placeholder^='메시지 입력']").first();
  await page.getByText(title, { exact: true }).first().click();
  await edit.fill(draft);
  await page.locator('input[type="file"][multiple]').first().setInputFiles({
    name: "private-review.txt", mimeType: "text/plain", buffer: Buffer.from("private attachment"),
  });
  const chip = page.getByRole("button", { name: "private-review.txt 첨부 삭제" });
  await expect(chip).toBeVisible();
  await expect.poll(shared, { timeout: 30_000 }).toMatchObject({ text: draft, hasReferences: true });
  expect(Object.keys(await shared()).sort()).toEqual(["hasReferences", "revision", "session", "text"]);
  const stored = await page.evaluate(() => ["ez-code-drafts-v1", "ez-code-draft-references-v1"].map((k) => localStorage.getItem(k)).join(""));
  expect(stored).not.toContain("private-review");
  expect(stored).not.toContain("private attachment");
  const other = await browser.newPage();
  let sends = 0;
  try {
    await openPrivateBrowser(other);
    await other.getByText(title, { exact: true }).first().click();
    await other.setViewportSize({ width: 390, height: 844 });
    const phoneEdit = other.locator("textarea[placeholder^='메시지 입력']").first();
    const send = other.getByRole("button", { name: "메시지 보내기" });
    await expect(phoneEdit).toHaveValue(draft);
    await expect(other.getByRole("button", { name: "누락된 항목 제외" })).toBeVisible();
    await expect(send).toBeDisabled();
    other.on("request", (req) => {
      if (req.method() === "POST" && /\/(prompt|queue)$/.test(req.url())) sends++;
    });
    await phoneEdit.press("Enter");
    await expect(phoneEdit).toHaveValue(draft);
    if (shots) await other.screenshot({ path: join(shots, "mobile-missing.png") });
    await expect(chip).toBeVisible();
    await expect(page.getByRole("button", { name: "메시지 보내기" })).toBeEnabled();
    await page.reload();
    await expect(edit).toHaveValue(draft);
    await expect(chip).toHaveCount(0);
    const exclude = page.getByRole("button", { name: "누락된 항목 제외" });
    await expect(exclude).toBeVisible();
    await expect(page.getByRole("button", { name: "메시지 보내기" })).toBeDisabled();
    if (shots) await page.screenshot({ path: join(shots, "desktop-missing.png") });
    await exclude.click();
    await expect(page.getByRole("button", { name: "메시지 보내기" })).toBeEnabled();
    await expect.poll(async () => Boolean((await shared())?.hasReferences)).toBe(false);
    await expect(send).toBeEnabled();
    expect(sends).toBe(0);
  } finally {
    await other.close();
  }
});
