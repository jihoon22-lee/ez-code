// What is known of a turn and can be done with it, in the built app: a desktop
// shows it while the turn is pointed at, and nothing moves for that; a touch
// screen has one button as large as a finger, which covers nothing.
import { expect, test, type Browser, type Locator } from "@playwright/test";
import type { Message } from "../src/lib/types";
import { screenWorld } from "./screen-fixture";
import { openScreen } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

test.describe.configure({ mode: "parallel" });

const MODELS = ["claude-sonnet-4-5", "claude-sonnet-4-5", "gpt-5-codex", "gpt-5-codex"];
const EDGED = {
  ".ez-code-block": "```go\nconst first = 2 * time.Second\n```",
  table: "| 시도 | 간격 |\n| --- | --- |\n| 1 | 2초 |",
  "[data-rich-card]": "```a2ui\n" + JSON.stringify({ kind: "panel", title: "점검 결과", fallback: "72%", blocks: [{ kind: "progress", label: "시험", value: 72 }] }) + "\n```",
  "[data-mermaid-diagram]": "```mermaid\nflowchart LR\n  A --> B\n```",
};
const WORDS = "재시도 간격을 한 곳으로 모았고, 첫 번째 시도는 2초 뒤에, 두 번째 시도는 8초 뒤에 합니다. ";

async function conversation(browser: Browser, phone = false, answers?: string[]) {
  const now = Date.now();
  const world = screenWorld(now, daemonFeatures());
  world.inbox = world.inbox.filter((item) => item.session !== world.focus);
  world.snapshot.progress[world.focus] = { state: "idle" };
  world.snapshot.sessions = world.snapshot.sessions.map((s) => (s.key === world.focus ? { ...s, status: "idle" } : s));
  world.messages = MODELS.flatMap((model, i): Message[] => {
    const created = now - (MODELS.length - i) * 300_000;
    const text = answers?.[i] ?? (i % 2 ? WORDS.repeat(3) : `${EDGED[".ez-code-block"]}\n\n${WORDS}`);
    return [
      { id: `m${i}a`, role: "user", created, text: i % 2 ? WORDS.repeat(2) : "고쳐줘." },
      {
        id: `m${i}b`, role: "assistant", created: created + 1000, completed: created + 21_000, model: `vendor/${model}`, finish: "stop", text,
        usage: { input: 900, output: 400, total: 1300 }, timing: { source: "live", durationMs: 20_000, ttftMs: 1200, genMs: 9000, toolMs: 2000 },
      },
    ];
  });
  const { page } = await openScreen(browser, world, { phone, ready: "메시지 보내기" });
  const turn = (id: string) => page.locator(`[data-message-id="${id}"]`);
  await expect(turn("m3b")).toBeVisible();
  await page.waitForTimeout(300);
  /** Scrolls up to a turn: what is far from the frame is not drawn. */
  const upTo = async (id: string) => {
    await expect(async () => {
      if (!(await turn(id).count())) await page.locator("[data-conversation-history]").evaluate((el) => { el.scrollTop -= el.clientHeight / 2; });
      await turn(id).evaluate((el) => el.scrollIntoView({ block: "center" }), undefined, { timeout: 500 });
    }).toPass();
    return turn(id);
  };
  return { page, turn, upTo };
}

/** What of a line is seen: opacity is that of the element and all around it. */
const seen = (line: Locator) =>
  line.evaluate((el) => {
    const shown = (node: Element | null): number => (node && node !== document.body ? Number(getComputedStyle(node).opacity) * shown(node.parentElement) : 1);
    return [...el.children].filter((child) => shown(child) > 0.99).map((child) => child.textContent ?? "");
  });
const boxes = (turns: Locator) => turns.evaluateAll((els) => els.map((el) => { const { top, height } = el.getBoundingClientRect(); return [Math.round(top * 10), Math.round(height * 10)]; }));

test("턴의 머리줄: 가리키면 보이고, 그래도 아무것도 움직이지 않는다", async ({ browser }) => {
  const { page, turn } = await conversation(browser);
  const all = page.locator("[data-message-id]");
  const head = (id: string) => turn(id).locator("[data-turn-head]");
  await page.mouse.move(2, 2);
  const before = await boxes(all);
  expect(await seen(head("m3b"))).toEqual([]);

  await turn("m3b").hover();
  await expect.poll(async () => (await seen(head("m3b"))).length).toBe(4);
  expect(await boxes(all)).toEqual(before);
  await expect(head("m3b")).toContainText(/^gpt-5-codex· OpenCode · .+ · 1\.3k tok ·TTFT 1\.20s · 44\.4 tok\/s · 20\.0s다시 시도복사$/);
  expect(await seen(head("m3a"))).toEqual([]);

  // The same with the keyboard: the first stop in the turn brings its line.
  await page.mouse.move(2, 2);
  await turn("m3a").locator("[data-turn-menu]").focus();
  await page.keyboard.press("Tab");
  await expect(head("m3b").locator("[data-turn-perf]")).toBeFocused();
  expect(await seen(head("m3b"))).toHaveLength(4);
  expect(await boxes(all)).toEqual(before);

  // The line stays while the menu is open, although the pointer is elsewhere.
  for (let i = 0; i < 3; i++) await page.keyboard.press("Tab");
  await expect(head("m3b").getByRole("button", { name: "응답 메뉴" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("menu", { name: "응답 메뉴" })).toBeVisible();
  expect(await seen(head("m3b"))).toHaveLength(4);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
});

test("턴의 머리줄: 모델 이름은 앞의 답변과 달라진 답변에만 늘 보인다", async ({ browser }) => {
  const { page, upTo } = await conversation(browser);
  await page.mouse.move(2, 2);
  const shown: string[][] = [];
  for (const id of ["m3b", "m2b", "m1b", "m0b"]) shown.push(await seen((await upTo(id)).locator("[data-turn-head]")));
  expect(shown).toEqual([[], ["gpt-5-codex"], [], []]);
});

test("턴의 버튼: 휴대폰에서는 턴마다 하나이고, 글을 가리지 않는다", async ({ browser }) => {
  const { page, turn, upTo } = await conversation(browser, true);
  await upTo("m2b");
  await turn("m2b").getByRole("button", { name: "응답 메뉴" }).tap();
  const menu = page.getByRole("menu", { name: "응답 메뉴" });
  await expect(menu).toContainText(/gpt-5-codex · OpenCode · 1\.3k tok · TTFT 1\.20s · 44\.4 tok\/s · 20\.0s/);
  await menu.getByText("응답 성능 상세").tap();
  await expect(turn("m2b").locator("[data-turn-perf-detail]")).toContainText("도구 실행 2.0s");

  // Text goes around the button. A code block cannot, and keeps the whole width below it.
  const beside = async (id: string, what: string) =>
    (await upTo(id)).evaluate((el, selector) => {
      const button = el.querySelector("[data-turn-menu]")!.getBoundingClientRect();
      const block = el.querySelector(selector)!.getBoundingClientRect();
      const { paddingLeft, paddingRight } = getComputedStyle(el);
      return { whole: Math.abs(el.clientWidth - parseFloat(paddingLeft) - parseFloat(paddingRight) - block.width) < 1, below: block.top > button.top + button.height / 2 };
    }, what);
  expect(await beside("m3b", "p")).toEqual({ whole: true, below: false });

  for (const id of ["m3b", "m3a", "m2b", "m2a", "m1b", "m1a", "m0b", "m0a"]) {
    const found = await (await upTo(id)).evaluate((el) => {
      const button = el.querySelector("[data-turn-menu]")!.getBoundingClientRect();
      // Every line of text as it is drawn, and where a finger finds the button.
      const lines: DOMRect[] = [];
      const texts = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      for (let node = texts.nextNode(); node; node = texts.nextNode()) {
        const range = document.createRange();
        range.selectNodeContents(node);
        lines.push(...range.getClientRects());
      }
      const hit = document.elementFromPoint(button.left + button.width / 2, button.top + button.height / 2);
      return {
        size: [button.width, button.height],
        covered: lines.filter((r) => r.width > 1 && r.left < button.right - 1 && r.right > button.left + 1 && r.top < button.bottom - 1 && r.bottom > button.top + 1).length,
        hit: Boolean(hit?.closest("[data-turn-menu]")),
        buttons: el.querySelectorAll("button[data-turn-menu], [data-turn-head] button").length,
        wide: el.scrollWidth <= el.clientWidth && button.right <= innerWidth && button.left >= 0,
      };
    });
    expect(found, id).toEqual({ size: [44, 44], covered: 0, hit: true, buttons: 1, wide: true });
  }
  expect(await beside("m0b", ".ez-code-block")).toEqual({ whole: true, below: true });
});

test("턴의 버튼: 한 줄 답변 뒤의 코드, 표, 카드도 휴대폰에서 턴의 폭을 다 쓴다", async ({ browser }) => {
  const { upTo } = await conversation(browser, true, Object.values(EDGED).map((block) => `정리했습니다.\n\n${block}`));
  for (const [i, selector] of Object.keys(EDGED).entries()) {
    const turn = await upTo(`m${i}b`);
    await expect(turn.locator(selector)).toBeVisible();
    const found = await turn.evaluate((el, selector) => {
      const button = el.querySelector("[data-turn-menu]")!.getBoundingClientRect();
      const words = el.querySelector("p")!.getBoundingClientRect();
      const block = el.querySelector(selector)!.getBoundingClientRect();
      return { beside: words.top < button.bottom && words.bottom > button.top, below: block.top >= button.bottom - 1, left: block.left - words.left, short: words.right - block.right };
    }, selector);
    // The third answer comes from another model: its name stands beside the button, its text below.
    expect(found, selector).toMatchObject({ beside: i !== 2, below: true });
    expect(Math.abs(found.left), selector).toBeLessThan(1.5);
    if (selector !== "table") expect(Math.abs(found.short), selector).toBeLessThan(1.5);
  }
});
