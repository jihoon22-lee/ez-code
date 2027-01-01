import { expect, test, type Locator, type Page, type Route } from "@playwright/test";
import { existsSync, statSync } from "node:fs";
import { join, resolve } from "node:path";
import { endSearch, listSearch, searchList } from "./sidebar-page";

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
          { id: "w-atlas", directory: "/fixture/atlas", host: "local", branch: "main" },
          { id: "w-long", directory: "/fixture/atlas-worktree", host: "local", branch: LONG_BRANCH },
        ],
      },
      {
        id: "p-mobile", name: "Mobile Client", directory: "/fixture/mobile", order: 1, favorite: false,
        workspaces: [{ id: "w-mobile", directory: "/fixture/mobile", host: "local" }],
      },
    ],
    providers: [{
      id: "prov", name: "Fixture", version: "fixture", lifecycle: "running", epoch: EPOCH,
      models: ["demo/demo"], agents: ["build"], health: { api: true, stream: true, process: true }, capabilities: { reasons: {} },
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

interface HitOverlap {
  a: string;
  b: string;
  width: number;
  height: number;
}

/**
 * The areas a finger can land on in `scope`, and which of them overlap. A
 * control marked touch-hit takes a touch in a 44×44 area around it (an
 * invisible layer, ::after); every other control takes it where it is drawn.
 * Two controls whose areas overlap, where at least one has the wider area and
 * neither holds the other, are an ambiguity: the one drawn later gets the touch.
 */
async function hitOverlaps(page: Page, scope = "body"): Promise<HitOverlap[]> {
  return page.evaluate((scopeSelector) => {
    const root = document.querySelector(scopeSelector);
    if (!root) throw Error("no " + scopeSelector);
    const INTERACTIVE =
      'button, a[href], input:not([type="hidden"]), select, textarea, summary, [role="tab"], [role="button"], [role="menuitem"], [role="switch"], [role="checkbox"], [role="radio"], [tabindex]:not([tabindex="-1"])';
    const name = (el: Element) =>
      `${el.tagName.toLowerCase()}${el.getAttribute("aria-label") ? `[${el.getAttribute("aria-label")}]` : ""}${el.getAttribute("title") ? `{${el.getAttribute("title")}}` : ""}"${(el.textContent ?? "").trim().slice(0, 20)}"`;
    const items: { el: Element; left: number; top: number; right: number; bottom: number; wide: boolean }[] = [];
    for (const el of Array.from(root.querySelectorAll(INTERACTIVE))) {
      if (el.closest("[inert], [hidden], [aria-hidden='true']")) continue;
      // Another layer (a dialog) over the scope has its own scan.
      if (scopeSelector === "body" && el.closest('[role="dialog"]')) continue;
      const style = getComputedStyle(el);
      if (style.visibility === "hidden" || style.display === "none" || style.pointerEvents === "none") continue;
      const rect = el.getBoundingClientRect();
      if (rect.width < 1 || rect.height < 1) continue;
      let { left, top, right, bottom } = rect;
      const after = getComputedStyle(el, "::after");
      const wide = el.classList.contains("touch-hit") && after.content !== "none";
      if (wide) {
        // The ::after box: 44 px around the centre, never smaller than the control.
        const cx = (rect.left + rect.right) / 2;
        const cy = (rect.top + rect.bottom) / 2;
        left = Math.min(left, cx - 22);
        right = Math.max(right, cx + 22);
        top = Math.min(top, cy - 22);
        bottom = Math.max(bottom, cy + 22);
      }
      items.push({ el, left, top, right, bottom, wide });
    }
    const found: { a: string; b: string; width: number; height: number }[] = [];
    for (let i = 0; i < items.length; i++) {
      for (let j = i + 1; j < items.length; j++) {
        const a = items[i];
        const b = items[j];
        if (!a.wide && !b.wide) continue;
        if (a.el.contains(b.el) || b.el.contains(a.el)) continue;
        const width = Math.min(a.right, b.right) - Math.max(a.left, b.left);
        const height = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
        if (width > 1 && height > 1) found.push({ a: name(a.el), b: name(b.el), width: Math.round(width), height: Math.round(height) });
      }
    }
    return found;
  }, scope);
}

test("휴대폰에서 터치 영역을 넓힌 버튼의 영역은 옆 버튼의 영역과 겹치지 않는다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
  await open(page);
  const seen: Record<string, HitOverlap[]> = {};
  seen["대화 화면"] = await hitOverlaps(page);

  await nav(page, "세션").click();
  await expect(page.getByRole("dialog", { name: "프로젝트와 세션" })).toBeVisible();
  seen["서랍"] = await hitOverlaps(page, '[role="dialog"][aria-labelledby="mobile-drawer-title"]');
  await page.keyboard.press("Escape");

  for (const tool of ["변경", "터미널"]) {
    await nav(page, tool).click();
    const sheet = page.getByRole("dialog", { name: "작업 경로 도구" });
    await expect(sheet).toBeVisible();
    // With what the panel says once its reads have failed, not before.
    if (tool === "변경") await expect(sheet.getByRole("region", { name: "변경과 PR" }).getByRole("button", { name: "다시 시도" })).toBeVisible();
    seen[`도구 시트(${tool})`] = await hitOverlaps(page, '[role="dialog"][aria-label="작업 경로 도구"]');
    await page.keyboard.press("Escape");
    await expect(sheet).toBeHidden();
  }

  // The overview a tap on the title of the drawer's first row leads to.
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
  seen["전체 프로젝트 이후"] = await hitOverlaps(page);
  const overlapping = Object.fromEntries(Object.entries(seen).filter(([, found]) => found.length > 0));
  expect(overlapping, "touch areas that overlap").toEqual({});
});

const DESKTOP = { width: 1440, height: 900 };

const overview = (page: Page) => page.getByRole("button", { name: "전체 프로젝트로 이동" });

for (const [name, size] of [["휴대폰", PHONE], ["데스크톱", DESKTOP]] as const) {
  test(`${name}: 전체 프로젝트의 긴 Worktree 브랜치 배지는 카드 안에서 줄어들고 전체 이름을 알려 준다`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
    await open(page, size);
    await overview(page).click();
    await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
    // The sidebar names the Worktree too (it comes first in the page); the card is the last.
    const label = page.getByText("feature/very-long-branch-name").last();
    await expect(label).toBeVisible();
    const fits = await label.evaluate((node) => {
      const badge = node.closest("span.rounded") as HTMLElement;
      const card = badge.closest(".rounded-lg") as HTMLElement;
      const badgeRect = badge.getBoundingClientRect();
      const cardRect = card.getBoundingClientRect();
      return {
        insideCard: badgeRect.right <= cardRect.right + 0.5 && badgeRect.left >= cardRect.left - 0.5,
        cut: node.scrollWidth > node.clientWidth,
        pageScrolls: document.documentElement.scrollWidth > innerWidth,
      };
    });
    expect(fits).toEqual({ insideCard: true, cut: true, pageScrolls: false });
    // The whole name stays reachable: as the tooltip and in the text a screen reader reads.
    const badge = label.locator("xpath=ancestor-or-self::span[contains(@class,'rounded')][1]");
    await expect(badge).toHaveAttribute("title", new RegExp(LONG_BRANCH.replace(/[/.]/g, "\\$&")));
    await expect(badge).toContainText(LONG_BRANCH);
  });
}

async function failedSend(page: Page) {
  await page.locator("textarea").first().fill("hello");
  await page.keyboard.press("Enter");
  const host = page.locator("[data-toast-host]");
  await expect(host.getByText("전송 실패")).toBeVisible();
  return host;
}

test("알림의 닫기 버튼은 44×44 터치 영역을 가진다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
  await open(page);
  const host = await failedSend(page);
  const close = host.getByRole("button", { name: "알림 닫기" });
  const box = (await close.boundingBox())!;
  const cx = box.x + box.width / 2;
  const cy = box.y + box.height / 2;
  // Every corner of a 44×44 area around the button's centre lands on the button.
  const missed: string[] = [];
  for (const [dx, dy] of [[-21, -21], [21, -21], [-21, 21], [21, 21], [0, 0]]) {
    const hit = await page.evaluate(([x, y]) => {
      const el = document.elementFromPoint(x, y);
      return el?.closest("button")?.getAttribute("aria-label") ?? el?.tagName ?? "none";
    }, [cx + dx, cy + dy]);
    if (hit !== "알림 닫기") missed.push(`${dx},${dy} -> ${hit}`);
  }
  expect(missed, "points of the 44×44 area that reach something else").toEqual([]);
  await close.click();
  await expect(host.getByText("전송 실패")).toBeHidden();
});

test("휴대폰의 알림은 머리글과 대화 위의 줄을 가리지 않는다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
  await open(page);
  const host = await failedSend(page);
  const toast = (await host.locator("> div").first().boundingBox())!;
  const covered = await page.evaluate((toastRect) => {
    const inside = (r: DOMRect) =>
      r.left < toastRect.x + toastRect.width && r.right > toastRect.x && r.top < toastRect.y + toastRect.height && r.bottom > toastRect.y;
    return Array.from(document.querySelectorAll("header button, [data-session-title] button"))
      .filter((el) => inside(el.getBoundingClientRect()))
      .map((el) => el.getAttribute("aria-label") ?? (el.textContent ?? "").trim().slice(0, 20));
  }, toast);
  expect(covered, "controls under the notification").toEqual([]);
  // The others can still be tapped: what is at its centre is the button, not the notification.
  const line = page.locator("[data-session-title] button");
  await expect(line).toHaveCount(3);
  for (const button of await line.all()) {
    const rect = (await button.boundingBox())!;
    const hit = await page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.closest("[data-toast-host]") !== null, [rect.x + rect.width / 2, rect.y + rect.height / 2]);
    expect(hit, "a button under the notification").toBe(false);
  }
});

test("화면 선택과 목록 필터는 서로를 바꾸지 않고, 다시 불러와도 선택은 필터와 관계없이 돌아온다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
  await open(page, DESKTOP);
  const filter = listSearch(page);
  await page.getByRole("tab", { name: /Session beta/ }).first().click();
  await expect(page.locator('[data-session-key="s-beta"]')).toBeVisible();

  // A filter that hides every row does not move the selection.
  await searchList(page, "nothing matches this");
  await expect(page.locator('[data-session-key="s-beta"]')).toBeVisible();
  await expect(page.getByRole("tab", { name: /Session beta/ }).first()).toHaveAttribute("aria-selected", "true");

  // Changing the screen does not clear the filter.
  await overview(page).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  await expect(filter).toHaveValue("nothing matches this");
  await page.getByRole("button", { name: "보관한 세션 보기" }).click();
  await expect(filter).toHaveValue("nothing matches this");
  await page.getByRole("button", { name: "끄기", exact: true }).click();
  await expect(filter).toHaveValue("nothing matches this");

  // The selection comes back after a reload, with the filter that hid it on.
  await endSearch(page);
  await page.getByText("Session gamma").first().click();
  await expect(page.locator('[data-session-key="s-gamma"]')).toBeVisible();
  await searchList(page, "still hiding");
  await page.reload({ waitUntil: "domcontentloaded" });
  await expect(page.locator('[data-session-key="s-gamma"]')).toBeVisible({ timeout: 30_000 });
});

test.describe("터치로 비활성 탭 조작", () => {
  test.use({ hasTouch: true });

  test("태블릿: 탭 목록 밖의 동작 버튼이 옆 탭으로 전환하지 않고 해당 탭을 닫는다", async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
    await open(page, { width: 1024, height: 768 });
    const strip = page.getByRole("tablist", { name: "세션 탭" });
    await expect(strip.getByRole("button")).toHaveCount(0);
    const current = strip.getByRole("tab", { name: /Session alpha/ });
    await expect(current).toHaveAttribute("aria-selected", "true");
    await page.getByRole("button", { name: "Session beta 탭 작업" }).tap();
    await page.getByRole("menuitem", { name: "탭 닫기", exact: true }).tap();
    await expect(strip.getByRole("tab", { name: /Session beta/ })).toHaveCount(0);
    await expect(current).toHaveAttribute("aria-selected", "true");
  });

  test("휴대폰: 탭 목록에서 고르고, 이름을 길게 누르면 그 탭의 메뉴가 열린다", async ({ page, browserName }) => {
    test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
    await open(page);
    await page.getByRole("button", { name: "열린 탭 3개" }).tap();
    await page.locator('[data-menu-id="tab-s-beta"]').tap();
    const name = page.locator('[data-session-title] [data-open-session="s-beta"]');
    await expect(name).toHaveText("Session beta");
    const at = (await name.boundingBox())!;
    const [x, y] = [at.x + 60, at.y + at.height / 2];
    if (browserName === "chromium") {
      const cdp = await page.context().newCDPSession(page);
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
      await page.waitForTimeout(900);
      await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    } else {
      // The others cannot be sent a touch that lasts: they get the event it begins with.
      await name.dispatchEvent("pointerdown", { pointerType: "touch", isPrimary: true, clientX: x, clientY: y });
    }
    await expect(page.getByRole("menuitem", { name: "탭 닫기", exact: true })).toBeVisible();
    // The press that opened it was not one on the name, which shows the list.
    await expect(page.getByRole("dialog", { name: "프로젝트와 세션" })).toHaveCount(0);
    await page.getByRole("menuitem", { name: "탭 닫기", exact: true }).tap();
    await expect(page.getByRole("button", { name: "열린 탭 2개" })).toBeVisible();
  });
});

test("작업 경로와 브랜치 및 편집기로 연 파일을 보조 기술에서 구별한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_MOBILE !== "1", "Run scripts/test-stack experience");
  await page.setViewportSize(PHONE);
  await serve(page);
  await page.route("**/api/workspaces/w-atlas/*", (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith("/git")) return route.fulfill({ json: { available: true, branch: "main", branches: ["main", "test"] } });
    if (path.endsWith("/tree")) return route.fulfill({ json: { entries: [{ path: "a.txt", name: "a.txt", kind: "file" }] } });
    if (path.endsWith("/file")) return route.fulfill({ json: { path: "a.txt", content: "abc", size: 3, etag: "one" } });
    return route.fallback();
  });
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await nav(page, "변경").click();
  const sheet = page.getByRole("dialog", { name: "작업 경로 도구" });
  await expect(sheet.getByRole("combobox", { name: "도구 작업 경로" })).toHaveValue("w-atlas");
  await sheet.getByRole("tab", { name: "변경", exact: true }).click();
  await expect(sheet.getByRole("combobox", { name: "Git 브랜치" })).toHaveValue("main");
  await sheet.getByRole("tab", { name: "파일" }).click();
  await sheet.getByRole("button", { name: "a.txt", exact: true }).click();
  await expect(sheet.getByRole("textbox", { name: "a.txt 파일 내용" })).toContainText("abc");
});
