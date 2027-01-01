import { expect, test, type Browser, type Locator, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { sessionMenu } from "./session-page";
import { lowerViews } from "./sidebar-page";

// Run by the faults suite of scripts/test-stack between the steps of
// scripts/store-fault-test.py, which puts the registry in each state for
// real: EZ_CODE_TEST_STORE_FAULTS names the state the Daemon is in now, and
// the run picks that state's tests by its tag (--grep @refused and so on).

const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };
const REFUSED = "Daemon 작업 요청을 저장하지 못했습니다.";
const UNSAVED = "저장소에 기록하지 못한 채 멈춤 요청을 받았습니다.";
const shots = process.env.EZ_DIAGNOSTICS_SCREENSHOTS;
// The store section's sentences (StoreSection.tsx), as a user reads them.
const STORE_DAMAGED_ADVICE =
  "복구는 손상 전에 만든 백업에서 시작합니다. 손상된 파일로는 새 백업을 만들 수 없으니 백업 목록의 파일을 내려받아 두세요.";
const STORE_REFUSED_ADVICE =
  "중단, 승인 응답, Provider 정지, 터미널 종료 요청은 계속 처리됩니다. 그 밖의 변경은 저장소가 다시 기록을 받을 때까지 거부됩니다.";

interface Pair {
  version: string;
  rename: string;
  stop: string;
  renameTitle: string;
  stopTitle: string;
}

function daemon(python: string) {
  execFileSync("python3", ["-c", `from instance import daemon_request\n${python}`], { cwd: resolve("../scripts") });
}

function controlModel(action: "hold" | "release") {
  daemon(`assert daemon_request("/ipc/test-model/${action}", method="POST")[0] == 204`);
}

function refuseWrites(on: boolean) {
  daemon(`assert daemon_request("/ipc/test-model/store-writes", {"refuse": ${on ? "True" : "False"}})[0] == 204`);
}

async function newPage(browser: Browser, mobile: boolean) {
  const context = await browser.newContext(mobile ? { viewport: MOBILE, isMobile: true, hasTouch: true } : { viewport: DESKTOP });
  const page = await context.newPage();
  await page.emulateMedia({ colorScheme: "dark" });
  return { context, page };
}

async function openDiagnostics(page: Page, mobile: boolean) {
  if (mobile) {
    await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션", exact: true }).click();
  }
  await lowerViews(page).getByRole("button", { name: "진단", exact: true }).click();
  await expect(page.getByRole("heading", { name: "진단", exact: true })).toBeVisible();
  const store = page.getByRole("region", { name: "저장소", exact: true });
  await expect(store).toBeVisible({ timeout: 15_000 });
  return store;
}

/** The store region, on the instance's Playwright output and, when CI names one, in the review folder. */
async function storeShot(page: Page, store: Locator, name: string) {
  const close = page.getByRole("button", { name: "알림 닫기" });
  while ((await close.count()) > 0) await close.first().evaluate((el) => (el as HTMLElement).click());
  await store.scrollIntoViewIfNeeded();
  const path = test.info().outputPath(`${name}.png`);
  await store.screenshot({ path });
  if (shots) {
    mkdirSync(shots, { recursive: true });
    copyFileSync(path, join(shots, `${name}.png`));
  }
}

async function openSession(page: Page, base: string, key: string) {
  await page.goto(`${base}/?session=${encodeURIComponent(key)}`);
  const pane = page.locator(`[data-session-key="${key}"]`);
  await expect(pane.locator("textarea")).toBeVisible({ timeout: 20_000 });
  return pane;
}

async function rename(pane: Locator, title: string) {
  await sessionMenu(pane, "이름 변경");
  await pane.getByRole("textbox", { name: "세션 이름", exact: true }).fill(title);
  await pane.getByRole("button", { name: "제목 저장", exact: true }).click();
}

for (const [label, viewport] of [["데스크톱", DESKTOP], ["모바일", MOBILE]] as const) {
  const mobile = viewport === MOBILE;
  test(`저장소가 쓰기를 거부하면 변경은 Daemon의 문장으로 거부되고 실행 중단은 처리되며 진단에 거부된 기록이 보인다 (${label}) @refused`, async ({ browser }) => {
    test.skip(process.env.EZ_CODE_TEST_STORE_FAULTS !== "refused", "Run scripts/test-stack faults");
    test.setTimeout(180_000);
    const { context, page } = await newPage(browser, mobile);
    const { root, base } = await openPrivateBrowser(page);
    const { sessions } = JSON.parse(readFileSync(join(root, "store-refused-browser.json"), "utf8")) as { sessions: Pair[] };
    // Even on a single Provider these browsers need separate sessions.
    expect(sessions[0].rename).not.toBe(sessions[sessions.length - 1].rename);
    expect(sessions[0].stop).not.toBe(sessions[sessions.length - 1].stop);
    const pair = mobile ? sessions[sessions.length - 1] : sessions[0];
    const renamed = `${pair.renameTitle} 바꿈`;

    let pane = await openSession(page, base, pair.stop);
    controlModel("hold");
    let refusing = false;
    try {
      await pane.locator("textarea").fill("저장소 거부 중에 멈출 실행");
      await pane.locator("textarea").press("Enter");
      const stop = pane.getByRole("button", { name: "중단", exact: true });
      await expect(stop).toBeVisible({ timeout: 30_000 });

      refuseWrites(true);
      refusing = true;
      // A change the user makes: refused, with the Daemon's sentence, and the title stays.
      pane = await openSession(page, base, pair.rename);
      await rename(pane, renamed);
      await expect(page.getByText("이름 변경 실패", { exact: true })).toBeVisible({ timeout: 15_000 });
      await expect(page.getByText(REFUSED, { exact: true })).toBeVisible();

      // The running turn is still stopped from the screen.
      pane = await openSession(page, base, pair.stop);
      const running = pane.getByRole("button", { name: "중단", exact: true });
      await expect(running).toBeVisible({ timeout: 20_000 });
      await running.click();
      await expect(page.getByText("실행을 중단했습니다", { exact: true })).toBeVisible({ timeout: 15_000 });
      await expect(running).toHaveCount(0, { timeout: 30_000 });

      // The store area shows the refused write and what is still handled; the
      // let-through stop is a recent problem.
      const store = await openDiagnostics(page, mobile);
      await expect(store.getByText("마지막으로 거부된 기록: 읽기 전용", { exact: true })).toBeVisible({ timeout: 15_000 });
      await expect(store.getByText(STORE_REFUSED_ADVICE, { exact: true })).toBeVisible();
      const problems = page.getByRole("region", { name: "최근 문제" });
      await expect(problems.getByText(UNSAVED, { exact: true }).first()).toBeVisible({ timeout: 15_000 });
      await expect(problems.getByText("store.unsaved", { exact: true }).first()).toBeVisible();
      if (mobile) {
        const wide = await store.evaluate((el) => ({ page: document.documentElement.scrollWidth - window.innerWidth, box: el.getBoundingClientRect().right }));
        expect(wide.page).toBeLessThanOrEqual(0);
        expect(wide.box).toBeLessThanOrEqual(MOBILE.width);
      }
      await storeShot(page, store, `store-refused-${mobile ? "mobile" : "desktop"}`);
    } finally {
      if (refusing) refuseWrites(false);
      controlModel("release");
    }

    // With writes let through, the same change succeeds.
    pane = await openSession(page, base, pair.rename);
    await rename(pane, renamed);
    await expect(page.getByText("세션 이름을 변경했습니다", { exact: true })).toBeVisible({ timeout: 15_000 });
    // The pane's tab carries the title.
    await expect(page.getByText(renamed, { exact: true }).first()).toBeVisible();
    // The last refused write stays on the screen: it is when it happened, not a state.
    const store = await openDiagnostics(page, mobile);
    await expect(store.getByText("마지막으로 거부된 기록: 읽기 전용", { exact: true })).toBeVisible({ timeout: 15_000 });
    await context.close();
  });

  test(`손상된 저장소 파일은 진단에 손상됨과 문제 수, 백업 안내로 보인다 (${label}) @damaged`, async ({ browser }) => {
    test.skip(process.env.EZ_CODE_TEST_STORE_FAULTS !== "damaged", "Run scripts/test-stack faults");
    test.setTimeout(90_000);
    const { context, page } = await newPage(browser, mobile);
    const { root } = await openPrivateBrowser(page);
    const { findings, message } = JSON.parse(readFileSync(join(root, "store-damaged-browser.json"), "utf8")) as { findings: number; message: string };
    expect(findings).toBeGreaterThan(0);

    const store = await openDiagnostics(page, mobile);
    await expect(store.getByText("손상됨", { exact: true })).toBeVisible({ timeout: 20_000 });
    await expect(store.getByText("문제 있음", { exact: true })).toBeVisible();
    await expect(store.getByText(`${findings.toLocaleString("ko-KR")}건`, { exact: true })).toBeVisible();
    await expect(store.getByRole("alert")).toContainText(STORE_DAMAGED_ADVICE);
    expect(await store.innerText()).not.toContain(root);
    // Noted once, when the check's result changed.
    const problems = page.getByRole("region", { name: "최근 문제" });
    await expect(problems.getByText(message, { exact: true })).toHaveCount(1, { timeout: 15_000 });
    await expect(problems.getByText("store.damaged", { exact: true })).toHaveCount(1);
    await storeShot(page, store, `store-damaged-${mobile ? "mobile" : "desktop"}`);
    await context.close();
  });

  test(`손상 전 사본으로 되돌린 저장소는 다시 이상 없음으로 보인다 (${label}) @restored`, async ({ browser }) => {
    test.skip(process.env.EZ_CODE_TEST_STORE_FAULTS !== "restored", "Run scripts/test-stack faults");
    test.setTimeout(90_000);
    const { context, page } = await newPage(browser, mobile);
    await openPrivateBrowser(page);
    const store = await openDiagnostics(page, mobile);
    await expect(store.getByText("이상 없음", { exact: true })).toBeVisible({ timeout: 20_000 });
    await expect(store.getByText("손상됨", { exact: true })).toHaveCount(0);
    await expect(store.getByText("문제 있음", { exact: true })).toHaveCount(0);
    await expect(page.getByRole("region", { name: "최근 문제" }).getByText("store.damaged", { exact: true })).toHaveCount(0);
    await storeShot(page, store, `store-restored-${mobile ? "mobile" : "desktop"}`);
    await context.close();
  });
}
