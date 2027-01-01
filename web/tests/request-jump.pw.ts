// What waits for an answer in a conversation, in the built app. A call is drawn
// as the card that asks about it: never as both, and never as neither. While no
// such card is in sight, a button leads to the one that waits longest.
import { expect, test, type Browser, type Locator, type Page } from "@playwright/test";
import type { AttentionItem, Message, Session } from "../src/lib/types";
import { screenWorld, type ScreenWorld } from "./screen-fixture";
import { openScreen } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

test.describe.configure({ mode: "parallel" });

const MINUTE = 60_000;
const CARD = '[data-approval-card="per_1"]';
const LINE = '[data-tool-call="c5"]';

/** The session asks about the call c5 of its last message, below a conversation longer than the view. */
function asking(): ScreenWorld {
  const now = Date.now();
  const world = screenWorld(now, daemonFeatures());
  world.inbox = world.inbox.filter((item) => item.session === world.focus);
  const before = Array.from({ length: 16 }, (_, i): Message => ({
    id: `m${i}`, role: i % 2 ? "assistant" : "user", created: now - (60 - i) * MINUTE, text: `${i}번째 글입니다. `.repeat(i % 2 ? 60 : 3),
    ...(i % 2 ? { completed: now - (59.5 - i) * MINUTE, finish: "stop" } : {}),
  }));
  world.messages = [...before, ...world.messages];
  return world;
}

/** What comes after the message that asks. */
const after = (now = Date.now()): Message[] => [
  { id: "z1", role: "user", created: now - MINUTE, text: "기다리는 동안 이것도 봐줘. ".repeat(40) },
  { id: "z2", role: "assistant", created: now - MINUTE / 2, text: "네, 이어서 확인하겠습니다. ".repeat(80) },
];

const open = (browser: Browser, world: ScreenWorld, options: Partial<Parameters<typeof openScreen>[2]> = {}) =>
  openScreen(browser, world, { ready: "메시지 보내기", ...options });

/** Notes, on every frame, how many cards and how many lines there are for the call. */
async function watch(page: Page) {
  await page.evaluate(([card, line]) => {
    const seen: string[] = [];
    Object.assign(window, { ezSeen: seen });
    const look = () => {
      const now = `card ${document.querySelectorAll(card).length}, line ${document.querySelectorAll(line).length}`;
      if (seen.at(-1) !== now) seen.push(now);
      requestAnimationFrame(look);
    };
    look();
  }, [CARD, LINE]);
  // What a check has just seen in the page is noted with the next frame.
  return () => page.evaluate(() => new Promise<string[]>((tell) => requestAnimationFrame(() => tell((window as unknown as { ezSeen: string[] }).ezSeen))));
}

const jump = (page: Page) => page.locator("[data-request-jump]");
const toEnd = (page: Page) => page.getByRole("button", { name: "맨 아래로 이동" });
const scroller = (page: Page) => page.locator("[data-conversation-history]");
const scrollTo = (page: Page, where: "top" | "end") =>
  scroller(page).evaluate((el, where) => { el.scrollTop = where === "top" ? 0 : el.scrollHeight; }, where);

/** Whether all of `inner` is within `outer`. */
async function within(inner: Locator, outer: Locator) {
  const [a, b] = [(await inner.boundingBox())!, (await outer.boundingBox())!];
  return a.x >= b.x - 1 && a.y >= b.y - 1 && a.x + a.width <= b.x + b.width + 1 && a.y + a.height <= b.y + b.height + 1;
}

test("승인을 기다리는 호출: 요청이 글보다 먼저 와도 카드 하나이고, 답하면 호출이 된다", async ({ browser }) => {
  const world = asking();
  const { inbox, messages } = world;
  world.messages = messages.slice(0, -1); // the one that asks is not stored yet
  const { page, tell } = await open(browser, world);
  const seen = await watch(page);
  const asks = page.locator('[data-message-id="a2"]');
  await expect(page.locator(CARD)).toBeVisible();
  await expect(asks).toHaveCount(0);

  world.messages = messages;
  await tell(["detail", { key: world.focus }]);
  await expect(asks.locator(CARD)).toBeVisible();
  await page.waitForTimeout(200);
  expect(await seen()).toEqual(["card 1, line 0"]);

  // Somebody answers on another device.
  world.inbox = [];
  await tell(["attention", {}]);
  await expect(asks.locator(LINE)).toContainText("실행 중");
  expect(await seen()).toEqual(["card 1, line 0", "card 0, line 1"]);

  // The next one names no call: then nobody knows that it is about this one.
  world.inbox = [{ ...inbox[0], id: "per_1", native: "per_2", call: undefined, message: undefined }];
  await tell(["attention", {}]);
  await expect(page.locator(CARD)).toBeVisible();
  await expect(asks.locator(LINE)).toBeVisible();
});

test("승인을 기다리는 호출: 누르고 있는 카드는 그 자리에 남고, 호출은 그래도 겹쳐 나오지 않는다", async ({ browser }) => {
  const world = asking();
  const { messages } = world;
  world.messages = messages.slice(0, -1);
  const { page, tell } = await open(browser, world);
  const seen = await watch(page);
  const asks = page.locator('[data-message-id="a2"]');
  const more = page.locator(CARD).getByRole("button").first();
  await more.focus();
  world.messages = messages;
  await tell(["detail", { key: world.focus }]);
  await expect(asks).toBeVisible();
  await page.waitForTimeout(200);
  await expect(more).toBeFocused();
  await expect(asks.locator(CARD)).toHaveCount(0);
  expect(await seen()).toEqual(["card 1, line 0"]);

  world.inbox = [];
  await tell(["attention", {}]);
  await expect(asks.locator(LINE)).toBeVisible();
  expect(await seen()).toEqual(["card 1, line 0", "card 0, line 1"]);
});

test("승인 요청으로 이동: 카드가 위나 아래로 벗어나면 보이고, 그려지지 않은 카드로도 간다", async ({ browser }) => {
  const world = asking();
  world.messages = [...world.messages, ...after()];
  const { page, tell } = await open(browser, world);
  const card = page.locator(CARD);

  // The end of the conversation is shown, and the card is above it.
  await expect(jump(page)).toHaveText("승인 요청으로 이동");
  await expect(toEnd(page)).toHaveCount(0);
  await jump(page).click();
  await expect(card).toBeFocused();
  expect(await within(card, scroller(page))).toBe(true);
  await expect(jump(page)).toHaveCount(0);
  // The next key is for the card, but answers nothing by itself.
  await page.keyboard.press("Enter");
  await page.keyboard.press("Tab");
  expect(await page.evaluate((card) => document.activeElement?.matches(`${card} button`), CARD)).toBe(true);
  await expect(card).toHaveCount(1);

  // Far above, the card is not drawn at all.
  await scrollTo(page, "top");
  await expect(jump(page)).toBeVisible();
  await expect(card).toHaveCount(0);
  await expect(toEnd(page)).toBeVisible();
  // With the keyboard: the button is a stop, and gives the focus to the card.
  await jump(page).focus();
  await page.keyboard.press("Enter");
  await expect(card).toBeFocused();
  expect(await within(card, scroller(page))).toBe(true);
  await expect(jump(page)).toHaveCount(0);

  // It stays where it is while the answer goes on.
  const at = (await card.boundingBox())!.y;
  world.messages = [...world.messages.slice(0, -1), { ...world.messages.at(-1)!, text: "네, 이어서 확인하겠습니다. ".repeat(160) }];
  await tell(["detail", { key: world.focus }]);
  await page.waitForTimeout(600);
  expect(Math.abs((await card.boundingBox())!.y - at)).toBeLessThanOrEqual(1);

  await toEnd(page).click();
  await expect(jump(page)).toBeVisible();
  world.inbox = [];
  await tell(["attention", {}]);
  await expect(jump(page)).toHaveCount(0);
});

test("승인 요청으로 이동: 글이 쉬지 않고 들어와 끝을 따라가는 중에 눌러도 카드에 머문다", async ({ browser }) => {
  const world = asking();
  world.messages = [...world.messages, ...after()];
  const { page } = await open(browser, world);
  const last = world.messages.at(-1)!;
  const { epoch } = world.snapshot.providers.find((p) => p.id === world.snapshot.sessions.find((s) => s.key === world.focus)!.provider)!;
  const below = () => scroller(page).evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
  await expect(jump(page)).toBeVisible();
  // A line with every frame, until the page is told to stop.
  await page.evaluate(([event, text]) => {
    const page = window as unknown as { ezTell(events: [string, string][]): void; ezLines: number; ezStop?: boolean };
    page.ezLines = 0;
    const say = () => {
      if (page.ezStop) return;
      page.ezTell([["text", JSON.stringify({ ...(event as object), text: text + "\n\n이어서 씁니다.".repeat(++page.ezLines) })]]);
      requestAnimationFrame(say);
    };
    say();
  }, [{ key: world.focus, providerEpoch: epoch, id: last.id, role: "assistant" }, last.text!] as const);
  const lines = () => page.evaluate(() => (window as unknown as { ezLines: number }).ezLines);
  // How fast the lines come depends on the machine, and is not what this is about.
  await expect.poll(lines, { timeout: 20_000 }).toBeGreaterThan(20);
  await expect.poll(below).toBeLessThanOrEqual(1);

  await jump(page).click();
  const pressed = await lines();
  await expect(page.locator(CARD)).toBeFocused();
  await expect.poll(lines, { timeout: 20_000 }).toBeGreaterThan(pressed + 30);
  await page.evaluate(() => { Object.assign(window, { ezStop: true }); });
  expect(await within(page.locator(CARD), scroller(page))).toBe(true);
  expect(await below()).toBeGreaterThan(200);
});

test("승인 요청으로 이동: 서브에이전트가 물으면 그 대화를 연다", async ({ browser }) => {
  const world = asking();
  const parent = world.snapshot.sessions.find((s) => s.key === world.focus)!;
  const child: Session = { ...parent, key: "oc~ses_child", native: "ses_child", parentNative: parent.native, title: "재시도 시험 작성하기" };
  world.snapshot.sessions.push(child);
  const [item] = world.inbox;
  const theirs: AttentionItem = { ...item, session: child.key };
  world.inbox = [theirs];
  const messages = world.messages.slice(-4);
  world.messages = world.messages.slice(0, -1);
  world.snapshot.progress[world.focus] = { ...world.snapshot.progress[world.focus], ask: { kind: "permission", agent: child.native, text: "go test", since: Date.now() - MINUTE } };
  const { page } = await open(browser, world, {
    reply: (_, { pathname }) => (decodeURIComponent(pathname) === `/api/sessions/${child.key}/messages` ? { epoch: "e", revision: 1, messages } : undefined),
  });
  await expect(page.locator(CARD)).toHaveCount(0);
  await jump(page).click();
  const pane = page.locator(`[data-session-key="${child.key}"]`);
  await expect(pane.locator(CARD)).toBeVisible();
  await expect(pane.locator("[data-request-jump]")).toHaveCount(0);
});

for (const [name, phone, size] of [["휴대폰", true], ["좁은 칸", false, { width: 1000, height: 640 }]] as const) {
  test(`승인 요청으로 이동: ${name}에서도 ‘맨 아래로’와 겹치지 않는다`, async ({ browser }) => {
    const world = asking();
    const [item] = world.inbox;
    // The longest label, with a number: the one that waits longest gives the word.
    world.inbox = [item, { ...item, id: "per_2", native: "per_2", call: undefined, message: undefined, since: item.since + 1 }];
    const { page } = await open(browser, world, { phone });
    if (size) await page.setViewportSize(size);
    await scrollTo(page, "top");
    await expect(jump(page)).toHaveText("승인 요청으로 이동2");
    await expect(toEnd(page)).toBeVisible();
    const [a, b] = [(await jump(page).boundingBox())!, (await toEnd(page).boundingBox())!];
    expect(a.x + a.width).toBeLessThanOrEqual(b.x);
    for (const button of [jump(page), toEnd(page)]) expect(await within(button, page.locator(`[data-session-key="${world.focus}"]`))).toBe(true);
    if (phone) {
      // A finger finds each of them over 44 pixels, and what is beside them too.
      const missed = await page.evaluate(() => {
        const found: string[] = [];
        for (const button of document.querySelectorAll<HTMLElement>('[data-request-jump], [aria-label="맨 아래로 이동"]')) {
          const { left, top, width, height } = button.getBoundingClientRect();
          for (const y of [top + height / 2 - 21, top + height / 2 + 21])
            for (const x of [left + 2, left + width / 2, left + width - 2])
              if (!button.contains(document.elementFromPoint(x, y))) found.push(`${button.textContent} at ${Math.round(x - left)},${Math.round(y - top)}`);
        }
        return found;
      });
      expect(missed).toEqual([]);
      await jump(page).tap();
    } else await jump(page).click();
    await expect(page.locator(CARD)).toBeFocused();
    expect(await within(page.locator(CARD), scroller(page))).toBe(true);
  });
}
