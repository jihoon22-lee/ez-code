import { expect, test, type Locator, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { openPrivateBrowser } from "./private-browser";

// The transcript keeps its last line in view when the scroller itself changes
// size: the change-set bar of a workspace with uncommitted changes arrives
// after the history and takes room above the composer, and the composer grows
// with a multi-line draft. A reader who scrolled up keeps their place.

const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };

const gapOf = (history: Locator) => history.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
const topOf = (history: Locator) => history.evaluate((el) => el.scrollTop);

async function openSession(page: Page, key: string) {
  await page.keyboard.press("Control+k");
  await page.locator("[cmdk-input]").fill(key);
  await page.locator("[cmdk-item]").first().click();
  const pane = page.locator(`[data-session-key="${key}"]`);
  await expect(pane).toBeVisible();
  return pane;
}

function dirtyRepository(dir: string) {
  const git = (...args: string[]) =>
    execFileSync("git", ["-c", "user.name=ez-code test", "-c", "user.email=test@ez-code.invalid", "-c", "commit.gpgSign=false", ...args], { cwd: dir });
  writeFileSync(join(dir, "README.md"), "# 하단 고정\n");
  git("init", "-q");
  git("add", "README.md");
  git("commit", "-qm", "init");
  writeFileSync(join(dir, "README.md"), "# 하단 고정\n\n변경\n");
  writeFileSync(join(dir, "notes.txt"), "새 파일\n");
}

test("변경 사항 막대와 여러 줄 입력이 공간을 차지해도 대화가 마지막 줄을 보여 주고, 위로 올린 위치는 유지한다", async ({ page }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  test.setTimeout(180000);

  await page.setViewportSize(DESKTOP);
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/follow-"));
  dirtyRepository(dir);
  const project: Project = await post("/api/projects", { directory: dir });
  const state: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
  const provider = [...state.providers].sort((a, b) => a.version.localeCompare(b.version))[0];
  const { key } = await post("/api/sessions", {
    project: project.id, workspace: project.workspaces[0].id, provider: provider.id, agent: "build", model: "demo/demo", title: "하단 고정 검증",
  });

  // One prompt long enough to overflow the transcript on both viewports.
  let pane = await openSession(page, key);
  await expect(pane.getByRole("button", { name: /개 파일 변경됨/ })).toBeVisible();
  const composer = pane.locator("textarea");
  await composer.fill(Array.from({ length: 60 }, (_, i) => `하단 고정 확인 ${i + 1}번째 줄`).join("\n"));
  await composer.press("Enter");
  await expect(pane.locator("article .prose-ez").last()).toContainText("로컬 모델 응답을 완료했습니다.", { timeout: 60000 });
  await expect(pane.locator("[data-conversation-history]")).toHaveAttribute("data-live", "idle", { timeout: 30000 });

  // The Git summary answers after the history has been pinned, as on a busy disk.
  await page.route("**/api/workspaces/*/git", async (route) => {
    await new Promise((r) => setTimeout(r, 800));
    await route.continue().catch(() => undefined);
  });

  for (const viewport of [DESKTOP, MOBILE]) {
    const tag = viewport === DESKTOP ? "desktop" : "mobile";
    await page.setViewportSize(viewport);
    await page.reload();
    pane = await openSession(page, key);
    const history = pane.locator("[data-conversation-history]");
    const box = pane.locator("textarea");
    await expect(pane.locator("article .prose-ez").last()).toContainText("로컬 모델 응답을 완료했습니다.");
    await expect(pane.getByRole("button", { name: /개 파일 변경됨/ })).toBeVisible();
    expect(await history.evaluate((el) => el.scrollHeight - el.clientHeight), `${tag}: the transcript overflows`).toBeGreaterThan(200);
    await expect.poll(() => gapOf(history), { message: `${tag}: last line visible above the change-set bar`, timeout: 3000 }).toBeLessThanOrEqual(1);

    // A multi-line draft grows the composer; the pinned transcript follows.
    await box.fill(Array.from({ length: 6 }, (_, i) => `초안 ${i + 1}`).join("\n"));
    await expect.poll(() => gapOf(history), { message: `${tag}: last line visible above a grown composer`, timeout: 3000 }).toBeLessThanOrEqual(1);
    await box.fill("");

    // A reader who scrolled up keeps their place while the composer grows.
    await history.hover();
    await page.mouse.wheel(0, -500);
    await expect(pane.getByRole("button", { name: "맨 아래로 이동" })).toBeVisible();
    await expect.poll(() => gapOf(history)).toBeGreaterThan(100);
    const top = await topOf(history);
    await box.fill(Array.from({ length: 6 }, (_, i) => `위로 올린 뒤 초안 ${i + 1}`).join("\n"));
    await page.waitForTimeout(500);
    expect(await topOf(history), `${tag}: scrolled-up position unchanged`).toBe(top);
    await box.fill("");
  }
  await page.unroute("**/api/workspaces/*/git");
});
