import { expect, test, type Page } from "@playwright/test";
import type { ProgressSummary } from "../src/lib/types";
import { screenWorld, type ScreenWorld } from "./screen-fixture";
import { openScreen } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

// The list of the sidebar in the built app while sessions start and end: that
// a press opens what was under the pointer, that rows lie one below another in
// every frame and what is looked at stays where it is, that the keyboard alone
// is enough, and that long names and menus fit on a phone.
//
// EZ_CODE_SCREEN_SHOTS    a folder for a picture of each screen

const LONG = "여러 팀이 함께 쓰는 아주 긴 이름의 공용 문서와 디자인 자산 저장소 (2026년 하반기 개편판, 보관용 사본 포함) v2";
const UNBROKEN = "shared-documentation-and-design-assets-monorepo-archive-2026h2";

const made = () => screenWorld(Date.now(), daemonFeatures());
const side = (page: Page) => page.locator("#left-sidebar");
const row = (page: Page, key: string) => side(page).locator(`[data-sidebar-session="${key}"]`);
const keys = (page: Page) => side(page).locator("[data-sidebar-session]").evaluateAll((all) => all.map((el) => (el as HTMLElement).dataset.sidebarSession));

/** What the Daemon sends when a session starts to work, or ends. */
function change(world: ScreenWorld, key: string, works: boolean): [string, unknown][] {
  const now = Date.now();
  const session = world.snapshot.sessions.find((s) => s.key === key)!;
  Object.assign(session, { status: works ? "running" : "succeeded", updated: now });
  const summary: ProgressSummary = works
    ? { state: "working", phase: "thinking", started: now, since: now, signal: now }
    : { state: "done", ended: now, since: now, outcome: "succeeded" };
  return [["session", session], ["progress", { key, summary }]];
}

test("a press opens the session that was under the pointer, whatever starts or ends meanwhile", async ({ browser }) => {
  const world = made();
  const { context, page, tell } = await openScreen(browser, world, { ready: "이번만 허용" });
  const aimed = "oc~ses_005";
  const [before, box] = [await keys(page), (await row(page, aimed).boundingBox())!];
  await page.mouse.move(box.x + 90, box.y + box.height / 2);
  // A run takes a session to the top of its Project and gives it a second line.
  await tell(...change(world, "cx~ses_006", true), ...change(world, "ext~ses_002", false));
  await expect(row(page, "cx~ses_006").getByLabel("실행 중")).toBeVisible();
  await page.mouse.down();
  await tell(...change(world, "cc~ses_003", true));
  await expect(row(page, "cc~ses_003").getByLabel("실행 중")).toBeVisible();
  expect(await keys(page)).toEqual(before);
  await page.mouse.up();
  await expect(row(page, aimed).locator("[data-open-session]")).toHaveAttribute("aria-current", "true");
  // The hand is gone, and the list shows how it stands now.
  await page.mouse.move(700, 300);
  await expect.poll(async () => (await keys(page)).slice(0, 4)).toEqual(["oc~ses_001", "cc~ses_003", "cx~ses_006", "ext~ses_002"]);
  await context.close();
});

interface Frame {
  top: number;
  bottom: number;
  /** Where the last row ends. */
  end: number;
  rows: { index: number; key: string; top: number; bottom: number; drawn: number }[];
}
type Watching = { ezFrames: Frame[]; ezWatch: number };

/** Notes from now on in every frame where the rows are. */
const watch = (page: Page) => page.evaluate(() => {
  const list = document.querySelector("#left-sidebar [data-index]")!.parentElement!.parentElement!;
  const w = window as unknown as Watching;
  w.ezFrames = [];
  const look = () => {
    const { top, bottom } = list.getBoundingClientRect();
    const rows = [...list.querySelectorAll<HTMLElement>("[data-index]")].map((el) => {
      const at = el.getBoundingClientRect();
      const inside = el.querySelector<HTMLElement>("[data-sidebar-session]") ?? (el.firstElementChild as HTMLElement);
      return { index: Number(el.dataset.index), key: inside.dataset.sidebarSession ?? el.textContent!, top: at.top, bottom: at.bottom, drawn: Math.max(inside.offsetHeight, inside.scrollHeight) };
    });
    w.ezFrames.push({ top, bottom, end: list.firstElementChild!.getBoundingClientRect().bottom, rows });
    w.ezWatch = requestAnimationFrame(look);
  };
  look();
});
const watched = (page: Page) => page.evaluate(() => {
  const w = window as unknown as Watching;
  cancelAnimationFrame(w.ezWatch);
  return w.ezFrames;
});

test("rows lie one below another in every frame, and what is looked at stays where it is", async ({ browser }) => {
  const world = made();
  const { context, page, tell } = await openScreen(browser, world, { ready: "이번만 허용" });
  await page.setViewportSize({ width: 1440, height: 620 });
  const looked = "oc~ses_012";
  // Scrolled so far that the sessions which start and end are above.
  await side(page).locator("[data-index]").first().evaluate((el) => { el.parentElement!.parentElement!.scrollTop = 420; });
  await expect(row(page, looked)).toBeInViewport();
  await page.waitForTimeout(100);
  await watch(page);
  const above = ["cx~ses_006", "oc~ses_005", "oc~ses_010", "oc~ses_009"];
  for (const works of [true, false, true]) {
    for (const key of above) {
      await tell(...change(world, key, works));
      await page.waitForTimeout(60);
    }
  }
  await page.waitForTimeout(400);
  const frames = await watched(page);
  expect(frames.length, "frames looked at").toBeGreaterThan(20);
  const heights = new Set(frames.map((f) => Math.round(f.rows.reduce((sum, r) => sum + r.bottom - r.top, 0))));
  expect(heights.size, "the rows above changed").toBeGreaterThan(1);
  for (const { rows, top, bottom, end } of frames) {
    rows.forEach((r, i) => {
      expect(r.drawn, `${r.key} fits in its place`).toBeLessThanOrEqual(r.bottom - r.top + 0.5);
      if (!i) return;
      expect(r.index).toBe(rows[i - 1].index + 1);
      expect(Math.abs(r.top - rows[i - 1].bottom), `between ${rows[i - 1].key} and ${r.key}`).toBeLessThan(0.5);
    });
    expect(rows[0].top, "nothing is missing at the top").toBeLessThanOrEqual(top + 0.5);
    expect(rows.at(-1)!.bottom, "nor at the bottom").toBeGreaterThanOrEqual(Math.min(bottom, end) - 0.5);
  }
  const places = frames.map(({ rows }) => rows.find((r) => r.key === looked)!.top);
  expect(Math.max(...places) - Math.min(...places), "how far the row that is looked at moved").toBeLessThan(0.5);
  await context.close();
});

test("an open menu keeps its entries under the pointer, whatever ends meanwhile", async ({ browser }) => {
  const world = made();
  const { context, page, tell } = await openScreen(browser, world, { ready: "이번만 허용" });
  const entry = (id: string) => page.locator(`[data-menu-id="${id}"]`);
  const places = async () => Object.fromEntries(await Promise.all(["rename", "fork", "collab", "copy-id", "archive", "delete"].map(async (id) => [id, (await entry(id).boundingBox())!.y])));
  await page.getByRole("button", { name: "세션 메뉴" }).click();
  await expect(entry("archive")).toContainText("실행 중에는 보관할 수 없습니다");
  // As far down as it goes: what takes less room now would pull every entry along.
  await page.getByRole("menu").evaluate((menu) => { menu.scrollTop = menu.scrollHeight; });
  await entry("collab").click();
  await expect(entry("collab-handoff")).toBeVisible();
  const before = await places();
  const session = world.snapshot.sessions.find((s) => s.key === world.focus)!;
  session.attention = { known: true, permissions: 0, questions: 0 };
  await tell(...change(world, world.focus, false));
  for (const id of ["fork", "archive", "delete"]) await expect(entry(id)).toBeEnabled();
  expect(await places()).toEqual(before);
  await expect(entry("archive")).not.toContainText("실행 중에는");
  await entry("collab-handoff").click();
  await expect(page.getByRole("dialog", { name: "다른 Provider와 협업" })).toBeVisible();
  await context.close();
});

test("a menu is gone once an entry is chosen, and opened again it says how things stand now", async ({ browser }) => {
  const { context, page } = await openScreen(browser, made(), { ready: "이번만 허용", motion: true });
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
  await expect(page.locator('[role="main"] [data-open-session]').first()).toBeVisible();
  // Chosen before the animation that opens the menu has begun, which no hand
  // can do each time: all of it happens here between two frames.
  const said = await page.evaluate(async () => {
    const row = document.querySelector('[role="main"] [data-open-session]')!;
    const at = row.getBoundingClientRect();
    const menu = () => document.querySelector('[role="menu"]');
    const until = async (there: () => boolean) => {
      for (let i = 0; i < 200 && !there(); i++) await null;
    };
    const open = async () => {
      row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, button: 2, clientX: at.left + 60, clientY: at.top + 10 }));
      await until(() => menu()?.getAttribute("data-state") === "open" && getComputedStyle(menu()!).animationName === "ez-pop-in");
      return menu()?.querySelector<HTMLElement>('[data-menu-id="pin"]');
    };
    const pin = await open();
    const first = pin?.textContent;
    pin?.click();
    await until(() => !menu());
    const left = menu()?.getAttribute("data-state") ?? "gone";
    return [first, left, (await open())?.textContent];
  });
  expect(said).toEqual(["고정 해제", "gone", "상단 고정"]);
  await context.close();
});

test("the keyboard alone folds a Project, starts a session, opens a menu and searches", async ({ browser }) => {
  const { context, page } = await openScreen(browser, made(), { ready: "이번만 허용" });
  const focused = () => page.evaluate(() => {
    const el = document.activeElement as HTMLElement;
    return { name: el.getAttribute("aria-label") || el.dataset.openSession || el.textContent!.trim(), seen: getComputedStyle(el).opacity };
  });
  const tab = async (name: string) => {
    await page.keyboard.press("Tab");
    // What only shows under the mouse shows as well when the keyboard gets there.
    expect(await focused()).toEqual({ name, seen: "1" });
  };
  await side(page).getByRole("button", { name: "프로젝트 등록" }).focus();
  await tab("oc~ses_001");
  await tab("결제 재시도 간격을 지수 백오프로 바꾸기 메뉴");
  await tab("결제 서비스");
  await page.keyboard.press("Enter");
  await expect(row(page, "ext~ses_002")).toHaveCount(0);
  expect((await focused()).name).toBe("결제 서비스5");
  await page.keyboard.press("Enter");
  await expect(row(page, "ext~ses_002")).toBeVisible();
  await tab("결제 서비스 새 세션");
  await tab("결제 서비스 메뉴");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("menu", { name: "결제 서비스" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "새 세션" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
  expect((await focused()).name).toBe("결제 서비스 메뉴");
  await tab("ext~ses_002");
  await page.keyboard.press("Enter");
  await expect(row(page, "ext~ses_002").locator("[data-open-session]")).toHaveAttribute("aria-current", "true");

  await side(page).getByRole("button", { name: "찾기", exact: true }).focus();
  await page.keyboard.press("Enter");
  await page.keyboard.type("passkey");
  await expect.poll(() => keys(page)).toEqual(["ext~ses_013"]);
  await page.keyboard.press("Escape");
  expect((await focused()).name).toBe("찾기");
  await expect.poll(async () => (await keys(page)).length).toBeGreaterThan(5);
  await context.close();
});

test("long names leave the menus of the rows in reach on a phone, and the menus fit on its screen", async ({ browser }) => {
  const world = made();
  Object.assign(world.snapshot.projects[0], { name: LONG });
  Object.assign(world.snapshot.projects[1], { name: UNBROKEN });
  Object.assign(world.snapshot.sessions[1], { title: `${LONG} ${LONG}` });
  Object.assign(world.snapshot.sessions[2], { title: UNBROKEN + UNBROKEN });
  // A sub-agent, which has a button of its own beside the dot of its parent.
  world.snapshot.sessions.push({ ...world.snapshot.sessions[2], key: "cc~ses_099", native: "ses_099", parentNative: "ses_003", title: LONG });
  const { context, page, shot } = await openScreen(browser, world, { phone: true, ready: "이번만 허용" });
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션" }).tap();
  const drawer = page.getByRole("dialog", { name: "프로젝트와 세션" });
  await drawer.getByRole("button", { name: "서브에이전트 1개 펼치기" }).tap();
  await expect(drawer.locator("[data-sidebar-session='cc~ses_099']")).toBeVisible();
  await shot("sidebar-long");
  const list = drawer.locator("[data-index]").first().locator("xpath=../..");
  const wrong = await list.evaluate((root) => {
    const frame = root.getBoundingClientRect();
    return [...root.querySelectorAll("button")].flatMap((b) => {
      const { left, right, top, bottom, width, height } = b.getBoundingClientRect();
      const name = b.getAttribute("aria-label") ?? b.textContent!;
      if (left < frame.left - 0.5 || right > frame.right + 0.5) return [`${name.slice(0, 30)}: outside the list`];
      if (width < 44 || height < 44) return [`${name.slice(0, 30)}: ${width}x${height}`];
      const [x, y] = [(left + right) / 2, (top + bottom) / 2];
      const shown = y > frame.top && y < frame.bottom;
      return shown && !b.contains(document.elementFromPoint(x, y)) ? [`${name.slice(0, 30)}: covered`] : [];
    });
  });
  expect(wrong).toEqual([]);
  expect(await list.evaluate((el) => el.scrollWidth - el.clientWidth), "the list scrolls sideways").toBeLessThanOrEqual(0);

  // Everything of a menu can be reached: it is on the screen, and scrolls when that is too low.
  const fits = async () => {
    const menu = page.getByRole("menu").first();
    const { x, y, width, height } = (await menu.boundingBox())!;
    expect(Math.min(x, y)).toBeGreaterThanOrEqual(0);
    expect(x + width).toBeLessThanOrEqual(390);
    expect(y + height).toBeLessThanOrEqual(844);
    const low = await menu.getByRole("menuitem").evaluateAll((all) => all.map((el) => el.getBoundingClientRect().height).filter((h) => h < 36));
    expect(low, "items a finger can hit").toEqual([]);
    const last = menu.getByRole("menuitem").last();
    await last.scrollIntoViewIfNeeded();
    await expect(last).toBeInViewport({ ratio: 1 });
  };
  await drawer.locator("[data-sidebar-session='cc~ses_003'] [data-row-menu]").tap();
  await expect(page.getByRole("menu").first()).toBeVisible();
  await fits();
  await shot("session-menu");
  for (const name of ["작업 경로", "협업", "작업"]) {
    const fold = page.getByRole("menuitem", { name, exact: true });
    await fold.scrollIntoViewIfNeeded();
    await fold.tap();
    await expect(fold).toHaveAttribute("aria-expanded", "true");
    await fits();
  }
  await context.close();
});
