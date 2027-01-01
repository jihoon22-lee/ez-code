// The built app (web/dist) with a made-up world in it (screen-fixture.ts), for
// specs that look at whole screens.
import { expect, type Browser, type Request } from "@playwright/test";
import { existsSync, statSync } from "node:fs";
import { join, resolve } from "node:path";
import { screenReply, type ScreenWorld } from "./screen-fixture";

export const ORIGIN = "http://ez-code.test";
/** EZ_CODE_WEB_DIST names another build of the app. */
const DIST = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");
/** EZ_CODE_SCREEN_SHOTS names a folder for pictures of the screens. */
const SHOTS = process.env.EZ_CODE_SCREEN_SHOTS;

export const DESKTOP = { width: 1440, height: 900 };
export const PHONE = { width: 390, height: 844 };

type Teller = { ezTell(events: [kind: string, data: string][]): void };

export async function openScreen(browser: Browser, world: ScreenWorld, { phone = false, theme = "dark", motion = false, at = "/", ready, reply }: {
  phone?: boolean;
  theme?: "dark" | "light";
  /** With the animations of the app. */
  motion?: boolean;
  /** The address that is opened. "/" shows the focus session, which the browser had last. */
  at?: string;
  /** A button that is there once the screen is drawn. */
  ready: string;
  /** Answers a request before the world does; with a Response where its status or a header counts. */
  reply?: (request: Request, url: URL) => unknown;
}) {
  if (!existsSync(join(DIST, "index.html"))) throw Error(`No built app in ${DIST}`);
  // Firefox has no mobile mode: there it is a narrow window with touch.
  const isMobile = phone && browser.browserType().name() !== "firefox";
  const context = await browser.newContext({ viewport: phone ? PHONE : DESKTOP, isMobile, hasTouch: phone, timezoneId: "Asia/Seoul", reducedMotion: motion ? "no-preference" : "reduce" });
  const page = await context.newPage();
  const unanswered = new Set<string>();
  await page.route("**/*", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin !== ORIGIN) return route.abort();
    if (/^\/(api|auth)\//.test(url.pathname)) {
      const json = reply?.(request, url) ?? (request.method() === "GET" ? screenReply(world, url) : undefined);
      if (json instanceof Response) return route.fulfill({ status: json.status, headers: Object.fromEntries(json.headers), body: await json.text() });
      if (json !== undefined) return route.fulfill({ json });
      unanswered.add(`${request.method()} ${url.pathname}`);
      return route.fulfill({ status: 404, json: { error: "not in screen-fixture.ts" } });
    }
    const file = join(DIST, url.pathname);
    return route.fulfill({ path: existsSync(file) && statSync(file).isFile() ? file : join(DIST, "index.html") });
  });
  await page.addInitScript(({ state, epoch }) => {
    // An open stream that says nothing but what a spec tells it to (tell):
    // the first reads are all there is.
    let serial = 1;
    const open = new Set<EventTarget>();
    (window as unknown as Teller).ezTell = (events) => {
      for (const [kind, data] of events) {
        const id = `${epoch}:${++serial}`;
        for (const stream of open) stream.dispatchEvent(new MessageEvent(kind, { data, lastEventId: id }));
      }
    };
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
          open.add(this);
          const event = new Event("open");
          this.onopen?.(event);
          this.dispatchEvent(event);
        }, 10);
      }
      close() {
        this.readyState = QuietEventSource.CLOSED;
        open.delete(this);
      }
    }
    window.EventSource = QuietEventSource as unknown as typeof EventSource;
    localStorage.setItem("ez-code-ui-v5", JSON.stringify({ version: 1, state }));
  }, {
    epoch: world.snapshot.epoch,
    state: {
      theme, locale: "ko", leftSidebarOpen: !phone, rightSidebarOpen: !phone, rightTab: "git",
      mainView: "session", layout: { left: { tabs: world.tabs, active: world.focus }, focused: "left" },
    },
  });
  await page.goto(ORIGIN + at, { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("button", { name: ready })).toBeVisible({ timeout: 30_000 });
  await page.waitForLoadState("networkidle");
  await page.evaluate(() => document.fonts.ready);
  await page.waitForTimeout(500);
  const shot = async (name: string) => {
    if (SHOTS) await page.screenshot({ path: join(SHOTS, `${name}-${phone ? "phone" : "desktop"}${theme === "light" ? "-light" : ""}.png`) });
  };
  /** Events of the Daemon's stream, all in one go: [kind, data]. */
  const tell = (...events: [kind: string, data: unknown][]) =>
    page.evaluate((events) => (window as unknown as Teller).ezTell(events), events.map(([kind, data]) => [kind, JSON.stringify(data)] as [string, string]));
  return { context, page, unanswered, shot, tell };
}
