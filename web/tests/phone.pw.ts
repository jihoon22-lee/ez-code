// The session screen on a phone, in the built app: one line has the name of the
// tab, the way to the others and the menu. What was chosen in a menu may show
// another conversation: the focus goes on in the line that is there then.
import { expect, test, type Browser, type Locator, type Page } from "@playwright/test";
import { allTabs, type PaneLayout } from "../src/lib/pane-layout";
import { screenReply, screenWorld, type ScreenWorld } from "./screen-fixture";
import { DESKTOP, openScreen, PHONE } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

test.describe.configure({ mode: "parallel" });

const world = () => screenWorld(Date.now(), daemonFeatures());
const named = (w: ScreenWorld, key: string) => w.snapshot.sessions.find((s) => s.key === key)!;

/** Every session has the conversation of the world. */
const open = (browser: Browser, w: ScreenWorld, options: Partial<Parameters<typeof openScreen>[2]> = {}) =>
  openScreen(browser, w, {
    phone: true, ready: "메시지 보내기", ...options,
    reply: (request, url) => {
      const told = options.reply?.(request, url);
      if (told !== undefined || request.method() !== "GET") return told;
      const path = decodeURIComponent(url.pathname);
      const key = /^\/api\/sessions\/([^/]+)\//.exec(path)?.[1];
      return key && key !== w.focus ? screenReply(w, new URL(path.replace(key, w.focus) + url.search, url)) : undefined;
    },
  });

const line = (page: Page) => page.locator("[data-session-title]");
const name = (page: Page) => line(page).locator("[data-open-session]");
const tabs = (page: Page) => page.locator("[data-phone-tabs]");
const menu = (page: Page) => page.locator("[data-session-menu]");
const entry = (page: Page, id: string) => page.locator(`[data-menu-id="${id}"]`);
const nav = (page: Page, label: string) => page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: label });
const layout = (page: Page) =>
  page.evaluate(() => (JSON.parse(localStorage.getItem("ez-code-ui-v5")!) as { state: { layout: PaneLayout } }).state.layout);
const openTabs = async (page: Page) => allTabs(await layout(page));
const box = async (of: Locator) => (await of.boundingBox())!;

/** Opens the menu of a button with the keyboard and chooses an entry. */
async function byKeyboard(page: Page, button: Locator, id: string) {
  await button.focus();
  await page.keyboard.press("Enter");
  await expect(entry(page, id)).toBeVisible();
  for (let press = 0; press < 30 && !(await entry(page, id).evaluate((el) => el === document.activeElement)); press++) await page.keyboard.press("ArrowDown");
  await expect(entry(page, id)).toBeFocused();
  await page.keyboard.press("Enter");
}

test("탭을 고르고 닫고 이름을 바꾸는 일이 한 줄에 있고, 초점이 다음 대화의 같은 버튼으로 이어진다", async ({ browser }) => {
  const w = world();
  const [first, second, third] = w.tabs;
  const renamed: unknown[] = [];
  const { page, tell } = await open(browser, w, {
    reply: (request) => {
      if (!request.url().endsWith("/manage")) return undefined;
      renamed.push(request.postDataJSON());
      return new Response(null, { status: 204 });
    },
  });
  await expect(page.getByRole("tablist")).toHaveCount(0);
  await expect(name(page)).toHaveText(named(w, first).title);
  await expect(tabs(page)).toHaveText("탭 3");
  const [at, header] = [await box(line(page)), await box(page.locator("header"))];
  expect(at.height).toBe(44);
  expect(at.y).toBeCloseTo(header.y + header.height, 0);

  await tabs(page).tap();
  await expect(page.locator('[role^="menuitem"]')).toHaveCount(5);
  await expect(entry(page, `tab-${first}`)).toHaveAttribute("aria-current", "true");
  await expect(entry(page, `tab-${first}`)).toContainText("응답 필요 1건");
  await entry(page, `tab-${second}`).tap();
  await expect(name(page)).toHaveText(named(w, second).title);

  await byKeyboard(page, tabs(page), `tab-${third}`);
  await expect(name(page)).toHaveText(named(w, third).title);
  await expect(tabs(page)).toBeFocused();

  await byKeyboard(page, menu(page), "close");
  await expect(tabs(page)).toHaveText("탭 2");
  await expect(menu(page)).toBeFocused();
  expect(await openTabs(page)).toEqual([first, second]);

  await menu(page).tap();
  await entry(page, "rename").tap();
  const field = page.getByRole("textbox", { name: "세션 이름" });
  await expect(field).toBeFocused();
  await field.fill("웹훅 시간 초과");
  await page.keyboard.press("Enter");
  await expect(field).toHaveCount(0);
  expect(renamed).toMatchObject([{ action: "rename", title: "웹훅 시간 초과" }]);
  await tell(["session", { ...named(w, second), title: "웹훅 시간 초과" }]);
  await expect(name(page)).toHaveText("웹훅 시간 초과");
  await expect(menu(page)).toBeFocused();

  // The name leads to the session in the list, which a phone has in the drawer.
  await name(page).tap();
  await expect(page.getByRole("dialog", { name: "프로젝트와 세션" }).locator(`[data-sidebar-session="${second}"]`)).toBeVisible();
  await page.keyboard.press("Escape");

  await tabs(page).tap();
  await entry(page, "close-all").tap();
  await expect(page.getByRole("heading", { name: "전체 프로젝트" })).toBeVisible();
  expect(await openTabs(page)).toEqual([]);
});

test("넓은 화면에서 둘로 나눈 탭을 휴대폰에서도 모두 보고, 다른 탭을 닫으면 한 패널이 된다", async ({ browser }) => {
  const w = world();
  const [first, second, third] = w.tabs;
  const { page } = await open(browser, w, { phone: false });
  await page.getByRole("button", { name: "옆으로 분할" }).click();
  await expect(page.getByRole("group", { name: "오른쪽 세션 패널" })).toBeVisible();
  const split = await layout(page);
  expect(split.right!.tabs).toHaveLength(1);

  await page.setViewportSize(PHONE);
  await expect(tabs(page)).toHaveText("탭 3");
  await tabs(page).click();
  for (const key of w.tabs) await expect(entry(page, `tab-${key}`)).toBeVisible();
  const other = [first, second, third].find((key) => key !== split[split.focused]!.active && split[split.focused]!.tabs.includes(key) === false)!;
  await entry(page, `tab-${other}`).click();
  await expect(name(page)).toHaveText(named(w, other).title);

  // Back on a wide screen both panes are there, with the tab chosen here in front.
  await page.setViewportSize(DESKTOP);
  await expect(page.locator("[data-pane]")).toHaveCount(2);
  await expect(page.locator(`[role=tab][aria-selected=true]`).filter({ hasText: named(w, other).title.slice(0, 8) })).toBeVisible();

  await page.setViewportSize(PHONE);
  await tabs(page).click();
  await entry(page, "close-others").click();
  await expect(tabs(page)).toHaveCount(0);
  await expect(name(page)).toHaveText(named(w, other).title);
  expect(await layout(page)).toMatchObject({ left: { tabs: [other], active: other }, right: null });
  await page.setViewportSize(DESKTOP);
  await expect(page.getByRole("group", { name: "세션 패널", exact: true })).toBeVisible();
});

test("긴 제목은 줄을 넘지 않고, 탭이 하나면 탭 버튼이 없다", async ({ browser }) => {
  const w = world();
  w.tabs = [w.focus];
  named(w, w.focus).title = "결제 재시도 간격을 지수 백오프로 바꾸고 ".repeat(6).trim();
  const { page, tell } = await open(browser, w);
  await expect(tabs(page)).toHaveCount(0);
  const fits = () => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth);
  expect(await fits()).toBe(true);
  const [title, more] = [await box(name(page)), await box(menu(page))];
  expect(title.x + title.width).toBeLessThanOrEqual(more.x);
  expect(more.x + more.width).toBeLessThanOrEqual(PHONE.width);
  // The menu has the whole name, and where the session works.
  await menu(page).tap();
  await expect(page.getByRole("menu")).toContainText(named(w, w.focus).title);
  await expect(page.getByRole("menu")).toContainText("결제 서비스 / feat/retry-policy");
  await page.keyboard.press("Escape");

  // A session that is removed goes with its tab.
  await tell(["remove", w.focus]);
  await expect(line(page)).toHaveCount(0);
});

test("맡은 작업은 메뉴에, 바뀐 파일의 수는 아래 메뉴에 있고, 줄마다 할 일은 ⋯에 있다", async ({ browser }) => {
  const w = world();
  const { page } = await open(browser, w);
  await expect(page.locator("[data-session-task], [data-change-chip]")).toHaveCount(0);
  await menu(page).tap();
  await expect(entry(page, "task-1")).toHaveText(/^#1 결제 재시도 간격 개선진행 중 · 완료 조건 4개 중 2개 충족$/);
  await page.keyboard.press("Escape");

  await expect(nav(page, "변경")).toHaveText(/^변경 2/);
  await expect(nav(page, "변경")).toHaveAccessibleName("변경 커밋하지 않은 파일 2개");
  await nav(page, "변경").tap();
  const sheet = page.getByRole("dialog", { name: "작업 경로 도구" });
  await expect(sheet.getByTitle("스테이징", { exact: true })).toHaveCount(2);
  for (const hidden of await sheet.getByTitle(/^(스테이징|변경 되돌리기)$/).all()) await expect(hidden).toBeHidden();
  const row = sheet.getByRole("button", { name: "internal/payment/retry.go 메뉴" });
  expect(await box(row)).toMatchObject({ width: 44, height: 44 });
  await row.tap();
  await expect(page.getByRole("menuitem", { name: "스테이징" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "변경 되돌리기" })).toBeVisible();
});

test("입력창은 120px을 넘지 않고, 글자판이 올라와도 승인 카드와 함께 보인다", async ({ browser }) => {
  const w = world();
  const { page } = await open(browser, w);
  const field = page.locator("textarea");
  /** The box the field and its buttons are in. */
  const composer = field.locator("xpath=ancestor::*[.//button[@aria-label='메시지에 추가']][1]");
  const send = page.getByRole("button", { name: "메시지 보내기" });
  const allow = page.getByRole("button", { name: "이번만 허용" });
  const inView = async (of: Locator, height: number) => {
    const { y, height: tall } = await box(of);
    return y >= 88 && y + tall <= height;
  };
  expect((await box(composer)).height).toBeLessThanOrEqual(120);

  // The keyboard takes the lower part of the screen; the app gets what is left.
  // On a slow phone the card is below the view for some frames until the
  // conversation is at its end again. It is not made anew for that: what the
  // user opened in it would be closed.
  const low = { width: PHONE.width, height: 480 };
  const card = (await page.locator("[data-approval-card]").elementHandle())!;
  const phone = await page.context().newCDPSession(page);
  await phone.send("Emulation.setCPUThrottlingRate", { rate: 6 });
  await field.tap();
  await page.setViewportSize(low);
  await expect(field).toBeFocused();
  await expect.poll(() => inView(allow, low.height)).toBe(true);
  expect(await inView(composer, low.height)).toBe(true);
  expect(await card.evaluate((el) => el.isConnected)).toBe(true);
  await phone.send("Emulation.setCPUThrottlingRate", { rate: 1 });

  // A long text scrolls in the field. What sends it stays where it can be pressed.
  await field.fill(Array.from({ length: 40 }, (_, i) => `${i + 1}번째 줄입니다.`).join("\n"));
  await expect.poll(async () => (await box(field)).height).toBeGreaterThan(100);
  expect((await box(field)).height).toBeLessThanOrEqual(220);
  expect(await inView(send, low.height)).toBe(true);
  await field.fill("");
  await expect.poll(async () => (await box(composer)).height).toBeLessThanOrEqual(120);
  await expect.poll(() => inView(allow, low.height)).toBe(true);
});

test("넓은 화면에서는 줄마다 할 일이 마우스나 초점이 있을 때 나온다", async ({ browser }) => {
  const { page } = await open(browser, world(), { phone: false });
  const stage = page.getByTitle("스테이징", { exact: true }).first();
  const word = page.getByText("modified", { exact: true });
  const shows = (of: Locator) => of.evaluate((el) => getComputedStyle(el).opacity === "1" && getComputedStyle(el).visibility === "visible");
  await expect.poll(() => shows(stage)).toBe(false);
  expect(await shows(word)).toBe(true);
  await page.getByText("internal/payment/retry.go", { exact: true }).last().hover();
  await expect.poll(() => shows(stage)).toBe(true);
  expect(await shows(word)).toBe(false);
  await page.mouse.move(5, 5);
  await expect.poll(() => shows(stage)).toBe(false);
  await page.getByText("internal/payment/retry.go", { exact: true }).last().focus();
  await page.keyboard.press("Tab");
  await expect(page.getByTitle("변경 되돌리기").first()).toBeFocused();
  await expect.poll(() => shows(stage)).toBe(true);
  await page.keyboard.press("Tab");
  await expect(stage).toBeFocused();
});
