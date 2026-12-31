import { expect, test, type Browser } from "@playwright/test";
import { existsSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { screenReply, screenWorld } from "./screen-fixture";
import { daemonFeatures } from "./session-list-fixture";

// How crowded the session screen is: the built app (web/dist) with one made-up
// world (screen-fixture.ts), measured and compared with what is recorded in
// screen-metrics.json. It fails when a number got worse. After a change that
// makes one better, record it, so that it stays:
//
//   EZ_CODE_SCREEN_METRICS_UPDATE=1 pnpm -C web exec playwright test tests/screen-metrics.pw.ts
//
// EZ_CODE_WEB_DIST        another build of the app
// EZ_CODE_SCREEN_SHOTS    a folder for a picture of each screen

const ORIGIN = "http://ez-code.test";
const DIST = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");
const RECORD = new URL("./screen-metrics.json", import.meta.url);
const SHOTS = process.env.EZ_CODE_SCREEN_SHOTS;
/** Fonts differ between machines, and with them the height of a line. */
const PIXELS = 6;

const DESKTOP = { width: 1440, height: 900 };
const PHONE = { width: 390, height: 844 };

type Metrics = { desktop: { listTop: number; sessions: number; approvalPlaces: string[]; controls: number }; phone: { composer: number } };

async function open(browser: Browser, phone: boolean) {
  const world = screenWorld(Date.now(), daemonFeatures());
  const context = await browser.newContext({ viewport: phone ? PHONE : DESKTOP, isMobile: phone, hasTouch: phone, timezoneId: "Asia/Seoul", reducedMotion: "reduce" });
  const page = await context.newPage();
  const unanswered = new Set<string>();
  await page.route("**/*", (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin !== ORIGIN) return route.abort();
    if (/^\/(api|auth)\//.test(url.pathname)) {
      const reply = request.method() === "GET" ? screenReply(world, url) : undefined;
      if (reply !== undefined) return route.fulfill({ json: reply });
      unanswered.add(`${request.method()} ${url.pathname}`);
      return route.fulfill({ status: 404, json: { error: "not in screen-fixture.ts" } });
    }
    const file = join(DIST, url.pathname);
    return route.fulfill({ path: existsSync(file) && statSync(file).isFile() ? file : join(DIST, "index.html") });
  });
  await page.addInitScript((state) => {
    // An open stream that says nothing: the first reads are all there is.
    class QuietEventSource extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 0;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      url: string;
      constructor(path: string | URL) {
        super();
        this.url = String(path);
        window.setTimeout(() => {
          if (this.readyState === QuietEventSource.CLOSED) return;
          this.readyState = QuietEventSource.OPEN;
          const event = new Event("open");
          this.onopen?.(event);
          this.dispatchEvent(event);
        }, 10);
      }
      close() {
        this.readyState = QuietEventSource.CLOSED;
      }
    }
    window.EventSource = QuietEventSource as unknown as typeof EventSource;
    localStorage.setItem("ez-code-ui-v5", JSON.stringify({ version: 1, state }));
  }, {
    theme: "dark", locale: "ko", leftSidebarOpen: !phone, rightSidebarOpen: !phone, rightTab: "git",
    mainView: "session", layout: { left: { tabs: world.tabs, active: world.focus }, focused: "left" },
  });
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  // The session is drawn once its approval can be answered.
  await expect(page.getByRole("button", { name: "이번만 허용" })).toBeVisible({ timeout: 30_000 });
  await page.waitForLoadState("networkidle");
  await page.evaluate(() => document.fonts.ready);
  await page.waitForTimeout(500);
  if (SHOTS) await page.screenshot({ path: join(SHOTS, `screen-${phone ? "phone" : "desktop"}.png`) });
  return { context, page, unanswered };
}

/** Runs in the page. */
function measure() {
  const box = (el: Element) => el.getBoundingClientRect();
  const visible = (el: Element) => {
    const { top, bottom, left, right, width, height } = box(el);
    const { visibility, opacity } = getComputedStyle(el);
    return width > 2 && height > 2 && bottom > 0 && top < innerHeight && right > 0 && left < innerWidth && visibility !== "hidden" && opacity !== "0";
  };
  const scroller = (el: Element | null) => {
    while (el && !(/auto|scroll/.test(getComputedStyle(el).overflowY) && el.clientHeight)) el = el.parentElement;
    return el;
  };

  // A session counts as seen when the middle of its row is.
  const rows = [...document.querySelectorAll("#left-sidebar [data-sidebar-session]")];
  const list = rows.length ? box(scroller(rows[0])!) : null;
  const sessions = rows.filter((row) => {
    const middle = (box(row).top + box(row).bottom) / 2;
    return list && middle > list.top && middle < Math.min(list.bottom, innerHeight);
  }).length;

  // Where one approval is told of. A part of the screen counts once, however
  // often it says so; one that has no name here counts under its landmark.
  const parts: [name: string, selector: string][] = [
    ["세션 줄", "[data-sidebar-session]"], ["왼쪽 상태 칸", "#left-sidebar"], ["탭", "[role=tablist]"], ["승인 카드", "[data-approval-card]"],
    ["명령 카드", "[data-tool-card]"], ["승인 카드", "article"], ["입력창 위 줄", "[data-session-bar]"], ["제목 줄", "[data-session-key]"],
    ["위쪽 줄", "header"], ["아래 메뉴", "nav"],
  ];
  const places = new Set<string>();
  for (const el of document.querySelectorAll("body *")) {
    const own = [...el.childNodes].filter((node) => node.nodeType === Node.TEXT_NODE).map((node) => node.textContent).join(" ");
    const said = [own, el.getAttribute("aria-label"), el.getAttribute("title")].join(" ");
    if (!/승인|응답 필요|이번만/.test(said) || !visible(el)) continue;
    places.add(parts.find(([, selector]) => el.closest(selector))?.[0] ?? `그 밖: ${said.trim().slice(0, 40)}`);
  }

  // The box around the text field, up to the element that draws its border.
  let composer: Element | null | undefined = [...document.querySelectorAll("textarea")].filter(visible).at(-1);
  while (composer && parseFloat(getComputedStyle(composer).borderTopWidth) === 0) composer = composer.parentElement;

  return {
    listTop: list ? Math.round(list.top) : -1,
    sessions,
    approvalPlaces: [...places].sort(),
    controls: [...document.querySelectorAll("button,select,textarea,input,a[href],[role=tab]")].filter(visible).length,
    composer: composer ? Math.round(box(composer).height) : -1,
  };
}

test("the session screen is no more crowded than recorded", async ({ browser }) => {
  if (!existsSync(join(DIST, "index.html"))) throw Error(`No built app in ${DIST}`);
  const [desktop, phone] = [await open(browser, false), await open(browser, true)];
  const { listTop, sessions, approvalPlaces, controls } = await desktop.page.evaluate(measure);
  const { composer } = await phone.page.evaluate(measure);
  const got: Metrics = { desktop: { listTop, sessions, approvalPlaces, controls }, phone: { composer } };
  console.log(JSON.stringify(got, null, 2));
  // A read the fixture does not know shows an error or an empty part, which is not what is measured.
  expect([...desktop.unanswered, ...phone.unanswered], "reads that screen-fixture.ts does not answer").toEqual([]);
  await desktop.context.close();
  await phone.context.close();
  expect(Math.min(listTop, composer), "the list and the composer were found").toBeGreaterThan(0);

  if (process.env.EZ_CODE_SCREEN_METRICS_UPDATE === "1") {
    writeFileSync(RECORD, JSON.stringify(got, null, 2) + "\n");
    return;
  }
  const recorded: Metrics = JSON.parse(readFileSync(RECORD, "utf8"));
  expect.soft(listTop, "where the session list begins").toBeLessThanOrEqual(recorded.desktop.listTop + PIXELS);
  expect.soft(sessions, "sessions seen without scrolling").toBeGreaterThanOrEqual(recorded.desktop.sessions);
  expect.soft(approvalPlaces.filter((place) => !recorded.desktop.approvalPlaces.includes(place)), "new places that tell of one approval").toEqual([]);
  expect.soft(controls, "controls on the screen").toBeLessThanOrEqual(recorded.desktop.controls);
  expect.soft(composer, "height of the composer on a phone").toBeLessThanOrEqual(recorded.phone.composer + PIXELS);
});
