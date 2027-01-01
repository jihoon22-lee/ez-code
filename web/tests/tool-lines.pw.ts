// The steps of a running answer, in the built app: lines do not come and go
// while call follows call, and what the reader opened stays where it was.
// The Daemon is this file: it changes the history and tells the page so.
import { expect, test, type Browser, type Page } from "@playwright/test";
import type { ConversationPart, Message } from "../src/lib/types";
import { screenWorld, type ScreenWorld } from "./screen-fixture";
import { openScreen } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

test.describe.configure({ mode: "parallel" });

const tool = (id: string, name: string, over: Partial<ConversationPart> = {}): ConversationPart => ({ id, call: id, kind: "tool", name, status: "completed", ...over });
const NAMES = ["read", "grep", "read", "edit", "bash"];
const call = (i: number, over: Partial<ConversationPart> = {}) => {
  const name = NAMES[i % NAMES.length];
  const about: Partial<ConversationPart> =
    name === "bash" ? { input: { command: `make step-${i}` }, output: over.status ? undefined : "ok\n".repeat(12) }
    : name === "grep" ? { input: { pattern: `name_${i}` }, output: "a.go:1" }
    : name === "edit" ? { path: `src/${i}.go`, files: [{ path: `src/${i}.go`, what: "change", added: 3, deleted: 1 }], diff: `--- src/${i}.go\n+++ src/${i}.go\n@@ -1,2 +1,4 @@\n a\n-b\n+c\n+d\n+e` }
    : { path: `src/${i}.go` };
  return tool(`c${i}`, name, { ...about, ...over });
};
const thought = (i: number): ConversationPart => ({ id: `t${i}`, kind: "reasoning", status: "completed", detail: `${i}번째 단계를 생각한다.` });

interface Talk {
  page: Page;
  /** Has the page read the answer with these parts. */
  write(parts: ConversationPart[]): Promise<void>;
}

/** A session at work, whose last answer has `parts`, with a long conversation above it. */
async function atWork(browser: Browser, parts: ConversationPart[], { phone = false, turns = 12 } = {}): Promise<Talk> {
  const now = Date.now();
  const world: ScreenWorld = screenWorld(now, daemonFeatures());
  const { focus } = world;
  world.inbox = world.inbox.filter((item) => item.session !== focus);
  world.snapshot.progress[focus] = { ...world.snapshot.progress[focus], state: "working", ask: undefined, phase: "tool" };
  const before: Message[] = Array.from({ length: turns * 2 }, (_, i) => ({
    id: `m${String(i).padStart(3, "0")}`,
    role: i % 2 ? "assistant" : "user",
    created: now - (turns * 2 - i + 5) * 60_000,
    completed: i % 2 ? now - (turns * 2 - i + 4) * 60_000 : undefined,
    text: `${i}번째 글입니다. `.repeat(i % 2 ? 12 : 2),
    ...(i % 2 ? { finish: "stop" } : {}),
  }));
  const answer = (parts: ConversationPart[]): Message[] => [
    ...before,
    { id: "m900", role: "user", created: now - 60_000, text: "전부 고쳐줘." },
    { id: "m901", role: "assistant", created: now - 50_000, text: "", parts },
  ];
  world.messages = answer(parts);
  const { page, tell } = await openScreen(browser, world, { phone, ready: "메시지 보내기" });
  return {
    page,
    write: async (parts) => {
      world.messages = answer(parts);
      await tell(["detail", { key: focus }]);
    },
  };
}

/** Notes, on every frame, how many lines the last answer has and how high it is. */
async function watch(page: Page) {
  await page.evaluate(() => {
    const seen: [lines: number, height: number][] = [];
    (window as unknown as { __seen: typeof seen }).__seen = seen;
    const look = () => {
      const turn = document.querySelector('[data-message-id="m901"]');
      if (turn) {
        const now: [number, number] = [turn.querySelectorAll("[data-line]").length, Math.round(turn.getBoundingClientRect().height)];
        const last = seen.at(-1);
        if (!last || last[0] !== now[0] || last[1] !== now[1]) seen.push(now);
      }
      requestAnimationFrame(look);
    };
    look();
  });
  return () => page.evaluate(() => (window as unknown as { __seen: [number, number][] }).__seen);
}

for (const thinks of [false, true]) {
  test(`도구 줄: 호출 40개가 빠르게 이어져도 줄의 수와 높이가 되돌아가지 않는다${thinks ? " (생각 사이)" : ""}`, async ({ browser }) => {
    const parts = thinks ? [thought(0)] : [];
    const { page, write } = await atWork(browser, [...parts, call(0, { status: "running" })]);
    const seen = await watch(page);
    for (let i = 0; i < 40; i++) {
      if (i) {
        if (thinks) {
          parts.push(thought(i));
          await write(parts);
          await page.waitForTimeout(40);
        }
        await write([...parts, call(i, { status: "running" })]);
      }
      await page.waitForTimeout(50);
      parts.push(call(i));
      await write(parts);
      await page.waitForTimeout(50);
    }
    await expect(page.locator('[data-tool-call="c39"]')).toBeVisible();
    await page.waitForTimeout(500);
    const steps = await seen();
    steps.slice(1).forEach(([lines, height], i) => {
      expect(lines, JSON.stringify(steps)).toBeGreaterThanOrEqual(steps[i][0]);
      expect(height, JSON.stringify(steps)).toBeGreaterThanOrEqual(steps[i][1]);
    });
    // One line for all that is over, and one for the step it is at.
    await expect(page.locator('[data-message-id="m901"] [data-line]')).toHaveCount(2);
    await expect(page.locator('[data-message-id="m901"] [data-tool-cluster]')).toHaveAttribute("data-tool-cluster-count", thinks ? "79" : "39");
  });
}

for (const phone of [false, true]) {
  test(`도구 줄: 펼쳐 읽던 것은 일이 이어져도 그 자리에 있고, 멀리 갔다 와도 펼쳐져 있다 (${phone ? "모바일" : "데스크톱"})`, async ({ browser }) => {
    const parts = Array.from({ length: 9 }, (_, i) => call(i));
    const { page, write } = await atWork(browser, parts, { phone });
    const press = (selector: string) => {
      const head = page.locator(`${selector} button[aria-expanded]`).first();
      return phone ? head.tap() : head.click();
    };
    const group = '[data-message-id="m901"] [data-tool-cluster]';
    await press(group);
    await press(`${group} [data-tool-call="c3"]`);
    const diff = page.locator('[data-tool-call="c3"] pre');
    await expect(diff).toContainText("+e");
    await page.waitForTimeout(300);
    const at = async () => Math.round((await diff.boundingBox())!.y);
    const before = await at();
    for (let i = 9; i < 16; i++) {
      parts.push(call(i));
      await write([...parts, call(i + 1, { status: "running" })]);
      await page.waitForTimeout(420);
      expect(Math.abs((await at()) - before), `${i}`).toBeLessThanOrEqual(1);
    }
    // What came after it is a line of its own.
    await expect(page.locator('[data-message-id="m901"] [data-tool-cluster-count]').first()).toHaveAttribute("data-tool-cluster-count", "8");
    await expect(page.locator('[data-message-id="m901"] [data-tool-cluster]')).toHaveCount(2);

    const scroller = page.locator("[data-conversation-history]");
    await scroller.evaluate((el) => void (el.scrollTop = 0));
    await expect(page.locator('[data-message-id="m901"]')).toHaveCount(0);
    await scroller.evaluate((el) => void (el.scrollTop = el.scrollHeight));
    await expect(diff).toContainText("+e");
    await expect(page.locator('[data-tool-call="c2"] button[aria-expanded="true"]')).toHaveCount(0);
  });
}
