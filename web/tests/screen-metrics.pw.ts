import { expect, test, type Browser } from "@playwright/test";
import { readFileSync, writeFileSync } from "node:fs";
import { cutWithRoom } from "./cramped";
import { screenWorld } from "./screen-fixture";
import { DESKTOP, openScreen } from "./screen-page";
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

const RECORD = new URL("./screen-metrics.json", import.meta.url);
/** Fonts differ between machines, and with them the height of a line. */
const PIXELS = 6;

type Metrics = { desktop: { listTop: number; sessions: number; approvalPlaces: string[]; controls: number }; phone: { composer: number } };

async function open(browser: Browser, phone: boolean) {
  // The session is drawn once its approval can be answered.
  const screen = await openScreen(browser, screenWorld(Date.now(), daemonFeatures()), { phone, ready: "이번만 허용" });
  await screen.shot("screen");
  return screen;
}

/** Runs in the page. */
function measure() {
  const box = (el: Element) => el.getBoundingClientRect();
  // What a scrolled part of the screen has moved out of its frame is not seen,
  // or the numbers would change with how far it is scrolled.
  // Nor is what shows only while it, or what it belongs to, is pointed at.
  const visible = (el: Element) => {
    if (getComputedStyle(el).visibility === "hidden") return false;
    let { top, bottom, left, right } = box(el);
    const clip = (frame: { top: number; bottom: number; left: number; right: number }) => {
      top = Math.max(top, frame.top); bottom = Math.min(bottom, frame.bottom); left = Math.max(left, frame.left); right = Math.min(right, frame.right);
    };
    clip({ top: 0, bottom: innerHeight, left: 0, right: innerWidth });
    for (let up: Element | null = el; up && up !== document.body; up = up.parentElement) {
      const { opacity, overflow } = getComputedStyle(up);
      if (opacity === "0") return false;
      if (up !== el && overflow !== "visible") clip(box(up));
    }
    return right - left > 2 && bottom - top > 2;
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
    ["명령 카드", "[data-tool-card]"], ["승인 카드", "article"], ["입력창 위 줄", "[data-progress-line]"], ["제목 줄", "[data-session-key]"],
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

test("what stands there only for want of room goes again when there is room", async ({ browser }) => {
  const { page, context } = await open(browser, false);
  const list = page.getByRole("button", { name: "열린 탭 목록" });
  // The three tabs fit here with little to spare: less than the list takes.
  const wide = { ...DESKTOP, width: 1500 };
  await page.setViewportSize(wide);
  await expect(list).toHaveCount(0);
  await page.setViewportSize({ ...DESKTOP, width: 1200 });
  await expect(list).toBeVisible();
  await page.setViewportSize(wide);
  await expect(list).toHaveCount(0);
  await context.close();
});

test("no name is cut short where there is room for it", async ({ browser }) => {
  const world = screenWorld(Date.now(), daemonFeatures());
  // Beside a short model even the short name of its agent once lost its end.
  Object.assign(world.snapshot.sessions.find((s) => s.key === world.focus)!, { model: "openai/gpt-5" });
  const { page, context } = await openScreen(browser, world, {
    ready: "이번만 허용",
    reply: (_, { pathname }) => pathname === "/api/snippets"
      ? [{ id: "s1", shortcut: "정산", title: "정산 명세서의 파트너별 수수료를 점검하고 지난달과 다른 까닭을 설명", body: "점검", revision: 1, updated: 1 }]
      : undefined,
  });
  await expect(page.locator("button[data-model]")).toContainText("OpenCode");
  await page.getByPlaceholder("이어서 지시하세요").fill("/");
  await expect(page.getByRole("option").first()).toContainText("/정산");
  expect(await cutWithRoom(page)).toEqual([]);

  // A tablet held upright, with the list, the conversation and the tools.
  await page.setViewportSize({ width: 768, height: 1024 });
  const views = page.getByRole("navigation", { name: "핵심 보기" });
  await expect(views).toBeVisible();
  await expect(page.getByRole("complementary", { name: "도구" })).toBeVisible();
  const cut = () => views.locator("*").evaluateAll((all) => all.filter((el) => el.scrollWidth > el.clientWidth + 1).map((el) => el.textContent));
  await expect.poll(cut).toEqual([]);
  expect(await cutWithRoom(page)).toEqual([]);
  await context.close();
});

test("the session screen is no more crowded than recorded", async ({ browser }) => {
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
