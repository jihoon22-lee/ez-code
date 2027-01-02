import { expect, test, type Page } from "@playwright/test";
import { existsSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { showPart } from "./settings-page";
import { searchList } from "./sidebar-page";

// The browser half of scripts/config-trust-test.py: the question about a
// repository's own OpenCode config, as the user meets it. The Providers of
// that harness read project config, so the question is asked; the fixture
// suites start theirs without it and would show nothing here.
//
// Runs only with EZ_CODE_TEST_TRUST=1 on the harness's isolated instance.
// EZ_TRUST_LIVE is {"later", "atOnce", "waiting", "session"}, each {name,
// directory, markers}: repositories whose config touches the marker files
// when OpenCode loads it. `later` and `atOnce` are not registered yet,
// `waiting` was registered by the harness without the answer, and `session`
// (with {key, title}) has a session that was made before its Provider read
// project config; it is answered from that session's screen. With
// EZ_TRUST_SCREENSHOTS set, desktop-*.png and mobile-*.png are saved there.

const enabled = () => process.env.EZ_CODE_TEST_TRUST === "1";
const shots = process.env.EZ_TRUST_SCREENSHOTS;

const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };

interface Repository {
  name: string;
  directory: string;
  markers: string[];
}

type Older = Repository & { key: string; title: string };

function repositories(): { later: Repository; atOnce: Repository; waiting: Repository; session: Older } {
  const parsed = JSON.parse(process.env.EZ_TRUST_LIVE ?? "{}") as Record<string, Partial<Older> | undefined>;
  const { later, atOnce, waiting, session } = parsed;
  for (const repo of [later, atOnce, waiting, session]) {
    if (!repo?.name || !repo.directory || !repo.markers?.length) {
      throw new Error("EZ_TRUST_LIVE must name the harness's repositories and their markers");
    }
  }
  if (!session?.key || !session.title) throw new Error("EZ_TRUST_LIVE must name the older session");
  return { later: later as Repository, atOnce: atOnce as Repository, waiting: waiting as Repository, session: session as Older };
}

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  // A dialog fades in: the frame is taken once what is opening has opened.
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

const ran = (repo: Repository) => repo.markers.filter((path) => existsSync(path));

interface Answers { configTrusted?: boolean; configTrustClaude?: boolean }

async function answersOf(page: Page, base: string, name: string): Promise<Answers | undefined> {
  const state = (await (await page.request.get(base + "/api/state")).json()) as { projects: ({ name: string } & Answers)[] };
  return state.projects.find((p) => p.name === name);
}

const trusted = async (page: Page, base: string, name: string) => (await answersOf(page, base, name))?.configTrusted;

const notice = (page: Page) => page.locator('[data-project-trust="notice"]');
const prompt = (page: Page) => page.getByRole("textbox", { name: "새 세션 첫 프롬프트" });

/** The registration dialog on its folder tab, with the path typed in. */
async function openRegistration(page: Page, directory: string) {
  await page.getByRole("button", { name: "프로젝트 등록" }).filter({ visible: true }).first().click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  const path = dialog.getByLabel("프로젝트 폴더 절대 경로");
  await path.fill(directory);
  await expect(dialog.locator('[data-project-trust="asked"]')).toContainText("신뢰하나요?");
  return { dialog, path };
}

/** The row of a Project's card on the overview: its name and its buttons. */
function overviewCard(page: Page, name: string) {
  return page
    .locator("div")
    .filter({ has: page.getByText(name, { exact: true }) })
    .filter({ has: page.getByRole("button", { name: "세션" }) })
    .last();
}

async function toOverview(page: Page) {
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).filter({ visible: true }).first().click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible({ timeout: 30_000 });
}

test("a repository's own config waits for the user's answer, and the answer is given once", async ({ page }) => {
  test.skip(!enabled(), "Run scripts/config-trust-test.py (./scripts/test-stack trust)");
  test.setTimeout(180_000);
  const { later } = repositories();
  await page.setViewportSize(DESKTOP);
  const { base } = await openPrivateBrowser(page);

  // Registered with Enter, which gives no trust: the Project is there, its config is not read.
  const { dialog, path } = await openRegistration(page, later.directory);
  await shot(page, "desktop-register.png");
  await path.press("Enter");
  await expect(dialog).toHaveCount(0);
  await expect(notice(page)).toBeVisible({ timeout: 30_000 });
  await expect(prompt(page)).toBeDisabled();
  await expect(page.getByRole("button", { name: "세션 시작 및 전송" })).toBeDisabled();
  await expect(page.getByRole("button", { name: "빈 세션 열기" })).toBeDisabled();
  expect(await trusted(page, base, later.name)).toBe(false);
  await shot(page, "desktop-untrusted.png");

  // The screen stayed open on it for a while, and a reload opens it again.
  await page.reload();
  await expect(notice(page)).toBeVisible({ timeout: 30_000 });
  await expect(prompt(page)).toBeDisabled();
  expect(ran(later)).toEqual([]);

  // The answer, from the same screen.
  await notice(page).locator('[data-project-trust="accept"]').click();
  await expect(notice(page)).toHaveCount(0);
  await expect(prompt(page)).toBeEnabled();
  expect(await trusted(page, base, later.name)).toBe(true);
  await shot(page, "desktop-trusted.png");

  // The settings say so, and say how trust ends. The harness registered
  // more Projects than the sidebar draws at once: it is narrowed to this one.
  await searchList(page, later.name);
  await page.getByRole("button", { name: `${later.name} 메뉴`, exact: true }).click();
  await page.getByRole("menu").getByRole("menuitem", { name: "프로젝트 설정" }).click();
  const settings = await showPart(page, "승인과 접근");
  await expect(settings.locator('[data-project-trust="trusted"]')).toBeVisible();
  await expect(settings.locator('[data-project-trust="notice"]')).toHaveCount(0);
  await shot(page, "desktop-settings.png");
});

test("on a phone the answer is given at registration, and an unanswered Project says so", async ({ page }) => {
  test.skip(!enabled(), "Run scripts/config-trust-test.py (./scripts/test-stack trust)");
  test.setTimeout(180_000);
  const { atOnce, waiting } = repositories();
  await page.setViewportSize(MOBILE);
  const { base } = await openPrivateBrowser(page);

  // Answered in the dialog, for both kinds of settings: the new-session screen opens without the notice.
  const { dialog } = await openRegistration(page, atOnce.directory);
  await shot(page, "mobile-register.png");
  await dialog.getByRole("button", { name: "신뢰하고 등록" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(prompt(page)).toBeEnabled({ timeout: 30_000 });
  await expect(notice(page)).toHaveCount(0);
  expect(await answersOf(page, base, atOnce.name)).toMatchObject({ configTrusted: true, configTrustClaude: true });

  // The Project the harness registered without the answer.
  await toOverview(page);
  const card = overviewCard(page, waiting.name);
  await card.getByRole("button", { name: "세션" }).click();
  await expect(notice(page)).toBeVisible({ timeout: 30_000 });
  await expect(prompt(page)).toBeDisabled();
  await shot(page, "mobile-untrusted.png");

  // Its settings ask the same question; it is left unanswered here.
  await toOverview(page);
  await overviewCard(page, waiting.name).getByTitle("프로젝트 설정").click();
  const settings = await showPart(page, "승인과 접근");
  await expect(settings.locator('[data-project-trust="notice"]')).toBeVisible();
  await expect(settings.locator('[data-project-trust="trusted"]')).toHaveCount(0);
  await shot(page, "mobile-settings.png");
  expect(await trusted(page, base, waiting.name)).toBe(false);
  expect(ran(waiting)).toEqual([]);
});

test("a session older than the question shows it above its composer and reads its conversation once answered", async ({ page }) => {
  test.skip(!enabled(), "Run scripts/config-trust-test.py (./scripts/test-stack trust)");
  test.setTimeout(240_000);
  const { session } = repositories();
  await page.setViewportSize(DESKTOP);
  const { base } = await openPrivateBrowser(page);
  const pane = page.locator(`[data-session-key="${session.key.replace(/["\\]/g, "\\$&")}"]`);
  for (const [size, viewport] of [["desktop", DESKTOP], ["mobile", MOBILE]] as const) {
    await page.setViewportSize(viewport);
    // By its address: the overview lists the sessions that changed last, and with two per version this one may not be among them.
    await page.goto(`${base}/?session=${encodeURIComponent(session.key)}`);
    await expect(pane).toBeVisible({ timeout: 30_000 });
    await expect(pane.locator('[data-project-trust="notice"]')).toBeVisible({ timeout: 30_000 });
    // Its Provider is not asked about it, so its conversation is not read.
    await expect(pane.locator("[data-history-error]")).toBeVisible({ timeout: 30_000 });
    await shot(page, `${size}-session.png`);
  }
  expect(await trusted(page, base, session.name)).toBe(false);
  expect(ran(session)).toEqual([]);
  // Answered there, the conversation is read at once: not at the pane's own
  // next retry (1.5 s doubling up to 30 s, far off by now) or on 다시 시도.
  await page.setViewportSize(DESKTOP);
  await page.waitForTimeout(25_000);
  await pane.locator('[data-project-trust="accept"]').click();
  await expect(pane.locator('[data-project-trust="notice"]')).toHaveCount(0, { timeout: 10_000 });
  await expect(pane.locator("[data-history-error]")).toHaveCount(0, { timeout: 8_000 });
  await shot(page, "desktop-session-answered.png");
  expect(await trusted(page, base, session.name)).toBe(true);
});
