import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { menuEntry, openSessionMenu } from "./session-page";

// The browser half of scripts/project-scope-test.py (./scripts/test-stack
// scope): other Projects as the user meets them. The harness leaves a session
// waiting on a read of another Project, one with a grant that a page before
// v0.15.0 gave it, one whose prompt was refused for another Project's file, one
// that waits with a command of its own, and (on an external registration) a
// saved "always" that opens another Project.
//
// Runs only with EZ_CODE_TEST_SCOPE=1. EZ_SCOPE_LIVE is {request, earlier,
// transfer, command} (each {key, title}, transfer also the Workspace of the file
// and three prompts), project {id, name}, beta (the other Project's name) and open
// (whether a saved grant is left open). With EZ_SCOPE_SCREENSHOTS set,
// desktop-*.png and mobile-*.png (390×844) are saved there.

const enabled = () => process.env.EZ_CODE_TEST_SCOPE === "1";
const shots = process.env.EZ_SCOPE_SCREENSHOTS;
const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };

interface Live {
  request: { key: string; title: string };
  earlier: { key: string; title: string };
  transfer: { key: string; title: string; source: string; prompts: string[] };
  command: { key: string; title: string };
  project: { id: string; name: string };
  beta: string;
  open: boolean;
}

function live(): Live {
  const parsed = JSON.parse(process.env.EZ_SCOPE_LIVE ?? "{}") as Partial<Live>;
  if (!parsed.request?.key || !parsed.earlier?.key || !parsed.transfer?.key || !parsed.command?.key || !parsed.project?.id || !parsed.beta) {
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
  // The harness made these sessions last. They stand where a person sees them
  // at once, also after the rules of all the others were written anew.
  const entry = row.or(request).filter({ visible: true }).first();
  await expect(entry, `${title} is among the sessions used last`).toBeVisible({ timeout: 30_000 });
  await entry.click();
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

test("what the user allows for another Project, a transfer and the settings", async ({ page, browser }) => {
  test.skip(!enabled(), "Run scripts/project-scope-test.py (./scripts/test-stack scope)");
  test.setTimeout(180_000);
  const { request, earlier, transfer, command, project, beta, open } = live();
  await page.setViewportSize(DESKTOP);
  await openPrivateBrowser(page);

  // The card says which Project is to be used, for what, and what is remembered.
  let pane = await openSession(page, request.title, request.key);
  const card = () => pane.locator("[data-approval-card]");
  await expect(card()).toContainText(`‘${beta}’ 프로젝트를 쓰려고 합니다`, { timeout: 30_000 });
  await expect(card()).toContainText("파일 읽기");
  await expect(card()).toContainText(`/${beta}/secret.txt`);
  await expect(card()).toContainText(`${project.name}의 모든 세션이 ${beta}의 파일을 읽고 쓰고`);
  await expect(card().getByRole("button", { name: /이번만 허용/ })).toBeVisible();
  await expect(card().getByRole("button", { name: /거절/ })).toBeVisible();
  await expect(card().getByRole("button", { name: /이 세션에서 허용|계속 허용/ })).toHaveCount(0);
  // On mobile the pending read's "세션 열기" precedes the transfer's
  // session row. Open the transfer while the other card is still there.
  await page.setViewportSize(MOBILE);
  pane = await openSession(page, transfer.title, transfer.key);
  await expect(pane.locator('[data-boundary="transfer"]')).toBeVisible({ timeout: 30_000 });
  await frames(page, "request", async () => {
    pane = await openSession(page, request.title, request.key);
    await expect(card()).toBeVisible({ timeout: 30_000 });
  });

  // A second paired browser has the settings open all the while. No reload,
  // click or navigation in it may be needed.
  const observer = await browser.newPage({ viewport: DESKTOP });
  await openPrivateBrowser(observer);
  const mirror = (await projectSettings(observer, project.name)).locator("[data-project-access]");
  await expect(mirror).toContainText("허락한 프로젝트가 없습니다.");
  await expect(mirror).toContainText("이전 버전에서 허용한 범위");
  await expect(mirror).toContainText(`${earlier.title} 세션에만`);

  // Remembered from the card, and one step away in the settings.
  await card().getByRole("button", { name: /허용하고 기억/ }).click();
  await expect(card()).toHaveCount(0, { timeout: 30_000 });
  const toast = page.locator("[data-toast-host]");
  await expect(toast).toContainText(`‘${beta}’ 프로젝트를 쓰도록 허용했습니다`);
  await toast.getByRole("button", { name: "프로젝트 설정" }).click();
  const access = page.locator("[data-project-access]");
  const allowed = (list: Locator) => list.locator(`[data-access="${beta}"]`).filter({ hasText: "파일 읽기·쓰기, 명령, 내용 첨부" });
  await expect(page.locator('[data-boundary="settings"]')).toBeFocused({ timeout: 30_000 });
  await expect(allowed(access)).toBeVisible({ timeout: 30_000 });
  await expect(allowed(mirror)).toBeVisible({ timeout: 30_000 });
  await page.keyboard.press("Escape");

  // What an earlier version allowed one session stands in its menu, and can be
  // taken back there. (A change of size lays the session out again, which
  // closes the list: it is opened at each.)
  pane = await openSession(page, earlier.title, earlier.key);
  const list = page.getByRole("dialog", { name: "이전 방식의 허용" });
  const showGrants = async () => {
    await openSessionMenu(pane);
    await menuEntry(pane, "이전 방식의 허용 1개").click({ timeout: 30_000 });
  };
  await showGrants();
  await expect(list).toContainText(`‘${beta}’`);
  await shot(page, "desktop-grants.png");
  await page.keyboard.press("Escape");
  await expect(list).toHaveCount(0);
  await page.setViewportSize(MOBILE);
  await showGrants();
  await expect(list).toContainText(`‘${beta}’`);
  await shot(page, "mobile-grants.png");
  await list.getByRole("button", { name: "취소", exact: true }).click();
  await expect(list).toContainText("남은 허용이 없습니다.", { timeout: 30_000 });
  await page.keyboard.press("Escape");
  await expect(list).toHaveCount(0);
  await openSessionMenu(pane);
  await expect(menuEntry(pane, "이전 방식의 허용")).toHaveCount(0, { timeout: 30_000 });
  await page.keyboard.press("Escape");
  await expect(mirror).not.toContainText("이전 버전에서 허용한 범위", { timeout: 30_000 });
  await page.setViewportSize(DESKTOP);

  // The Project settings show what is allowed and where the boundary holds. A
  // saved "always" of the last Provider opens nothing that is not allowed.
  const settings = async () => {
    const dialog = await projectSettings(page, project.name);
    await expect(dialog.locator('[data-scope="applied"]').first()).toBeVisible();
    return dialog;
  };
  await frames(page, "settings", async () => {
    await page.keyboard.press("Escape");
    await settings();
    await expect(allowed(access)).toBeVisible();
    await access.evaluate((element) => element.scrollIntoView({ block: "center" }));
  });
  await page.keyboard.press("Escape");
  await expect((await settings()).locator('[data-scope="open"]')).toHaveCount(0);
  await allowed(access).getByRole("button", { name: `${beta} 허락 취소` }).click();
  await expect(access).toContainText("허락한 프로젝트가 없습니다.");
  await expect(mirror).toContainText("허락한 프로젝트가 없습니다.");
  await page.keyboard.press("Escape");

  // What a message takes along, now that nothing is allowed. This one was
  // written elsewhere: here it can be allowed, and not sent.
  pane = await openSession(page, transfer.title, transfer.key);
  const elsewhere = () => pane.locator('[data-boundary="transfer"]');
  await expect(elsewhere()).toContainText(`${beta}의 파일 1개를 이 세션에 보냅니다`, { timeout: 30_000 });
  await expect(elsewhere()).toContainText("secret.txt");
  await frames(page, "transfer", async () => {
    pane = await openSession(page, transfer.title, transfer.key);
    await expect(elsewhere()).toBeVisible({ timeout: 30_000 });
  });
  await elsewhere().getByRole("button", { name: "이번만 허용" }).click();
  await expect(toast).toContainText("허용했습니다. 메시지를 쓴 기기에서 보내세요.");
  await expect(elsewhere()).toHaveCount(0, { timeout: 30_000 });

  pane = page.locator(`[data-session-key="${transfer.key}"]`).filter({ visible: true }).first();
  const draft = pane.locator("textarea").filter({ visible: true }).last();
  const own = pane.locator("[data-transfer-prompt]");
  const write = async (text: string) => {
    await pane.getByRole("button", { name: "메시지에 추가" }).click();
    await page.locator('[data-menu-id="reference"]').click();
    const picker = page.locator('[data-boundary="picker"]');
    await picker.locator("select").selectOption(transfer.source);
    await picker.getByRole("button", { name: "secret.txt", exact: true }).click();
    await picker.getByRole("button", { name: "선택한 1개 추가" }).click();
    await draft.fill(text);
    // While the last message is answered, one more would wait in the queue.
    await expect(pane.getByRole("button", { name: "중단", exact: true })).toHaveCount(0, { timeout: 30_000 });
    await pane.getByRole("button", { name: "메시지 보내기" }).click();
  };
  const [first, second, third] = transfer.prompts;
  // This page holds the message. The phone may allow it, and can never send it.
  await write(first);
  await expect(own).toContainText(first);
  await expect(own.getByRole("button", { name: "허용하고 보내기" })).toBeEnabled({ timeout: 30_000 });
  await expect(page.getByText("전송 실패", { exact: true })).toHaveCount(0);
  await shot(page, "desktop-transfer-own.png");
  const phone = await browser.newPage({ viewport: MOBILE });
  await openPrivateBrowser(phone);
  await toOverview(phone);
  const row = phone.locator(`[data-transfer-request]:has([data-open-session="${transfer.key}"])`).filter({ visible: true }).first();
  await expect(row).toContainText(first);
  await shot(phone, "mobile-transfer-request.png");
  await row.getByRole("button", { name: "세션 열기" }).click();
  const approval = phone.locator('[data-boundary="transfer"]').filter({ visible: true }).first();
  await expect(approval).toContainText(first);
  await approval.getByRole("button", { name: "이번만 허용" }).click();
  await expect(approval).toHaveCount(0);
  await expect(phone.locator("[data-transfer-prompt]")).toHaveCount(0);
  await phone.close();
  await expect(own).toContainText("다른 기기에서 허용했습니다.", { timeout: 30_000 });
  await draft.fill("다른 메시지 초안");
  await shot(page, "desktop-transfer-approved.png");
  await own.getByRole("button", { name: "보내기", exact: true }).click();
  await expect(own).toHaveCount(0);
  await expect(draft).toHaveValue("다른 메시지 초안");

  // Allowed and sent with one press. From then on it goes along unasked, also
  // for the other browser to see, until it is taken back.
  await write(second);
  await own.getByRole("button", { name: "허용하고 보내기" }).click();
  await expect(own).toHaveCount(0);
  await expect(toast).toContainText(`앞으로 ${beta}의 내용은 묻지 않고 보냅니다`);
  await toast.getByRole("button", { name: "프로젝트 설정" }).click();
  for (const list of [access, mirror]) await expect(list.locator(`[data-access="${beta}"]`)).toContainText("내용 보내기에만", { timeout: 30_000 });
  await page.keyboard.press("Escape");
  await write(third);
  await expect(draft).toHaveValue("");
  await expect(pane.locator("[data-message-id]").filter({ hasText: third }).first()).toBeVisible({ timeout: 30_000 });
  await expect(own).toHaveCount(0);
  await settings();
  await access.getByRole("button", { name: `${beta} 허락 취소` }).click();
  await expect(mirror).toContainText("허락한 프로젝트가 없습니다.", { timeout: 30_000 });
  await page.keyboard.press("Escape");

  // From a card that waits, the Project goes on without asking: that command with
  // it, and not the read of the other Project. The other browser turns it off.
  pane = await openSession(page, command.title, command.key);
  await expect(card()).toContainText("이 명령을 실행할까요?", { timeout: 30_000 });
  await card().getByRole("button", { name: "다른 선택" }).click();
  await page.getByRole("menuitem", { name: "이 프로젝트에서 묻지 않고 진행…" }).click();
  const question = page.getByRole("dialog", { name: `${project.name}에서 묻지 않고 진행할까요?` });
  await expect(question).toContainText("지금 기다리는 승인 1건도 함께 허용합니다.");
  await shot(page, "desktop-switch.png");
  await question.getByRole("button", { name: "켜기" }).click();
  await expect(card()).toHaveCount(0, { timeout: 30_000 });
  await expect(pane.getByText("자동 허용").first()).toBeVisible({ timeout: 30_000 });
  const mode = pane.getByRole("button", { name: /· 묻지 않음$/ });
  await expect(mode).toBeVisible();
  await shot(page, "desktop-switch-on.png");
  const switched = observer.getByRole("switch", { name: "묻지 않고 진행" });
  await expect(switched).toBeChecked({ timeout: 30_000 });
  await switched.click();
  await expect(switched).not.toBeChecked();
  await expect(mode).toHaveCount(0, { timeout: 30_000 });
  await observer.close();
  pane = await openSession(page, request.title, request.key);
  // With all of it taken back, that "always" is what still opens the other
  // Project. Its revoke is one step away.
  if (open) {
    await frames(page, "settings-open", async () => {
      await page.keyboard.press("Escape");
      const dialog = await settings();
      await expect(dialog.locator('[data-scope="open"]')).toBeVisible({ timeout: 30_000 });
      const revoke = dialog.locator('[data-boundary="saved-revoke"]').first();
      await expect(revoke).toBeVisible();
      // On a phone the list is below the fold; the frame shows it.
      await revoke.scrollIntoViewIfNeeded();
    });
  }
});
