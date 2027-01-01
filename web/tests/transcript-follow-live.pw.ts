import { expect, test, type Locator, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { importNativeSession } from "./native-children";
import { openPrivateBrowser } from "./private-browser";

// The transcript keeps its last line in view when the scroller itself changes
// size: what the page learns after the history can take room around it (the Git
// summary of a workspace with uncommitted changes), and the composer grows
// with a multi-line draft. A reader who scrolled up keeps their place, and a
// card the reader expands at the bottom stays where they clicked it.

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

const LAST_LINE = "전체 테스트 40개가 모두 통과했습니다.";

function conversation(dir: string) {
  const id = Date.now().toString(36);
  const created = Date.now() - 600_000;
  const tool = (name: string, input: object, title: string, output: string, at: number) => ({
    type: "tool", id: `prt_follow_${id}_${name}`, name,
    state: { status: "completed", input, title, time: { start: at, end: at + 100 }, content: [{ type: "text", text: output }] },
    time: { created: at, ran: at, completed: at + 100 },
  });
  return [
    { id: `msg_follow_${id}_1`, type: "user", time: { created }, text: Array.from({ length: 60 }, (_, i) => `하단 고정 확인 ${i + 1}번째 줄`).join("\n") },
    {
      id: `msg_follow_${id}_2`, type: "assistant", agent: "build", finish: "stop", model: { id: "demo", providerID: "demo" },
      time: { created: created + 1000, completed: created + 20000 },
      content: [
        tool("read", { filePath: dir + "/README.md" }, "README.md", "# 하단 고정", created + 2000),
        tool("grep", { pattern: "하단", path: dir }, "하단", "README.md:1", created + 3000),
        tool("edit", { filePath: dir + "/README.md" }, "README.md", "Edit applied successfully.", created + 3500),
        tool("bash", { command: "go test -v ./...", description: "테스트 실행" }, "테스트 실행",
          Array.from({ length: 40 }, (_, i) => `=== RUN   TestRetry${i}\n--- PASS: TestRetry${i} (0.01s)`).join("\n"), created + 4000),
        { type: "text", text: LAST_LINE },
      ],
    },
  ];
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

test("Git 요약이 늦게 오고 입력창이 여러 줄로 커져도 대화가 마지막 줄을 보여 주고, 위로 올린 위치와 펼친 카드의 위치는 유지한다", async ({ page }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  test.setTimeout(180000);

  await page.setViewportSize(DESKTOP);
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/follow-"));
  dirtyRepository(dir);
  const project: Project = await post("/api/projects", { directory: dir, trust: true });
  const state: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
  const provider = [...state.providers].sort((a, b) => a.version.localeCompare(b.version))[0];
  const template = await post("/api/sessions", {
    project: project.id, workspace: project.workspaces[0].id, provider: provider.id, agent: "build", model: "demo/demo", title: "하단 고정 템플릿",
  });
  // A prompt long enough to overflow the transcript on both viewports and an
  // answer whose steps are folded into one line.
  const key = await importNativeSession(root, template.key, "하단 고정 검증", dir, conversation(dir));
  await expect.poll(async () => ((await (await page.request.get(base + "/api/state")).json()) as StateSnapshot).sessions.some((s) => s.key === key), { timeout: 30000 }).toBe(true);
  let pane = await openSession(page, key);
  await expect(pane.locator("[data-change-chip]")).toBeVisible();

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
    await expect(pane.locator("article .prose-ez").last()).toContainText(LAST_LINE);
    // What the summary adds to the screen: a chip in the title line, on a phone a number at the bottom.
    await expect(viewport === DESKTOP
      ? pane.locator("[data-change-chip]")
      : page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: /^변경 커밋하지 않은 파일/ })).toBeVisible();
    expect(await history.evaluate((el) => el.scrollHeight - el.clientHeight), `${tag}: the transcript overflows`).toBeGreaterThan(200);
    await expect.poll(() => gapOf(history), { message: `${tag}: last line visible once the Git summary is there`, timeout: 3000 }).toBeLessThanOrEqual(1);

    // A multi-line draft grows the composer; the pinned transcript follows.
    await box.fill(Array.from({ length: 6 }, (_, i) => `초안 ${i + 1}`).join("\n"));
    await expect.poll(() => gapOf(history), { message: `${tag}: last line visible above a grown composer`, timeout: 3000 }).toBeLessThanOrEqual(1);
    await box.fill("");

    // Expanding the steps of the last answer keeps the header where it was
    // clicked; the reader is no longer pinned and can go back to the bottom.
    await expect.poll(() => gapOf(history), { timeout: 3000 }).toBeLessThanOrEqual(1);
    const card = pane.locator("article").last().locator("[data-tool-cluster]").getByRole("button").first();
    await expect(card).toBeVisible();
    const cardTop = () => card.evaluate((el) => el.getBoundingClientRect().top);
    const before = await cardTop();
    await card.click();
    await expect(pane.locator("article").last().getByText("go test -v ./...").first()).toBeVisible();
    await page.waitForTimeout(500);
    expect(Math.abs((await cardTop()) - before), `${tag}: expanded header stays where it was clicked`).toBeLessThanOrEqual(1);
    expect(await gapOf(history)).toBeGreaterThan(1);
    await expect(pane.getByRole("button", { name: "맨 아래로 이동" })).toBeVisible();
    // Collapsing it with the keyboard brings the last line back, pinned again.
    await card.focus();
    await page.keyboard.press("Enter");
    await expect.poll(() => gapOf(history), { message: `${tag}: no gap after collapsing`, timeout: 3000 }).toBeLessThanOrEqual(1);
    await expect(pane.getByRole("button", { name: "맨 아래로 이동" })).toBeHidden();
    const focusedTop = await cardTop();
    await page.keyboard.press("Enter");
    const jump = pane.getByRole("button", { name: "맨 아래로 이동" });
    await expect(jump).toBeVisible();
    await expect.poll(() => gapOf(history)).toBeGreaterThan(1);
    expect(Math.abs((await cardTop()) - focusedTop), `${tag}: keyboard expansion keeps the header in place`).toBeLessThanOrEqual(1);
    await jump.click();
    await expect.poll(() => gapOf(history)).toBeLessThanOrEqual(1);
    await card.click();
    await expect.poll(() => gapOf(history)).toBeLessThanOrEqual(1);
    await box.fill(Array.from({ length: 6 }, (_, i) => `접은 뒤 초안 ${i + 1}`).join("\n"));
    await expect.poll(() => gapOf(history), { message: `${tag}: pinned again after collapsing`, timeout: 3000 }).toBeLessThanOrEqual(1);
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
