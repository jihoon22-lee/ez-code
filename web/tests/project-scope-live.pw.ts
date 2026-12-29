import { expect, test, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// The browser half of scripts/project-scope-test.py (./scripts/test-stack
// scope): the Project boundary as the user meets it. The harness leaves a
// session waiting on a read of another Project, a session whose prompt was
// refused for another Project's file, and (on an external registration) a
// saved "always" that opens another Project.
//
// Runs only with EZ_CODE_TEST_SCOPE=1. EZ_SCOPE_LIVE is {request, transfer}
// (each {key, title}), remember {workspace, provider, prompt}, project
// {id, name}, beta (the other Project's name) and open (whether a saved
// grant is left open). With EZ_SCOPE_SCREENSHOTS
// set, desktop-*.png and mobile-*.png (390×844) are saved there.

const enabled = () => process.env.EZ_CODE_TEST_SCOPE === "1";
const shots = process.env.EZ_SCOPE_SCREENSHOTS;
const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };

interface Live {
  request: { key: string; title: string };
  transfer: { key: string; title: string; source: string; prompt: string };
  remember: { workspace: string; provider: string; prompt: string };
  project: { id: string; name: string };
  beta: string;
  open: boolean;
}

function live(): Live {
  const parsed = JSON.parse(process.env.EZ_SCOPE_LIVE ?? "{}") as Partial<Live>;
  if (!parsed.request?.key || !parsed.transfer?.key || !parsed.project?.id || !parsed.beta) {
    throw new Error("EZ_SCOPE_LIVE must name the harness's sessions and Projects");
  }
  return parsed as Live;
}

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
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

/** Both sizes of one state, back at desktop afterwards. */
async function frames(page: Page, name: string, ready: () => Promise<void>) {
  for (const [size, viewport] of [["desktop", DESKTOP], ["mobile", MOBILE]] as const) {
    await page.setViewportSize(viewport);
    await ready();
    await shot(page, `${size}-${name}.png`);
  }
  await page.setViewportSize(DESKTOP);
}

async function toOverview(page: Page) {
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).filter({ visible: true }).first().click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible({ timeout: 30_000 });
}

async function openSession(page: Page, title: string, key: string) {
  await toOverview(page);
  const id = key.replace(/["\\]/g, "\\$&");
  // A waiting session can have just a request card on mobile. Other cards
  // can precede the desired row, including one another client just answered.
  const row = page.locator(`[data-progress-row="${id}"], [data-sidebar-session="${id}"]`).getByText(title, { exact: true });
  const request = page.getByRole("button", { name: "세션 열기", exact: true }).and(page.locator(`[data-open-session="${id}"]`));
  await row.or(request).filter({ visible: true }).first().click();
  const pane = page.locator(`[data-session-key="${id}"]`);
  await expect(pane).toBeVisible({ timeout: 30_000 });
  return pane;
}

async function projectSettings(page: Page, name: string) {
  await toOverview(page);
  await page
    .locator("div")
    .filter({ has: page.getByText(name, { exact: true }) })
    .filter({ has: page.getByRole("button", { name: "세션" }) })
    .last()
    .getByTitle("프로젝트 설정")
    .click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.locator('[data-boundary="settings"]')).toBeVisible({ timeout: 30_000 });
  return dialog;
}

test("a read of another Project, its grant, a transfer and the boundary's state", async ({ page, browser }) => {
  test.skip(!enabled(), "Run scripts/project-scope-test.py (./scripts/test-stack scope)");
  test.setTimeout(180_000);
  const { request, transfer, remember, project, beta, open } = live();
  await page.setViewportSize(DESKTOP);
  const { base, headers, post } = await openPrivateBrowser(page);

  // The request card names the other Project and offers this session.
  let pane = await openSession(page, request.title, request.key);
  const card = pane.locator('[data-boundary="project"]');
  await expect(card).toContainText(`다른 Project ‘${beta}’의 경로에 접근하려고 합니다.`, { timeout: 30_000 });
  await expect(pane.getByText("Project 경계").first()).toBeVisible();
  await expect(pane.getByRole("button", { name: /항상 허용/ })).toHaveCount(0);
  // On mobile the pending read's "세션 열기" precedes the transfer's
  // session row. Open the transfer while the other card is still there.
  await page.setViewportSize(MOBILE);
  pane = await openSession(page, transfer.title, transfer.key);
  await expect(pane.locator('[data-boundary="transfer"]')).toBeVisible({ timeout: 30_000 });
  await frames(page, "request", async () => {
    pane = await openSession(page, request.title, request.key);
    await expect(pane.locator('[data-boundary="project"]')).toBeVisible({ timeout: 30_000 });
  });
  await pane.getByRole("button", { name: /이 세션에서 허용/ }).click();

  // The header counts the grant and lists it with 취소. (A change of size
  // lays the session out again, which closes the list: it is opened at each.)
  const chip = pane.locator('[data-boundary="grants"]').filter({ visible: true });
  const list = page.getByRole("dialog", { name: "이 세션에서 허용한 Project 경계" });
  await expect(chip).toContainText("경계 허용 1", { timeout: 30_000 });
  await chip.click();
  await expect(list).toContainText(`‘${beta}’`);
  await shot(page, "desktop-grants.png");
  await page.keyboard.press("Escape");
  await expect(list).toHaveCount(0);
  await page.setViewportSize(MOBILE);
  await expect(chip).toContainText("경계 허용 1", { timeout: 30_000 });
  await chip.click();
  await expect(list).toContainText(`‘${beta}’`);
  await shot(page, "mobile-grants.png");
  await list.getByRole("button", { name: "취소", exact: true }).click();
  await expect(pane.locator('[data-boundary="grants"]')).toHaveCount(0, { timeout: 30_000 });
  await page.setViewportSize(DESKTOP);

  // The approval a refused prompt waits for, above the composer.
  pane = await openSession(page, transfer.title, transfer.key);
  const waiting = pane.locator('[data-boundary="transfer"]');
  await expect(waiting).toContainText(`다른 Project ‘${beta}’의 파일 ‘secret.txt’ 내용을`, { timeout: 30_000 });
  await frames(page, "transfer", async () => {
    pane = await openSession(page, transfer.title, transfer.key);
    await expect(pane.locator('[data-boundary="transfer"]')).toBeVisible({ timeout: 30_000 });
  });
  await pane.locator('[data-boundary="transfer"]').getByRole("button", { name: "이번만 허용" }).click();
  await expect(page.getByText("허용했습니다. 작성한 기기에서 승인한 메시지를 전송하세요.")).toBeVisible({ timeout: 30_000 });
  await expect(pane.locator('[data-boundary="transfer"]')).toHaveCount(0, { timeout: 30_000 });
  if (shots) await expect(page.getByText("허용했습니다. 작성한 기기에서 승인한 메시지를 전송하세요.")).toBeHidden({ timeout: 10_000 });

  // Attach the same file again. The writer holds the new prompt in this
  // page. The phone may review but must never be able to post that draft.
  pane = page.locator(`[data-session-key="${transfer.key}"]`).filter({ visible: true }).first();
  await pane.locator('[data-boundary="picker-open"]').click();
  const picker = page.locator('[data-boundary="picker"]');
  await picker.locator("select").selectOption(transfer.source);
  await picker.getByRole("button", { name: "secret.txt", exact: true }).click();
  await picker.getByRole("button", { name: "선택한 1개 추가" }).click();
  const draft = pane.locator("textarea").filter({ visible: true }).last();
  await draft.fill(transfer.prompt);
  await pane.getByRole("button", { name: "메시지 전송" }).click();
  await expect(pane.locator('[data-boundary="transfer"]')).toContainText(transfer.prompt);
  await expect(page.getByText("전송 실패", { exact: true })).toHaveCount(0);
  const phone = await browser.newPage({ viewport: MOBILE });
  await openPrivateBrowser(phone);
  await toOverview(phone);
  const row = phone.locator(`[data-transfer-request]:has([data-open-session="${transfer.key}"])`).filter({ visible: true }).first();
  await expect(row).toContainText(transfer.prompt);
  await shot(phone, "mobile-transfer-request.png");
  await row.getByRole("button", { name: "세션 열기" }).click();
  const approval = phone.locator('[data-boundary="transfer"]').filter({ visible: true }).first();
  await expect(approval).toContainText(transfer.prompt);
  await approval.getByRole("button", { name: "이번만 허용" }).click();
  await expect(approval).toHaveCount(0);
  await expect(phone.getByRole("button", { name: "승인한 메시지 전송" })).toHaveCount(0);
  await phone.close();
  const resume = pane.getByRole("button", { name: "승인한 메시지 전송" });
  await expect(resume).toBeVisible({ timeout: 30_000 });
  await draft.fill("다른 메시지 초안");
  await shot(page, "desktop-transfer-approved.png");
  await resume.click();
  await expect(resume).toHaveCount(0);
  await expect(draft).toHaveValue("다른 메시지 초안");

  // Only the requesting action is initially selected. Explicitly choose
  // both scopes, remounting the card when the viewport changes.
  const title = "공통 라이브러리 검토";
  const { key } = await post("/api/sessions", {
    project: project.id, workspace: remember.workspace, provider: remember.provider, model: "fixture/local", agent: "build", title,
  });
  const sent = await page.request.post(base + "/api/sessions/" + encodeURIComponent(key) + "/prompt", {
    headers, data: { text: remember.prompt },
  });
  expect(sent.status()).toBe(202);
  await frames(page, "remember", async () => {
    pane = await openSession(page, title, key);
    const choice = pane.getByRole("button", { name: /이 프로젝트에서 계속 허용/ });
    if (await choice.getAttribute("aria-expanded") !== "true") await choice.click();
    const confirm = pane.locator('[data-boundary="confirm-project"]');
    await expect(confirm).toContainText(beta);
    await expect(confirm.getByLabel(/파일 읽기/)).toBeChecked();
    await confirm.getByLabel(/셸 명령/).check();
    await expect(pane.getByRole("button", { name: "허용하고 기억" })).not.toHaveAttribute("aria-disabled", "true");
    await confirm.scrollIntoViewIfNeeded();
  });
  pane = page.locator(`[data-session-key="${key}"]`).filter({ visible: true }).first();
  const rememberButton = pane.getByRole("button", { name: /이 프로젝트에서 계속 허용/ });
  if (await rememberButton.getAttribute("aria-expanded") !== "true") await rememberButton.click();
  await pane.locator('[data-boundary="confirm-project"]').getByLabel(/셸 명령/).check();
  const save = pane.getByRole("button", { name: "허용하고 기억" });
  await expect(save).not.toHaveAttribute("aria-disabled", "true");

  // Keep a second paired browser open on settings through both actions.
  // No reload, click or navigation in that browser may be needed.
  const observer = await browser.newPage({ viewport: DESKTOP });
  await openPrivateBrowser(observer);
  const mirror = (await projectSettings(observer, project.name)).locator('[data-boundary="project-grants"]');
  const empty = "계속 허용한 경로가 없습니다.";
  await expect(mirror).toContainText(empty);
  await save.click();
  await expect(save).toHaveCount(0, { timeout: 30_000 });
  await expect(mirror).toContainText(project.name + " → " + beta);

  // The Project settings show where the boundary holds and what a saved
  // "always" opens, with its revoke one step away.
  const settings = async () => {
    const dialog = await projectSettings(page, project.name);
    await expect(dialog.locator('[data-scope="applied"]').first()).toBeVisible();
    if (open) {
      await expect(dialog.locator('[data-scope="open"]')).toBeVisible({ timeout: 30_000 });
      const revoke = dialog.locator('[data-boundary="saved-revoke"]').first();
      await expect(revoke).toBeVisible();
      // On a phone the list is below the fold; the frame shows it.
      await revoke.scrollIntoViewIfNeeded();
    }
    return dialog;
  };
  await frames(page, "settings", async () => {
    await page.keyboard.press("Escape");
    const dialog = await settings();
    const saved = dialog.locator('[data-boundary="project-grants"]');
    await expect(saved).toContainText(project.name + " → " + beta);
    await expect(saved).toContainText("셸 명령");
    await expect(saved).toContainText("파일 읽기·쓰기");
    await saved.evaluate((element) => element.scrollIntoView({ block: "center" }));
  });
  await page.keyboard.press("Escape");
  const saved = (await settings()).locator('[data-boundary="project-grants"]');
  await saved.getByRole("button", { name: "철회", exact: true }).click();
  await expect(saved).toContainText(empty);
  await expect(mirror).toContainText(empty);
  await observer.close();
});
