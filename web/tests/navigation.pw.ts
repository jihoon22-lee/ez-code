// Every screen has an address, and the browser's own buttons go from screen to
// screen, in the built app. On a phone they close first what covers the screen.
// Runs in Chromium and in Firefox, where a step back ends at another time.
import { expect as usual, test, type Browser, type Locator, type Page } from "@playwright/test";
import type { Session } from "../src/lib/types";
import { screenReply, screenWorld, type ScreenWorld } from "./screen-fixture";
import { openScreen, ORIGIN } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";
import { atRest, sessionMenu } from "./session-page";
import { lowerViews, mainViews } from "./sidebar-page";

test.describe.configure({ mode: "parallel", timeout: 120_000 });
// A reload draws the whole app again, and that takes as long as the machine does.
const expect = usual.configure({ timeout: 20_000 });

const world = () => screenWorld(Date.now(), daemonFeatures());

/** Every session has the conversation of the world. */
const open = (browser: Browser, w: ScreenWorld, options: Partial<Parameters<typeof openScreen>[2]> = {}) =>
  openScreen(browser, w, {
    ready: "메시지 보내기", ...options,
    reply: (request, url) => {
      const told = options.reply?.(request, url);
      if (told !== undefined || request.method() !== "GET") return told;
      const path = decodeURIComponent(url.pathname);
      const key = /^\/api\/sessions\/([^/]+)\//.exec(path)?.[1];
      return key && key !== w.focus ? screenReply(w, new URL(path.replace(key, w.focus) + url.search, url)) : undefined;
    },
  });

/** The address, once the page has got there, and how many covers have an entry over the screen. */
const expectAt = async (page: Page, address: string, covers = 0) => {
  await expect.poll(() => page.url().slice(ORIGIN.length)).toBe(address);
  await atRest(page, covers);
};
const sessionAt = (key: string) => `/?session=${encodeURIComponent(key)}`;
const conversation = (page: Page, key: string) => page.locator(`[data-session-key="${key}"]`);
const heading = (page: Page, name: string) => page.locator('[role="main"]').getByRole("heading", { level: 1, name, exact: true });
const row = (within: Locator, key: string) => within.locator(`[data-sidebar-session="${key}"] [data-open-session]`);

test("화면마다 주소가 있고, 뒤로 가기는 바로 전 화면으로, 새로고침은 같은 화면으로 간다", async ({ browser }) => {
  const w = world();
  const { page } = await open(browser, w);
  const other = w.tabs[1];
  const draft = page.getByLabel("새 세션 첫 프롬프트");
  // What is pressed, the address it has, how to tell that it shows, and what the page is called then.
  const screens: [go: () => Promise<void>, address: string, shown: Locator, title: string][] = [
    [() => page.locator(`[data-tab-key="${other}"] [role="tab"]`).click(), sessionAt(other), conversation(page, other), "세션"],
    [() => page.getByRole("button", { name: "전체 프로젝트로 이동" }).click(), "/?view=overview", heading(page, "전체 프로젝트"), "전체 프로젝트"],
    [() => mainViews(page).getByRole("button", { name: /^작업과 메모/ }).click(), "/?view=work", page.locator('[data-work-view="list"]'), "작업과 메모"],
    [() => page.getByRole("tab", { name: "보드", exact: true }).click(), "/?view=work&tab=board", page.locator('[data-work-view="board"]'), "작업과 메모"],
    [() => mainViews(page).getByRole("button", { name: "예약", exact: true }).click(), "/?view=schedules", heading(page, "예약"), "예약"],
    [() => lowerViews(page).getByRole("button", { name: "사용량" }).click(), "/?view=usage", heading(page, "사용량"), "사용량"],
    [() => lowerViews(page).getByRole("button", { name: "진단" }).click(), "/?view=diagnostics", heading(page, "진단"), "진단"],
    [() => page.getByRole("banner").getByRole("button", { name: "설정", exact: true }).click(), "/?view=settings", heading(page, "설정"), "설정"],
    [async () => {
      await page.locator("#left-sidebar").getByRole("button", { name: "결제 서비스 메뉴" }).click();
      await page.getByRole("menuitem", { name: "프로젝트 설정" }).click();
    }, "/?view=project&project=pay", heading(page, "결제 서비스"), "프로젝트 설정"],
    [() => page.getByRole("button", { name: "새 세션", exact: true }).click(), "/?view=new", draft, "새 세션"],
  ];
  await expectAt(page, sessionAt(w.focus));
  for (const [go, address, shown, title] of screens) {
    await go();
    await expect(shown).toBeVisible();
    await expect.poll(() => page.url()).toContain(address);
    await expect(page).toHaveTitle(`(2) ${title} · ez-code`);
  }
  const all = [conversation(page, w.focus), ...screens.map(([, , shown]) => shown)];
  const addresses = [sessionAt(w.focus), ...screens.map(([, address]) => address)];
  const titles = ["세션", ...screens.map(([, , , title]) => title)];
  const expectScreen = async (i: number) => {
    await expect(all[i]).toBeVisible();
    await expect.poll(() => page.url()).toContain(addresses[i]);
    await expect(page).toHaveTitle(`(2) ${titles[i]} · ez-code`);
  };
  for (let i = all.length - 2; i >= 0; i--) {
    await page.goBack();
    await expectScreen(i);
  }
  for (let i = 1; i < all.length; i++) {
    await page.goForward();
    await expectScreen(i);
  }
  // A reload keeps the screen and the way back from it.
  for (let i = all.length - 1; i > 0; i--) {
    await page.reload();
    await expectScreen(i);
    await page.goBack();
    await expectScreen(i - 1);
  }
});

test("닫은 탭은 뒤로 가기로 다시 열리지 않고, 창이 열려 있어도 바로 전 화면으로 간다", async ({ browser }) => {
  const w = world();
  const { page } = await open(browser, w);
  const [focus, other, third] = w.tabs;
  const tab = (key: string) => page.locator(`[data-tab-key="${key}"]`);
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
  await row(page.locator("#left-sidebar"), other).click();
  await expect(conversation(page, other)).toBeVisible();
  await tab(third).locator('[role="tab"]').click();
  await expect(conversation(page, third)).toBeVisible();
  await tab(third).getByTitle("탭 닫기").click();
  await expect(tab(third)).toHaveCount(0);
  await expect(conversation(page, third)).toHaveCount(0);
  const next = await page.locator("[data-session-key]").getAttribute("data-session-key");
  await expectAt(page, sessionAt(next!));
  expect([focus, other]).toContain(next);

  await page.keyboard.press("Control+k");
  await expect(page.getByRole("dialog")).toBeVisible();
  const before = page.url();
  await page.goBack();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect.poll(() => page.url()).not.toBe(before);
  await expect(tab(third)).toHaveCount(0);
});

test("휴대폰: 서랍과 도구를 먼저 닫고, 거기서 연 세션에서는 서랍 전의 화면으로 간다", async ({ browser }) => {
  const w = world();
  const { page } = await open(browser, w, { phone: true });
  const nav = (label: string) => page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: label });
  const drawer = page.getByRole("dialog", { name: "프로젝트와 세션" });
  const sheet = page.getByRole("dialog", { name: "작업 경로 도구" });
  const [focus, other] = w.tabs;
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).tap();
  await expectAt(page, "/?view=overview");

  // A session that is chosen in the drawer takes the drawer's place.
  await nav("세션").tap();
  await expect(drawer).toBeVisible();
  await row(drawer, other).tap();
  await expect(conversation(page, other)).toBeVisible();
  await expect(drawer).toHaveCount(0);
  await expectAt(page, sessionAt(other));
  await page.goBack();
  await expect(heading(page, "전체 프로젝트")).toBeVisible();
  await expect(drawer).toHaveCount(0);
  await page.goForward();
  await expect(conversation(page, other)).toBeVisible();

  // Going back closes them, the topmost first, and then leaves the conversation.
  await nav("변경").tap();
  await expect(sheet).toBeVisible();
  await sheet.getByRole("button", { name: "검토" }).first().tap();
  const review = page.getByRole("dialog", { name: "변경 검토" });
  await expect(review).toBeVisible();
  await expectAt(page, sessionAt(other), 2);
  await page.goBack();
  await expect(review).toHaveCount(0);
  await expect(sheet).toBeVisible();
  await expectAt(page, sessionAt(other), 1);
  await page.goBack();
  await expect(sheet).toBeHidden();
  await expect(conversation(page, other)).toBeVisible();
  await expectAt(page, sessionAt(other));
  await nav("세션").tap();
  await expect(drawer).toBeVisible();
  await expectAt(page, sessionAt(other), 1);
  await page.goBack();
  await expect(drawer).toHaveCount(0);
  await expect(conversation(page, other)).toBeVisible();
  await expectAt(page, sessionAt(other));

  // What was closed by hand is no step of its own.
  await nav("세션").tap();
  await expectAt(page, sessionAt(other), 1);
  await drawer.getByRole("button", { name: "사이드바 닫기" }).tap();
  await expect(drawer).toHaveCount(0);
  await expectAt(page, sessionAt(other));
  await page.goBack();
  await expect(heading(page, "전체 프로젝트")).toBeVisible();
  await expectAt(page, "/?view=overview");
  await page.goBack();
  await expect(conversation(page, focus)).toBeVisible();
});

test("휴대폰: 쓰던 예약을 두고 뒤로 가면 먼저 묻고, 다시 뒤로 가면 물음만 닫는다", async ({ browser }) => {
  const w = world();
  const { page } = await open(browser, w, { phone: true });
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션" }).tap();
  await page.getByRole("dialog", { name: "프로젝트와 세션" }).getByRole("button", { name: "예약", exact: true }).tap();
  await expect(heading(page, "예약")).toBeVisible();
  await page.getByRole("button", { name: "예약 만들기" }).first().tap();
  const dialog = page.getByRole("dialog", { name: "예약 만들기" });
  const text = dialog.locator("textarea").first();
  await text.fill("매일 아침 실패한 시험을 정리해 줘");
  const question = page.getByRole("dialog", { name: "예약 변경사항을 버릴까요?" });
  // The dialog keeps its entry for as long as it stays.
  await expectAt(page, "/?view=schedules", 1);
  await page.goBack();
  await expect(question).toBeVisible();
  await expectAt(page, "/?view=schedules", 1);
  await page.goBack();
  await expect(question).toHaveCount(0);
  await expect(text).toHaveValue("매일 아침 실패한 시험을 정리해 줘");
  await expectAt(page, "/?view=schedules", 1);
  await page.goBack();
  await expect(question).toBeVisible();
  await expectAt(page, "/?view=schedules", 1);
  await question.getByRole("button", { name: /버리/ }).tap();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(heading(page, "예약")).toBeVisible();
  await expectAt(page, "/?view=schedules");
  await page.goBack();
  await expect(conversation(page, w.focus)).toBeVisible();
});

test("새 세션을 시작하면 그 세션이 새 세션 화면의 자리를 갖는다", async ({ browser }) => {
  const w = world();
  const made: Session = { ...w.snapshot.sessions.find((s) => s.key === w.tabs[1])!, key: "oc~ses_made", native: "ses_made", title: "방금 시작한 일", status: "idle", updated: Date.now() };
  const { page } = await open(browser, w, {
    reply: (request, url) => {
      if (request.method() !== "POST" || url.pathname !== "/api/sessions") return undefined;
      w.snapshot.sessions.push(made);
      return { key: made.key, workspace: made.workspace, queued: false, readOnlyReview: false };
    },
  });
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
  await page.getByRole("button", { name: "새 세션", exact: true }).click();
  await page.getByRole("button", { name: "빈 세션 열기" }).click();
  await expect(conversation(page, made.key)).toBeVisible();
  await expectAt(page, sessionAt(made.key));
  await page.goBack();
  await expect(heading(page, "전체 프로젝트")).toBeVisible();
});

for (const phone of [false, true])
  test(`${phone ? "휴대폰: " : ""}세션에서 연 사용량과 Provider 화면에서 그 세션으로 돌아간다`, async ({ browser }) => {
    const w = world();
    const session = w.snapshot.sessions.find((s) => s.key === w.focus)!;
    const asked = new Set<string | null>();
    let stopped = false;
    const { page } = await open(browser, w, {
      phone,
      reply: (_, url) => {
        if (url.pathname === "/api/usage/summary") asked.add(url.searchParams.get("session"));
        return stopped && url.pathname.endsWith("/messages") ? { epoch: w.snapshot.providers[0].epoch, revision: 1, messages: [], offline: true } : undefined;
      },
    });
    const pane = conversation(page, w.focus);

    await sessionMenu(pane, "사용량");
    const only = page.getByRole("button", { name: `${session.title}의 사용량만 표시 중. 모든 사용량 보기` });
    const ranking = page.getByRole("heading", { name: "프로젝트 비중" });
    await expect(only).toBeVisible();
    await expect(heading(page, "사용량")).toBeVisible();
    await expect(page.getByRole("heading", { name: "모델 구성" })).toBeVisible();
    await expect(ranking).toHaveCount(0);
    await expectAt(page, `/?view=usage&of=${encodeURIComponent(w.focus)}`);
    expect([...asked]).toEqual([w.focus]);
    await page.reload();
    await expect(only).toBeVisible();
    // To see all of it is no step of its own.
    await only.click();
    await expect(only).toHaveCount(0);
    await expect(ranking).toBeVisible();
    await expectAt(page, "/?view=usage");
    await page.goBack();
    await expect(pane).toBeVisible();
    await expectAt(page, sessionAt(w.focus));

    stopped = true;
    Object.assign(w.snapshot.providers[0], { lifecycle: "stopped", health: { process: false, api: false, stream: false } });
    await page.reload();
    const notice = pane.locator("[data-history-error]");
    await notice.getByRole("button", { name: "Provider 관리" }).click();
    const card = page.locator(`[data-provider="${session.provider}"]`);
    await expect(card).toBeInViewport();
    await expect(card).toBeFocused();
    await expectAt(page, `/?view=providers&provider=${session.provider}`);
    await page.getByRole("button", { name: "돌아가기" }).click();
    await expect(notice).toBeVisible();
    await expectAt(page, sessionAt(w.focus));
    await page.goForward();
    await expect(card).toBeVisible();
  });

for (const phone of [false, true])
  test(`${phone ? "휴대폰: " : ""}뒤로 가면 보던 자리가 나오고, 새로 연 화면은 맨 위에서 시작한다`, async ({ browser }) => {
    const { page } = await open(browser, world(), { phone, at: "/?view=overview", ready: "전체 프로젝트로 이동" });
    const main = page.locator('[role="main"]');
    const top = async (what: Locator) => Math.round((await what.boundingBox())?.y ?? -1);
    const home = heading(page, "전체 프로젝트");

    const last = main.locator("[data-open-session]").last();
    await last.scrollIntoViewIfNeeded();
    await expect(home).not.toBeInViewport();
    const place = await top(last);
    await last.click();
    await expect(page.locator("[data-session-key]")).toBeVisible();
    await expect.poll(() => page.url()).toContain("/?session=");
    await page.goBack();
    await expect.poll(() => top(last)).toBe(place);
    await expect(home).not.toBeInViewport();

    // A screen that reads its rows again is as long as it was only then.
    await page.goto(`${ORIGIN}/?view=usage`);
    const row = main.getByRole("row").last();
    await row.scrollIntoViewIfNeeded();
    await expect(heading(page, "사용량")).not.toBeInViewport();
    const there = await top(row);
    await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
    await expect(home).toBeInViewport();
    await expectAt(page, "/?view=overview");
    await page.goBack();
    await expect.poll(() => top(row)).toBe(there);
  });

test("없어진 코드 조각 때문에 앱이 스스로 새로고침하면 방금 연 화면으로 돌아온다", async ({ browser }) => {
  const { page } = await open(browser, world(), { at: "/?view=overview", ready: "전체 프로젝트로 이동" });
  await expectAt(page, "/?view=overview");
  await page.route(/\/assets\/UsageView-[^/]+\.js$/, (route) => route.fulfill({ status: 404, body: "" }));
  let loads = 0;
  page.on("domcontentloaded", () => loads++);
  // The address is written by a timer. WebKit told of the missing file before that in a third of the tries: here it always does.
  await page.evaluate(() => {
    const later = window.setTimeout.bind(window);
    window.setTimeout = ((run: () => void, ms = 0, ...rest: []) => later(run, ms || 3_000, ...rest)) as typeof window.setTimeout;
  });
  await lowerViews(page).getByRole("button", { name: "사용량" }).click();
  await expect.poll(() => loads).toBe(1);
  await expect(page.getByRole("alert").filter({ hasText: "앱이 새 버전으로 업데이트되었습니다" })).toHaveCount(1);
  await expectAt(page, "/?view=usage");
  await page.goBack();
  await expect(heading(page, "전체 프로젝트")).toBeVisible();
  expect(loads).toBe(1);
});

test("없어진 것의 주소는 전체 프로젝트를 열고 이유를 말한다", async ({ browser }) => {
  for (const [at, title] of [["/?session=oc~ses_none", "세션을 찾을 수 없습니다"], ["/?view=work&project=none&task=1", "프로젝트를 찾을 수 없습니다"]]) {
    const { context, page } = await open(browser, world(), { at, ready: "전체 프로젝트로 이동" });
    await expect(heading(page, "전체 프로젝트")).toBeVisible();
    await expect(page.getByText(title)).toBeVisible();
    await expectAt(page, "/?view=overview");
    await context.close();
  }
});
