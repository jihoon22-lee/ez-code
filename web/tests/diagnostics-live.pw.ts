import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync, openSync, readFileSync, readSync, closeSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { lowerViews } from "./sidebar-page";

// Run by the faults suite of scripts/test-stack, after the harness injected
// faults and wrote what the screen must (and must not) show.
interface Harness {
  /** Events the Daemon noted for the injected faults. */
  events: { code: string; message: string }[];
  /** For each Provider, a type of Native event it sent that the Daemon acts on. */
  nativeEvents: { provider: string; type: string }[];
  /** Text that must appear nowhere on the page (sentinels, keys, paths). */
  absent: string[];
}

const shots = process.env.EZ_DIAGNOSTICS_SCREENSHOTS;
/** Where the store section's own screenshots go (store-desktop.png, store-mobile.png); set only by hand. */
const storeShots = process.env.EZ_CODE_SHOT_DIR;
const SECRET = "diag-test-value";
const COLLECTOR = "http://127.0.0.1:9";

function harness(root: string): Harness {
  return JSON.parse(readFileSync(join(root, "diagnostics-browser.json"), "utf8"));
}

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  // Toasts from earlier steps would cover the state being shown.
  const close = page.getByRole("button", { name: "알림 닫기" });
  while ((await close.count()) > 0) await close.first().evaluate((el) => (el as HTMLElement).click());
  await expect(close).toHaveCount(0);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(150);
    await page.screenshot({ path: join(shots, `${name}-${scheme}.png`) });
  }
  await page.emulateMedia({ colorScheme: "dark" });
}

async function openDiagnostics(page: Page, mobile = false) {
  if (mobile) {
    await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션", exact: true }).click();
  }
  await lowerViews(page).getByRole("button", { name: "진단", exact: true }).click();
  await expect(page.getByRole("heading", { name: "진단", exact: true })).toBeVisible();
  await expect(page.getByRole("region", { name: "상태 요약" })).toBeVisible({ timeout: 15_000 });
}

/** Every listed event, by its message and code, in 최근 문제 (refreshed every 5 s). */
async function expectEvents(page: Page, expected: Harness) {
  const problems = page.getByRole("region", { name: "최근 문제" });
  for (const event of expected.events) {
    await expect(problems.getByText(event.message, { exact: true }).first()).toBeVisible({ timeout: 15_000 });
    await expect(problems.getByText(event.code, { exact: true }).first()).toBeVisible();
  }
}

/** The Native 이벤트 region with each Provider's counted type (the counts grow between polls). */
async function expectEventCounts(page: Page, expected: Harness) {
  const native = page.getByRole("region", { name: "Native 이벤트", exact: true });
  for (const { provider, type } of expected.nativeEvents) {
    const counts = native.getByRole("listitem", { name: `${provider}의 이벤트`, exact: true });
    await expect(counts.getByText(type, { exact: true })).toBeVisible({ timeout: 15_000 });
    await expect(counts.getByText("처리함", { exact: true }).first()).toBeVisible();
  }
  return native;
}

/** A section taller than the screen, scrolled so that its title and filter are at the top of the shot. */
async function showFromTop(section: Locator) {
  await section.evaluate((element) => element.scrollIntoView({ block: "start" }));
}

async function expectAbsent(page: Page, texts: string[]) {
  const content = await page.content();
  // By index: the strings themselves are sentinels that must not reach a log either.
  texts.forEach((text, i) => expect(content.includes(text), `absent[${i}] is on the page`).toBe(false));
}

function exportForm(page: Page) {
  const region = page.getByRole("region", { name: "사용량 내보내기" });
  return {
    region,
    toggle: region.getByRole("switch", { name: "내보내기 사용" }),
    endpoint: region.getByLabel("보낼 주소", { exact: true }),
    name: (n: number) => region.getByLabel(`${n}번째 헤더 이름`, { exact: true }),
    value: (n: number) => region.getByLabel(`${n}번째 헤더 값`, { exact: true }),
    remove: (n: number) => region.getByRole("button", { name: `${n}번째 헤더 삭제`, exact: true }),
    add: region.getByRole("button", { name: "헤더 추가", exact: true }),
    save: region.getByRole("button", { name: "저장", exact: true }),
  };
}

async function openExport(page: Page) {
  await lowerViews(page).getByRole("button", { name: "사용량", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "사용량", exact: true })).toBeVisible();
  const form = exportForm(page);
  await form.region.getByRole("button", { name: "내보내기 설정", exact: true }).click();
  await expect(form.toggle).toBeVisible();
  return form;
}

async function setSwitch(toggle: Locator, on: boolean) {
  if ((await toggle.getAttribute("aria-checked")) !== String(on)) await toggle.click();
  await expect(toggle).toHaveAttribute("aria-checked", String(on));
}

test("진단: 최근 문제에 주입한 장애가 이유와 함께 보인다 (데스크톱)", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_DIAGNOSTICS !== "1", "Run scripts/test-stack faults");
  test.setTimeout(90_000);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ colorScheme: "dark" });
  const { root } = await openPrivateBrowser(page);
  const expected = harness(root);
  expect(expected.events.length).toBeGreaterThan(0);

  await openDiagnostics(page);
  await expectEvents(page, expected);
  await expectAbsent(page, expected.absent);
  await shot(page, "diagnostics-desktop");

  // Each Provider's Native events by type, in a table where there is room.
  expect(expected.nativeEvents.length).toBeGreaterThan(0);
  const native = await expectEventCounts(page, expected);
  await expect(native.getByRole("table")).toHaveCount(expected.nativeEvents.length);
  await native.getByRole("radio", { name: "모르는 종류", exact: true }).click();
  await expect(native.getByText(expected.nativeEvents[0].type, { exact: true })).toHaveCount(0);
  await native.getByRole("radio", { name: "전체", exact: true }).click();
  await showFromTop(native);
  await shot(page, "diagnostics-native-events-desktop");
});

test("사용량: 내보내기 헤더 값은 저장한 뒤 다시 보이지 않고, 보내지 못한 까닭이 보인다 (데스크톱)", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_DIAGNOSTICS !== "1", "Run scripts/test-stack faults");
  test.setTimeout(90_000);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ colorScheme: "dark" });
  // A header value must never reach a URL or the console.
  const leaks: string[] = [];
  page.on("request", (r) => void (r.url().includes(SECRET) && leaks.push(`request ${r.method()}`)));
  page.on("console", (m) => void (m.text().includes(SECRET) && leaks.push(`console ${m.type()}`)));
  const { base, headers } = await openPrivateBrowser(page);

  const form = await openExport(page);
  let restored = false;
  try {
    // Start from no headers, whatever an earlier run stored.
    while ((await form.remove(1).count()) > 0) await form.remove(1).click();
    await setSwitch(form.toggle, true);
    await form.endpoint.fill(COLLECTOR);
    await form.add.click();
    await form.name(1).fill("Authorization");
    await form.value(1).fill(`Bearer ${SECRET}`);
    await form.save.click();

    // Saved: the stored address and the header's name come back, never its value.
    await expect(form.value(1)).toHaveValue("");
    await expect(form.value(1)).toHaveAttribute("placeholder", "저장된 값 유지");
    await expect(form.name(1)).toHaveValue("Authorization");
    await expect(form.endpoint).toHaveValue(`${COLLECTOR}/v1/traces`);
    await expect(form.toggle).toHaveAttribute("aria-checked", "true");
    await expect(form.region.getByRole("alert")).toHaveCount(0);
    await expect(form.save).toBeDisabled();
    expect(await page.content()).not.toContain(SECRET);

    // Nothing listens on port 9: the status shows why the export fails.
    await expect(form.region.getByText("마지막 오류", { exact: true })).toBeVisible({ timeout: 20_000 });
    await shot(page, "usage-export-desktop");

    // Another collector: the stored value stays with the old one, so it must be typed again.
    await form.endpoint.fill("http://localhost:9");
    await expect(form.region.getByText(/보낼 주소가 바뀌어/)).toBeVisible();
    await expect(form.value(1)).toHaveAttribute("placeholder", "값을 다시 입력하세요");
    await expect(form.save).toBeDisabled();

    // Back to the stored collector, the value typed again, and the export off for the steps after this one.
    await form.endpoint.fill(COLLECTOR);
    await expect(form.region.getByText(/보낼 주소가 바뀌어/)).toHaveCount(0);
    await form.value(1).fill(`Bearer ${SECRET}`);
    await setSwitch(form.toggle, false);
    await expect(form.save).toBeEnabled();
    await form.save.click();
    await expect(form.value(1)).toHaveValue("");
    await expect(form.toggle).toHaveAttribute("aria-checked", "false");
    await expect(form.region.getByText("꺼짐", { exact: true })).toBeVisible();
    await expect(form.region.getByRole("alert")).toHaveCount(0);
    restored = true;

    expect(await page.content()).not.toContain(SECRET);
    const stored = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }));
    expect(stored.includes(SECRET), "a header value in browser storage").toBe(false);
    expect(leaks).toEqual([]);
  } finally {
    // A step failed with the export on: turn it off as the steps above would have.
    if (!restored) {
      await page.request.put(`${base}/api/telemetry`, {
        headers,
        data: { enabled: false, endpoint: COLLECTOR, headers: [{ name: "Authorization", value: `Bearer ${SECRET}` }] },
      });
    }
  }
});

/** The 저장소 region, once the Daemon's integrity check has finished clean (the poll is 5 s). */
async function storeRegion(page: Page) {
  const store = page.getByRole("region", { name: "저장소", exact: true });
  await expect(store).toBeVisible({ timeout: 15_000 });
  await expect(store.getByText("이상 없음", { exact: true })).toBeVisible({ timeout: 20_000 });
  await expect(store.getByText("<인스턴스 루트>/store-backups")).toBeVisible();
  return store;
}

async function storeShot(page: Page, store: Locator, name: string) {
  if (!storeShots) return;
  mkdirSync(storeShots, { recursive: true });
  const close = page.getByRole("button", { name: "알림 닫기" });
  while ((await close.count()) > 0) await close.first().evaluate((el) => (el as HTMLElement).click());
  await store.scrollIntoViewIfNeeded();
  await store.screenshot({ path: join(storeShots, `${name}.png`) });
}

function firstBytes(path: string, n: number): string {
  const fd = openSync(path, "r");
  try {
    const buf = Buffer.alloc(n);
    const read = readSync(fd, buf, 0, n, 0);
    return buf.subarray(0, read).toString("latin1");
  } finally {
    closeSync(fd);
  }
}

test("진단: 저장소 무결성이 보이고, 백업을 만들어 내려받으면 SQLite 파일이다 (데스크톱)", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_DIAGNOSTICS !== "1", "Run scripts/test-stack faults");
  test.setTimeout(90_000);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ colorScheme: "dark" });
  const { root } = await openPrivateBrowser(page);
  await openDiagnostics(page);

  const store = await storeRegion(page);
  await expect(store.getByText("파일 크기", { exact: true })).toBeVisible();
  // A fresh instance root: no backup yet.
  await expect(store.getByText("아직 만든 백업이 없습니다.")).toBeVisible();
  await store.getByRole("button", { name: "백업 만들기", exact: true }).click();
  const links = store.getByRole("link", { name: "다운로드" });
  await expect(links).toHaveCount(1, { timeout: 15_000 });
  await expect(store.getByRole("alert")).toHaveCount(0);
  await expect(store.getByText("최근 7개를 보관", { exact: false })).toBeVisible();

  const [download] = await Promise.all([page.waitForEvent("download"), links.first().click()]);
  expect(download.suggestedFilename()).toMatch(/^projects-\d{8}T\d{6}Z\.sqlite$/);
  const saved = await download.path();
  expect(firstBytes(saved, 15)).toBe("SQLite format 3");
  // The section never names a path of this machine.
  expect(await store.innerText()).not.toContain(root);
  await storeShot(page, store, "store-desktop");
});

test("진단: 모바일 390×844에서 한 열로 보인다", async ({ browser }) => {
  test.skip(process.env.EZ_CODE_TEST_DIAGNOSTICS !== "1", "Run scripts/test-stack faults");
  test.setTimeout(90_000);
  const context = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
  const page = await context.newPage();
  await page.emulateMedia({ colorScheme: "dark" });
  const { root } = await openPrivateBrowser(page);
  const expected = harness(root);

  await openDiagnostics(page, true);
  await expectEvents(page, expected);
  await expect(page.getByRole("region", { name: "Provider", exact: true })).toBeVisible();
  // The event counts as lines, not a table, on a phone.
  const native = await expectEventCounts(page, expected);
  await expect(native.getByRole("table")).toHaveCount(0);
  // One column: nothing wider than the screen, neither the page nor the screen's own scroller.
  const overflow = await page.getByRole("heading", { name: "진단", exact: true }).evaluate((heading) => {
    const pane = heading.closest(".overflow-y-auto") as HTMLElement;
    return { page: document.documentElement.scrollWidth - window.innerWidth, pane: pane.scrollWidth - pane.clientWidth };
  });
  expect(overflow.page).toBeLessThanOrEqual(0);
  expect(overflow.pane).toBeLessThanOrEqual(0);
  await shot(page, "diagnostics-mobile");
  await showFromTop(native);
  await shot(page, "diagnostics-native-events-mobile");

  // The store section, with the backup the desktop test made: one column, and
  // its controls as tall as the screen's refresh button.
  const store = await storeRegion(page);
  await expect(store.getByRole("link", { name: "다운로드" })).toHaveCount(1);
  const refresh = await page.getByRole("main").getByRole("button", { name: "새로고침", exact: true }).boundingBox();
  const make = await store.getByRole("button", { name: "백업 만들기", exact: true }).boundingBox();
  const link = await store.getByRole("link", { name: "다운로드" }).boundingBox();
  expect(refresh && make && link).toBeTruthy();
  expect(make!.height).toBeGreaterThanOrEqual(refresh!.height);
  expect(link!.height).toBeGreaterThanOrEqual(refresh!.height);
  const box = await store.boundingBox();
  expect(box!.x).toBeGreaterThanOrEqual(0);
  expect(box!.x + box!.width).toBeLessThanOrEqual(390);
  const wide = await page.getByRole("heading", { name: "진단", exact: true }).evaluate((heading) => {
    const pane = heading.closest(".overflow-y-auto") as HTMLElement;
    return { page: document.documentElement.scrollWidth - window.innerWidth, pane: pane.scrollWidth - pane.clientWidth };
  });
  expect(wide.page).toBeLessThanOrEqual(0);
  expect(wide.pane).toBeLessThanOrEqual(0);
  await storeShot(page, store, "store-mobile");
  await context.close();
});
