import { expect, test, type Locator, type Page, type Route } from "@playwright/test";
import { existsSync, statSync } from "node:fs";
import { join, resolve } from "node:path";

// Phone layout, touch targets, focus and readable text of the built bundle.
// The app is the bundle served from disk and the Daemon is this file: two
// Projects (one with a Git Worktree on a very long branch), a few sessions
// with tabs open, and POSTs that fail (a failed send is how a toast shows).
// Chromium and WebKit run it; nothing here needs a Daemon or a model.

const ORIGIN = "http://ez-code.test";
const LONG_BRANCH = "feature/" + "very-long-branch-name-that-goes-on-".repeat(4) + "end";
const PHONE = { width: 390, height: 844 };
const EPOCH = "mobile-epoch";

const sessions = ["alpha", "beta", "gamma"].map((name, index) => ({
  key: "s-" + name, native: "native-" + name, project: "p-atlas", workspace: "w-atlas", provider: "prov",
  model: "demo/demo", agent: "build", title: "Session " + name, updated: 1000 + index, status: "idle",
  attention: { known: true, permissions: 0, questions: 0 },
}));

async function serve(page: Page) {
  const dist = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");
  if (!existsSync(join(dist, "index.html"))) throw Error(`No built app in ${dist}`);
  const state = {
    epoch: "mobile-generation", revision: 0, cloneRoot: "/fixture", features: [],
    projects: [
      {
        id: "p-atlas", name: "Atlas API", directory: "/fixture/atlas", order: 0, favorite: false,
        workspaces: [
          { id: "w-atlas", directory: "/fixture/atlas", host: "local", primary: true, branch: "main" },
          { id: "w-long", directory: "/fixture/atlas-worktree", host: "local", branch: LONG_BRANCH },
        ],
      },
      {
        id: "p-mobile", name: "Mobile Client", directory: "/fixture/mobile", order: 1, favorite: false,
        workspaces: [{ id: "w-mobile", directory: "/fixture/mobile", host: "local", primary: true }],
      },
    ],
    providers: [{
      id: "prov", name: "Fixture", version: "fixture", lifecycle: "running", epoch: EPOCH,
      models: ["demo/demo"], agents: ["build"], health: { api: true, stream: true, process: true },
    }],
    sessions,
  };
  const api = (route: Route, url: URL) => {
    const path = url.pathname;
    if (path === "/api/state") return route.fulfill({ json: state });
    if (path.endsWith("/messages")) return route.fulfill({ json: { epoch: EPOCH, revision: 0, messages: [] } });
    if (path === "/api/attention" || path === "/api/tasks" || path.endsWith("/execution") || path.endsWith("/queue")) {
      return route.fulfill({ json: { items: [], revision: 0 } });
    }
    if (route.request().method() !== "GET") return route.fulfill({ status: 503, body: "fixture" });
    return route.fulfill({ status: 404, body: "fixture" });
  };
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== ORIGIN) return route.abort();
    if (url.pathname.startsWith("/api/")) return api(route, url);
    const file = join(dist, url.pathname);
    return route.fulfill({ path: existsSync(file) && statSync(file).isFile() ? file : join(dist, "index.html") });
  });
  await page.addInitScript((keys) => {
    class QuietEventSource extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 0;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      constructor(public url: string | URL) {
        super();
        window.setTimeout(() => {
          if (this.readyState === 2) return;
          this.readyState = 1;
          const event = new Event("open");
          this.onopen?.(event);
          this.dispatchEvent(event);
        }, 20);
      }
      close() {
        this.readyState = 2;
      }
    }
    window.EventSource = QuietEventSource as unknown as typeof EventSource;
    if (!localStorage.getItem("ez-code-ui-v5") && !localStorage.getItem("ez-code-ui-v4")) {
      localStorage.setItem("ez-code-ui-v4", JSON.stringify({
        version: 0, state: { mainView: "session", openTabs: keys, activeSessionLeft: keys[0], focusedPane: "left" },
      }));
    }
  }, sessions.map((s) => s.key));
}

async function open(page: Page, size = PHONE) {
  await page.setViewportSize(size);
  await serve(page);
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await expect(page.locator("textarea").first()).toBeVisible({ timeout: 30_000 });
}

const nav = (page: Page, label: string) => page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: label });

/** Where focus is, for a failure message. */
const activeLabel = (page: Page) =>
  page.evaluate(() => {
    const el = document.activeElement;
    return el ? `${el.tagName.toLowerCase()}${el.getAttribute("aria-label") ? `[${el.getAttribute("aria-label")}]` : ""}: ${(el.textContent ?? "").trim().slice(0, 30)}` : "none";
  });

async function focusStaysIn(page: Page, dialog: Locator, shift: boolean) {
  // More presses than the dialog has stops, so a leak shows on any of them.
  for (let press = 0; press < 40; press++) {
    await page.keyboard.press(shift ? "Shift+Tab" : "Tab");
    const inside = await dialog.evaluate((node) => node.contains(document.activeElement));
    expect(inside, `${shift ? "Shift+" : ""}Tab press ${press + 1} left the dialog for ${await activeLabel(page)}`).toBe(true);
  }
}

test("휴대폰의 서랍과 도구 시트는 포커스를 가두고, Escape로 닫으면 포커스가 연 버튼으로 돌아온다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
  await open(page);

  await nav(page, "세션").click();
  const drawer = page.getByRole("dialog", { name: "프로젝트와 세션" });
  await expect(drawer).toBeVisible();
  await focusStaysIn(page, drawer, false);
  await focusStaysIn(page, drawer, true);
  await page.keyboard.press("Escape");
  await expect(drawer).toBeHidden();
  await expect(nav(page, "세션")).toBeFocused();

  await nav(page, "변경").click();
  const sheet = page.getByRole("dialog", { name: "작업 경로 도구" });
  await expect(sheet).toBeVisible();
  await focusStaysIn(page, sheet, false);
  await focusStaysIn(page, sheet, true);
  await page.keyboard.press("Escape");
  await expect(sheet).toBeHidden();
  await expect(nav(page, "변경")).toBeFocused();
});

