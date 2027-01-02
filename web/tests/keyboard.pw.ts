// What a person without a mouse, or one who has the screen read to them, must
// find in the built app: one title and one main part on every screen, headings
// in their order, names on its other parts, and every control in its whole
// width; an answer to a request from the first screen on; every menu; the focus
// where it was once a dialog is closed; and the whole of a file that cannot be
// changed. Runs in Chromium and in Firefox.
import { expect as usual, test, type Locator, type Page } from "@playwright/test";
import diagnostics from "../src/lib/diagnostics-fixture/diagnostics.json" with { type: "json" };
import { partlyHidden } from "./cramped";
import { screenWorld } from "./screen-fixture";
import { openScreen, ORIGIN } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";
import { settingsServer } from "./settings-fixture";

// A minute for all screens of one size, and a browser of CI takes its time.
test.describe.configure({ mode: "parallel", timeout: 240_000 });
const expect = usual.configure({ timeout: 20_000 });

const world = () => screenWorld(Date.now(), daemonFeatures());
const main = (page: Page) => page.locator('[role="main"]');

/** Goes on with the Tab key alone until the control has the focus. */
async function tabTo(page: Page, to: Locator, most = 150) {
  await expect(to).toBeVisible();
  for (let i = 0; i < most; i++) {
    if (await to.evaluate((el) => el === document.activeElement)) return;
    await page.keyboard.press("Tab");
  }
  throw Error(`The Tab key did not get to ${to}`);
}

/** The levels of the headings that are read out, in their order. Playwright would also count those in an inert part. */
const headings = (page: Page) =>
  page.getByRole("heading").and(page.locator(":not([inert] *)")).evaluateAll((all) => all.map((el) => Number(el.getAttribute("aria-level") ?? el.tagName.slice(1))));

/** The page as the browser tells it to a screen reader, line by line, once no more comes: "- region \"예약\":", in quotes where the name has a colon. */
async function told(page: Page) {
  await page.waitForLoadState("networkidle");
  let text = "";
  await expect.poll(async () => {
    const before = text.replace(/\d+/g, "");
    text = await page.locator("body").ariaSnapshot();
    return before === text.replace(/\d+/g, "");
  }, { intervals: [400] }).toBe(true);
  return text.split("\n").map((line) => line.trim().replace(/^- '/, "- "));
}

const SCREENS = [
  "view=overview", "view=running", "view=attention", "view=review", "view=work", "view=work&tab=board", "view=work&tab=calendar",
  "view=work&project=pay&task=tsk_0000000000000001", "view=schedules", "view=usage", "view=diagnostics", "view=providers", "view=settings", "view=settings&part=notify",
  "view=project&project=pay", "view=project&project=pay&part=access", "view=new",
];
for (const phone of [false, true]) {
  test(`${phone ? "휴대폰" : "데스크톱"}: 화면마다 제목과 본문이 하나씩이고, 작은 제목은 단계를 건너뛰지 않으며, 나머지 영역에는 서로 다른 이름이 있고, 반쯤 가려진 버튼이 없다`, async ({ browser }) => {
    const w = world();
    const kept = settingsServer(w);
    const { page, unanswered } = await openScreen(browser, w, {
      phone, ready: "메시지 보내기",
      reply: (request, url) => {
        if (url.pathname === "/api/calendar") return { timezone: "Asia/Seoul", offset: 540, now: w.snapshot.now, days: [] };
        if (url.pathname === "/api/usage/pricing") return { items: [] };
        if (url.pathname === "/api/diagnostics") return diagnostics;
        const task = w.work.flatMap((p) => p.tasks).find(({ id }) => url.pathname.endsWith(`/tasks/${id}`));
        return task ? { ...task, body: "", criteria: [], history: [] } : kept.reply(request, url);
      },
    });
    for (const screen of [`session=${encodeURIComponent(w.focus)}`, ...SCREENS]) {
      await page.goto(`${ORIGIN}/?${screen}`, { waitUntil: "domcontentloaded" });
      await expect.poll(() => headings(page), screen).toContain(1);
      const lines = await told(page);
      const levels = await headings(page);
      expect(levels.filter((level) => level === 1), screen).toHaveLength(1);
      expect(levels.filter((level, i) => level > (levels[i - 1] ?? 1) + 1), `${screen}: headings of the levels ${levels}`).toEqual([]);
      const parts = lines.flatMap((line) => /^- (?:banner|main|navigation|complementary|region|contentinfo)\b(?: "(?:[^"\\]|\\.)*")?/.exec(line)?.[0] ?? []);
      const of = (role: string) => parts.filter((part) => part.startsWith(`- ${role}`));
      expect([of("main").length, of("banner").length], screen).toEqual([1, 1]);
      expect(parts.filter((part) => /^- (navigation|complementary|region)$/.test(part)), `${screen}: parts without a name`).toEqual([]);
      expect(parts.filter((part, i) => parts.indexOf(part) !== i), `${screen}: parts of the same name`).toEqual([]);
      expect(await partlyHidden(page), screen).toEqual([]);
      // Without the tools there is room for two parts side by side, as a task beside the lists.
      const tools = page.getByRole("complementary", { name: "도구" });
      if (await tools.count() === 0) continue;
      await page.getByRole("button", { name: "우측 도구", exact: true }).click();
      await expect(tools).toHaveCount(0);
      expect(await partlyHidden(page), `${screen}, without the tools`).toEqual([]);
    }
    // A screen that could not read what it shows would have fewer of them.
    expect([...unanswered]).toEqual([]);
  });
}

test("첫 화면에서 승인까지 키보드만으로 간다", async ({ browser }) => {
  const w = world();
  const sent: unknown[] = [];
  const { page, tell } = await openScreen(browser, w, {
    at: "/?view=overview", ready: "전체 프로젝트로 이동",
    reply: (request, { pathname }) => {
      if (request.method() !== "POST" || !pathname.includes("/attention/permission/")) return undefined;
      sent.push(request.postDataJSON());
      w.inbox = w.inbox.filter((item) => item.id !== "per_1");
      return new Response(null, { status: 204 });
    },
  });
  await tabTo(page, main(page).locator(`[data-open-session="${w.focus}"], [data-session-row="${w.focus}"] button`).first());
  await page.keyboard.press("Enter");
  const once = page.getByRole("button", { name: "이번만 허용", exact: true });
  await tabTo(page, once);
  await page.keyboard.press("Enter");
  await expect.poll(() => sent).toEqual([{ action: "once", epoch: w.inbox[0].epoch, version: "v1" }]);
  await tell(["attention", { revision: 2 }]);
  await expect(once).toHaveCount(0);
  // The keyboard goes on from the reply the card stood in, not from the top of the page.
  await expect(page.locator("[data-conversation-history] article").last()).toBeFocused();
  await page.keyboard.press("Shift+Tab");
  expect(await page.evaluate(() => document.activeElement?.closest("[data-conversation-history]") !== null)).toBe(true);
});

/** Opens every kind of menu on the screen with the keys, goes to its end, and closes it. Returns their kinds. */
async function menus(page: Page) {
  const openers = page.locator('button[aria-haspopup="menu"]:visible:not(:disabled)');
  const kinds = new Set<string>();
  for (let i = 0; i < (await openers.count()); i++) {
    const opener = openers.nth(i);
    // Of a menu that every row has, one is enough.
    const name = await opener.evaluate((el) => (el.getAttribute("aria-label") ?? el.textContent ?? "").trim());
    const kind = name.split(" ").at(-1)!;
    if (kinds.has(kind)) continue;
    kinds.add(kind);
    await opener.focus();
    await page.keyboard.press("Enter");
    const entries = page.locator('[role^="menuitem"]:not([data-disabled])');
    await expect(page.getByRole("menu"), name).toBeVisible();
    if (await entries.count()) {
      await expect(entries.first(), name).toBeFocused();
      await page.keyboard.press("End");
      await expect(entries.last(), name).toBeFocused();
    } else {
      // Where nothing can be chosen, the menu itself has the focus, and its name says why.
      await expect(page.getByRole("menu", { name: /있습니다$/ }), name).toBeFocused();
    }
    await page.keyboard.press("Escape");
    await expect(page.getByRole("menu"), name).toHaveCount(0);
    await expect(opener, name).toBeFocused();
  }
  return [...kinds];
}
for (const phone of [false, true]) {
  test(`${phone ? "휴대폰" : "데스크톱"}: 메뉴를 모두 키보드로 열고 닫으며, 초점이 연 버튼으로 돌아온다`, async ({ browser }) => {
    const { page } = await openScreen(browser, world(), { phone, ready: "메시지 보내기" });
    // Of a session and its replies, and the composer's: what to add, the model, the mode and how to send.
    expect(await menus(page)).toEqual(expect.arrayContaining(["메뉴", "추가", "claude-sonnet-4-5", "build", "대기"]));
    for (const view of ["overview", "work", "project&project=pay"]) {
      await page.goto(`${ORIGIN}/?view=${view}`, { waitUntil: "domcontentloaded" });
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      await page.waitForLoadState("networkidle");
      await menus(page);
    }
  });
}

for (const phone of [false, true]) {
  test(`${phone ? "휴대폰" : "데스크톱"}: 명령 팔레트와 검토를 닫으면 초점이 있던 곳으로 돌아온다`, async ({ browser }) => {
    const { page } = await openScreen(browser, world(), { phone, ready: "메시지 보내기" });
    const field = page.getByPlaceholder("이어서 지시하세요");
    const palette = page.getByRole("dialog", { name: "명령 팔레트" });
    await field.focus();
    await page.keyboard.press("Control+k");
    await expect(palette).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(field).toBeFocused();
    // A dialog that the palette led to gives it back as well.
    await page.keyboard.press("Control+k");
    await expect(palette).toBeVisible();
    await page.keyboard.insertText("작업 추가");
    await expect(palette.locator("[cmdk-item]").first()).toContainText("작업 추가");
    await page.keyboard.press("Enter");
    await expect(page.getByRole("dialog", { name: "작업 추가" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(field).toBeFocused();

    if (phone) await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: /^변경/ }).click();
    const review = page.getByRole("button", { name: "검토", exact: true }).first();
    await review.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("dialog", { name: "변경 검토" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(review).toBeFocused();
  });
}

test("고칠 수 없는 파일도 키보드로 끝까지 읽는다", async ({ browser }) => {
  const text = Array.from({ length: 400 }, (_, i) => `줄 ${i + 1}`).join("\n");
  const { page } = await openScreen(browser, world(), {
    ready: "메시지 보내기",
    reply: (_, { pathname }) =>
      pathname.endsWith("/tree") ? { path: "", entries: [{ name: "큰 기록.txt", path: "큰 기록.txt", kind: "file", size: 9_000_000 }], truncated: false }
      : pathname.endsWith("/file") ? { path: "큰 기록.txt", content: text, etag: "e1", size: 9_000_000, mtime: Date.now(), mime: "text/plain", truncated: true }
      : undefined,
  });
  await page.getByRole("tab", { name: "파일", exact: true }).click();
  await page.getByRole("button", { name: /큰 기록\.txt/ }).first().click();
  const shown = page.getByRole("textbox", { name: "큰 기록.txt 파일 내용" });
  await tabTo(page, shown);
  const at = () => page.locator(".cm-scroller").evaluate((el) => el.scrollTop);
  expect(await at()).toBe(0);
  await page.keyboard.press("PageDown");
  await expect.poll(at).toBeGreaterThan(100);
  await page.keyboard.press("Control+End");
  await expect(shown).toContainText("줄 400");
});
