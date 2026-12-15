import { expect, test, type Page, type Response } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// The browser half of the panels in scripts/surface-test.py: what agents put
// in the panels of a Project and of a Workspace, as the user meets them. In
// each Provider's Project the harness ran one scene per session: build-status
// (a Workspace panel with a button, at revision 2 because a second session
// wrote it again), release (a Project panel with a button), approve (a
// Project form, still waiting) and notes (a Workspace review); scratch was
// written and removed again by agents.
//
// Runs only with EZ_CODE_TEST_SCOPED_SURFACES: per Provider, its Project, its
// Workspace and the session of each scene. The first Provider's Project is
// used at 1440×900, the second's at 390×844. With EZ_SURFACES_SCREENSHOTS set,
// desktop-*.png and mobile-*.png are saved there.

interface Scoped {
  provider: string;
  project: string;
  workspace: string;
  sessions: Record<string, string>;
}

interface Panel {
  id: string;
  slot: string;
  scope: string;
}

const shots = process.env.EZ_SURFACES_SCREENSHOTS;
const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };

/** Every Provider's Project with the scenes' sessions; the first two are the ones driven here. */
function scoped(): Scoped[] {
  const parsed = JSON.parse(process.env.EZ_CODE_TEST_SCOPED_SURFACES ?? "[]") as Scoped[];
  if (parsed.length < 2 || parsed.some((p) => !p.project || !p.workspace || !p.sessions?.["scoped-update"] || !p.sessions["scoped-ask"])) {
    throw new Error("EZ_CODE_TEST_SCOPED_SURFACES must name every Provider's Project and the sessions of their scenes");
  }
  return parsed;
}

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  // Toasts from earlier steps would cover what is being shown.
  const close = page.getByRole("button", { name: "알림 닫기" });
  while ((await close.count()) > 0) await close.first().evaluate((el) => (el as HTMLElement).click());
  await expect(close).toHaveCount(0);
  // A dialog or a sheet fades in: the frame is taken once it has opened.
  await page.evaluate(() =>
    Promise.all(
      document
        .getAnimations()
        .filter((a) => a.effect?.getComputedTiming().iterations !== Infinity)
        .map((a) => a.finished.catch(() => {})),
    ),
  );
  await page.screenshot({ path: join(shots, name) });
}

/** Records every request of the page: none may leave the Gateway's origin (no CDN). */
function watchRequests(page: Page) {
  const urls: string[] = [];
  page.on("request", (request) => void urls.push(request.url()));
  return (base: string) => urls.filter((url) => /^(https?|wss?):/.test(url) && new URL(url).origin !== new URL(base).origin);
}

async function readPanels(page: Page, base: string, project: string): Promise<Record<string, Panel>> {
  const res = await page.request.get(`${base}/api/projects/${encodeURIComponent(project)}/surfaces`);
  expect(res.ok()).toBeTruthy();
  const { surfaces } = (await res.json()) as { surfaces: Panel[] };
  return Object.fromEntries(surfaces.map((p) => [p.slot, p]));
}

/** The response to the request act makes with method to a path ending in suffix. */
async function respond(page: Page, method: string, suffix: string, act: () => Promise<void>): Promise<Response> {
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.request().method() === method && new URL(r.url()).pathname.endsWith(suffix)),
    act(),
  ]);
  return response;
}

const pathOf = (response: Response) => new URL(response.url()).pathname;

test("a Project's and a Workspace's panels open from the overview and the timeline, and take a press, an answer and a removal", async ({ page }) => {
  test.skip(!process.env.EZ_CODE_TEST_SCOPED_SURFACES, "Run scripts/test-stack surfaces");
  test.setTimeout(180_000);
  const all = scoped();
  const [first] = all;
  const foreign = watchRequests(page);
  await page.setViewportSize(DESKTOP);
  const { base } = await openPrivateBrowser(page);
  const shown = await readPanels(page, base, first.project);
  expect(Object.keys(shown)).toEqual(["release", "approve", "build-status", "notes"]);

  // The overview: what waits for the user in every Project, and each
  // Project's slots and waiting forms.
  const status = page.locator("[data-status-surface]");
  await expect(status).toBeVisible({ timeout: 30_000 });
  await expect(status.locator('[data-status-count="입력 대기"]')).toContainText(String(all.length));
  for (const p of all) {
    await expect(status.locator(`[data-status-row="${p.sessions["scoped-ask"]}"]`)).toBeVisible();
  }
  await expect(page.locator('[data-project-surfaces="4"]')).toHaveCount(all.length);
  await expect(page.locator('[data-project-forms="1"]')).toHaveCount(all.length);
  await shot(page, "desktop-overview.png");

  // The session that wrote the revision shown marks its call; the mark opens
  // the tools' Surface tab.
  await page.getByText(`Panel ${first.provider} update`, { exact: true }).filter({ visible: true }).first().click();
  const pane = page.locator(`[data-session-key="${first.sessions["scoped-update"]}"]`);
  await expect(pane).toBeVisible({ timeout: 30_000 });
  const chip = pane.locator(`[data-surface-chip="${shown["build-status"].id}"]`);
  await expect(chip).toBeVisible({ timeout: 30_000 });
  await expect(chip).toContainText("build-status");
  await expect(chip).toContainText("r2");
  await expect(pane.locator("[data-surface-chip]")).toHaveCount(1);
  await shot(page, "desktop-chip.png");
  await chip.click();
  const tools = page.locator("#right-sidebar");
  await expect(tools.getByRole("tab", { name: "Surface", exact: true })).toHaveAttribute("aria-selected", "true");
  const panel = tools.locator("[data-surfaces-panel]");
  const slots = panel.locator("[data-surface-slot]");
  await expect(slots).toHaveCount(4);
  expect(await slots.evaluateAll((els) => els.map((el) => `${el.getAttribute("data-surface-scope")}:${el.getAttribute("data-surface-slot")}`))).toEqual([
    "project:release",
    "project:approve",
    "workspace:build-status",
    "workspace:notes",
  ]);
  const build = panel.locator('[data-surface-slot="build-status"]');
  await expect(build).toHaveAttribute("data-surface-revision", "2");
  await expect(build.locator("[data-surface-writer]")).toHaveText(`Panel ${first.provider} update`);
  await shot(page, "desktop-panel.png");

  // A press queues the button's prompt for the session that wrote the
  // revision shown (the harness checks that it arrives once).
  const press = await respond(page, "POST", "/action", () => build.locator('[data-surface-action="rerun"]').click());
  expect(pathOf(press)).toBe(`/api/surfaces/${shown["build-status"].id}/action`);
  expect(press.status()).toBe(200);
  expect(await press.json()).toMatchObject({ session: first.sessions["scoped-update"] });

  // The waiting form is answered in the panel, through the surface's own route.
  const approve = panel.locator('[data-surface-slot="approve"]');
  const form = approve.locator('form[data-answer-route="panel"]');
  await form.getByRole("button", { name: "ship", exact: true }).click();
  const answer = await respond(page, "POST", "/answer", () => form.getByRole("button", { name: "보내기", exact: true }).click());
  expect(pathOf(answer)).toBe(`/api/surfaces/${shown.approve.id}/answer`);
  expect(answer.status()).toBe(204);
  await expect(approve.locator("form")).toHaveCount(0);
  await expect(approve).toContainText("완료됨");

  // The user removes a slot, after confirming.
  await panel.getByRole("button", { name: "notes 화면 지우기", exact: true }).click();
  const dialog = page.getByRole("dialog").filter({ hasText: "Surface 지우기" });
  await expect(dialog).toBeVisible();
  const removal = await respond(page, "DELETE", `/api/surfaces/${shown.notes.id}`, () => dialog.getByRole("button", { name: "지우기", exact: true }).click());
  expect(removal.status()).toBe(204);
  await expect(dialog).toHaveCount(0);
  await expect(panel.locator('[data-surface-slot="notes"]')).toHaveCount(0);
  await expect(slots).toHaveCount(3);
  await shot(page, "desktop-after.png");

  // Only the revision shown is tied to its message: the session that wrote
  // revision 1 no longer marks its call.
  await page.getByText(`Panel ${first.provider} ws`, { exact: true }).filter({ visible: true }).first().click();
  const older = page.locator(`[data-session-key="${first.sessions["scoped-ws"]}"]`);
  await expect(older.getByText("native surface fixture scoped-ws").first()).toBeVisible({ timeout: 30_000 });
  await expect(older.locator("[data-surface-chip]")).toHaveCount(0);

  expect(foreign(base)).toEqual([]);
});

test("on a phone a panel's form is answered in its writer's timeline, and the panels open from the tools", async ({ page }) => {
  test.skip(!process.env.EZ_CODE_TEST_SCOPED_SURFACES, "Run scripts/test-stack surfaces");
  test.setTimeout(180_000);
  const [, second] = scoped();
  const asking = second.sessions["scoped-ask"];
  const foreign = watchRequests(page);
  await page.setViewportSize(MOBILE);
  const { base } = await openPrivateBrowser(page);
  const shown = await readPanels(page, base, second.project);

  const status = page.locator("[data-status-surface]");
  await expect(status).toBeVisible({ timeout: 30_000 });
  const row = status.locator(`[data-status-row="${asking}"]`);
  await expect(row).toBeVisible();
  await shot(page, "mobile-overview.png");

  // The status row opens the session whose form waits. Its timeline shows
  // the form with where else it is: the Project's panel, slot approve.
  await row.click();
  const pane = page.locator(`[data-session-key="${asking}"]`);
  await expect(pane).toBeVisible({ timeout: 30_000 });
  const form = pane.locator('form[data-answer-route="session"]');
  await expect(form).toBeVisible({ timeout: 30_000 });
  await expect(pane.locator('[data-surface-scope="project"]')).toContainText("approve");
  await shot(page, "mobile-form.png");
  await form.getByRole("button", { name: "hold", exact: true }).click();
  const answer = await respond(page, "POST", "/answer", () => form.getByRole("button", { name: "보내기", exact: true }).click());
  expect(pathOf(answer)).toBe(`/api/sessions/${asking}/surfaces/${shown.approve.id}/answer`);
  expect(answer.status()).toBe(204);
  await expect(form).toHaveCount(0);
  // Answered, the form is a mark at its call that opens the panel.
  await expect(pane.locator(`[data-surface-chip="${shown.approve.id}"]`)).toBeVisible({ timeout: 30_000 });

  // The tools on a phone: a sheet over the conversation, with a Surface tab.
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경" }).click();
  const sheet = page.locator("div.fixed.inset-0").filter({ has: page.getByRole("button", { name: "우측 도구 닫기" }) });
  await expect(sheet).toBeVisible();
  await sheet.getByRole("tab", { name: "Surface", exact: true }).click();
  const panel = sheet.locator("[data-surfaces-panel]");
  await expect(panel.locator("[data-surface-slot]")).toHaveCount(4);
  await expect(panel.locator('[data-surface-slot="approve"]')).toContainText("완료됨");
  const build = panel.locator('[data-surface-slot="build-status"]');
  await expect(build.locator("[data-surface-writer]")).toHaveText(`Panel ${second.provider} update`);
  const press = await respond(page, "POST", "/action", () => build.locator('[data-surface-action="rerun"]').click());
  expect(pathOf(press)).toBe(`/api/surfaces/${shown["build-status"].id}/action`);
  expect(press.status()).toBe(200);
  await shot(page, "mobile-panel.png");

  // Closing the tools returns to the conversation.
  await page.getByRole("button", { name: "우측 도구 닫기" }).click();
  await expect(sheet).toBeHidden();
  await expect(pane).toBeVisible();

  expect(foreign(base)).toEqual([]);
});
