import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { ACTIVITY_TERMS } from "../src/lib/session-activity";
import { SESSION_CONTROL_TERMS } from "../src/lib/session-control-features";
import type { StateSnapshot } from "../src/lib/types";
import { openPrivateBrowser } from "./private-browser";
import { openSessionMenu } from "./session-page";

// The Native session features on the real pinned OpenCode versions (v0.8.0 ·
// Native 기능): a running shell tool shows its output as it prints, a model
// request waiting to be retried says so with a countdown, a blocking command
// moves to the background, and the conversation is compacted on request.
//
// Runs only with EZ_CODE_TEST_NATIVE=1, on an isolated instance
// (EZ_CODE_INSTANCE_ROOT) whose Providers answer from the fixture model:
//   "<marker> progress"   a shell tool printing probe-1 … probe-6, one a second
//   "<marker> background" a shell tool running `sleep 30; echo bg-done`
//   "<marker> retry"      HTTP 429 with Retry-After 6 s once, then FINISHED
//   a compaction          a valid summary
// EZ_NATIVE_LIVE is {"sessions": [{"provider", "version", "key", "marker"}]},
// one existing idle session per Provider. Each prompt is sent once, except
// progress, which is sent again at 390×844 for its own screenshot. The other
// phone screenshots are of the same moment, with the page resized: the retry
// and the compaction come from the session row, which a pane shows at once.
// With EZ_NATIVE_SCREENSHOTS set, PNGs are saved there (dark theme).

const enabled = () => process.env.EZ_CODE_TEST_NATIVE === "1";
const shots = process.env.EZ_NATIVE_SCREENSHOTS;

const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };
const FINISHED = "The native live check finished.";
/** The background command's `sleep`. */
const SLEEP_MS = 30_000;
const RUNNING = new Set(["running", "busy", "retry"]);

interface LiveSession {
  provider: string;
  version: string;
  key: string;
  marker: string;
}

/** The sessions to check, read inside the test so that a run without them collects nothing broken. */
function liveSessions(): LiveSession[] {
  let parsed: { sessions?: unknown };
  try {
    parsed = JSON.parse(process.env.EZ_NATIVE_LIVE ?? "");
  } catch {
    throw new Error('EZ_NATIVE_LIVE must be JSON: {"sessions": [{"provider", "version", "key", "marker"}]}');
  }
  const list = Array.isArray(parsed?.sessions) ? (parsed.sessions as Partial<LiveSession>[]) : [];
  const sessions = list.filter(
    (s): s is LiveSession =>
      Boolean(s && typeof s.provider === "string" && typeof s.version === "string" && typeof s.key === "string" && typeof s.marker === "string" && s.key && s.marker),
  );
  if (sessions.length === 0 || sessions.length !== list.length) {
    throw new Error("EZ_NATIVE_LIVE must list sessions with provider, version, key and marker");
  }
  return sessions;
}

/** A value inside a double-quoted CSS attribute selector. */
const css = (value: string) => value.replace(/["\\]/g, "\\$&");

const history = (pane: Locator) => pane.locator("[data-conversation-history]");
const runningShell = (pane: Locator) => pane.locator('[data-tool-card][data-tool-shell][data-tool-status="running"]');

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  await page.screenshot({ path: join(shots, name) });
}

/** Opens the session the way a notification does, and waits until it is not running. */
async function openSession(page: Page, base: string, key: string): Promise<Locator> {
  await page.goto(`${base}/?session=${encodeURIComponent(key)}`);
  const pane = page.locator(`[data-session-key="${css(key)}"]`);
  await expect(pane).toBeVisible({ timeout: 30_000 });
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 90_000 });
  return pane;
}

async function resize(page: Page, pane: Locator, size: { width: number; height: number }) {
  await page.setViewportSize(size);
  await expect(pane).toBeVisible({ timeout: 10_000 });
}

async function send(pane: Locator, text: string) {
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 90_000 });
  await pane.locator('textarea[placeholder*="메시지"]').fill(text);
  await pane.getByRole("button", { name: "메시지 보내기" }).click();
}

/** The session's newest message and its status as the Daemon reports them; null when a read fails. */
async function daemonView(page: Page, base: string, key: string) {
  const [messages, state] = await Promise.all([
    page.request.get(`${base}/api/sessions/${encodeURIComponent(key)}/messages`),
    page.request.get(`${base}/api/state`),
  ]);
  if (!messages.ok() || !state.ok()) return null;
  const list = ((await messages.json()) as { messages?: { id: string; role: string }[] }).messages ?? [];
  const row = ((await state.json()) as StateSnapshot).sessions?.find((s) => s.key === key);
  return { last: list[list.length - 1], status: row?.status ?? "" };
}

/** Nothing in the conversation pane is wider than the screen, and the new boxes wrap instead of scrolling sideways. */
async function expectNoSidewaysOverflow(pane: Locator) {
  const widths = await pane.evaluate((node) => {
    const el = node as HTMLElement;
    const scroller = el.querySelector<HTMLElement>("[data-conversation-history]");
    const boxes = [...el.querySelectorAll<HTMLElement>("[data-shell-output], [data-session-retry], [data-compaction], [data-background-tool]")];
    return {
      page: document.documentElement.scrollWidth - window.innerWidth,
      pane: el.scrollWidth - el.clientWidth,
      history: scroller ? scroller.scrollWidth - scroller.clientWidth : 0,
      boxes: boxes.map((b) => ({
        name: b.getAttributeNames().find((n) => n.startsWith("data-")) ?? b.tagName,
        inside: b.scrollWidth - b.clientWidth,
        right: Math.round(b.getBoundingClientRect().right - window.innerWidth),
      })),
    };
  });
  expect(widths.page, "the page does not scroll sideways").toBeLessThanOrEqual(0);
  expect(widths.pane, "the conversation pane is not wider than the screen").toBeLessThanOrEqual(1);
  expect(widths.history, "the transcript does not scroll sideways").toBeLessThanOrEqual(1);
  for (const box of widths.boxes) {
    expect(box.inside, `${box.name} wraps its content`).toBeLessThanOrEqual(1);
    expect(box.right, `${box.name} ends inside the screen`).toBeLessThanOrEqual(0);
  }
}

/** (1) The running shell tool shows probe-1, then probe-3, before the run ends; then it shows as finished. */
async function checkProgress(page: Page, pane: Locator, s: LiveSession, size: "desktop" | "mobile") {
  await send(pane, `${s.marker} progress`);
  // Built from the page: `has` is looked up inside each card.
  const card = runningShell(pane).filter({ has: page.locator('[data-shell-output="live"]') }).last();
  const live = card.locator('[data-shell-output="live"]');
  await expect(live).toContainText("probe-1", { timeout: 30_000 });
  const call = (await card.getAttribute("data-tool-call")) ?? "";
  expect(call, "the running shell part carries its call").not.toBe("");
  await expect(live).toContainText("probe-3", { timeout: 15_000 });
  if (size === "mobile") await expectNoSidewaysOverflow(pane);
  await shot(page, `native-progress-${s.version}-${size}.png`);

  await expect(pane.locator(`[data-tool-card][data-tool-call="${css(call)}"]`)).toHaveAttribute("data-tool-status", "done", { timeout: 30_000 });
  await expect(runningShell(pane)).toHaveCount(0);
  await expect(pane.locator('[data-shell-output="live"]')).toHaveCount(0);
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 30_000 });
}

/** (2) A request answered 429 once shows the retry ahead, with a countdown and why, then the reply. */
async function checkRetry(page: Page, pane: Locator, s: LiveSession) {
  await send(pane, `${s.marker} retry`);
  const indicator = pane.locator("[data-session-retry]");
  await expect(indicator).toContainText(ACTIVITY_TERMS.retryWaiting, { timeout: 30_000 });
  await expect(indicator).toContainText(/\d+번째 시도/);
  await expect(indicator).toContainText(/\d+초 후/);
  await expect(indicator.locator("[data-retry-reason]")).toHaveText(ACTIVITY_TERMS.rateLimited);
  await shot(page, `native-retry-${s.version}-desktop.png`);
  // The same moment on a phone, within the 6 s the retry waits (it may have
  // reached "다시 시도하는 중…" by then).
  await resize(page, pane, MOBILE);
  await expect(indicator).toBeVisible({ timeout: 3_000 });
  await expectNoSidewaysOverflow(pane);
  await shot(page, `native-retry-${s.version}-mobile.png`);
  await resize(page, pane, DESKTOP);

  // The reply may already be on screen from an earlier check: the newest row is the one that counts.
  await expect(pane.locator("[data-transcript-row]").last()).toContainText(FINISHED, { timeout: 60_000 });
  await expect(indicator).toHaveCount(0, { timeout: 30_000 });
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 30_000 });
}

/**
 * (3) `sleep 30` moves to the background from its card: the tool shows as
 * finished and the run ends without waiting for the command. Returns once the
 * run Native starts when the command has finished is over too.
 */
async function checkBackground(page: Page, base: string, pane: Locator, s: LiveSession) {
  await send(pane, `${s.marker} background`);
  const button = runningShell(pane).getByRole("button", { name: SESSION_CONTROL_TERMS.background });
  await expect(button).toBeVisible({ timeout: 30_000 });
  const startedAt = Date.now();
  const card = runningShell(pane).filter({ has: page.getByRole("button", { name: SESSION_CONTROL_TERMS.background }) }).last();
  const call = (await card.getAttribute("data-tool-call")) ?? "";
  expect(call, "the running shell part carries its call").not.toBe("");
  await button.click();
  await expect(page.getByText(SESSION_CONTROL_TERMS.backgroundDone)).toBeVisible({ timeout: 20_000 });

  await expect(pane.locator(`[data-tool-card][data-tool-call="${css(call)}"]`)).toHaveAttribute("data-tool-status", "done", { timeout: 20_000 });
  await expect(pane.getByRole("button", { name: SESSION_CONTROL_TERMS.background })).toHaveCount(0);
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 25_000 });
  expect(Date.now() - startedAt, "the run ended without waiting for the command").toBeLessThan(SLEEP_MS - 10_000);

  // When the command ends, Native starts a new run with its result. A
  // compaction meanwhile would be refused, and that run's start clears an
  // ended one: wait until it has come and gone.
  const settled = (await daemonView(page, base, s.key))?.last?.id ?? "";
  await expect
    .poll(
      async () => {
        const now = await daemonView(page, base, s.key);
        return Boolean(now?.last && now.last.id !== settled && now.last.role === "assistant" && !RUNNING.has(now.status));
      },
      { message: "the run after the background command ended", timeout: SLEEP_MS + 60_000, intervals: [1000] },
    )
    .toBe(true);
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 30_000 });
}

/** (4) "대화 압축" from the session's menu, after the question, ends with the conversation compacted. */
async function checkCompaction(page: Page, pane: Locator, s: LiveSession) {
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 90_000 });
  // The runs since the last compaction cleared its banner: what follows is this one's.
  await expect(pane.locator("[data-compaction]")).toHaveCount(0);
  await openSessionMenu(pane);
  const item = page.getByRole("menuitem", { name: SESSION_CONTROL_TERMS.compact });
  await expect(item).toBeVisible();
  await expect(item, "대화 압축 is enabled for an idle session").not.toHaveAttribute("data-disabled");
  await item.click();

  const dialog = page.getByRole("dialog", { name: SESSION_CONTROL_TERMS.compactTitle });
  await expect(dialog).toContainText(SESSION_CONTROL_TERMS.compactText);
  await expect(dialog.getByRole("button", { name: SESSION_CONTROL_TERMS.compactCancel, exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: SESSION_CONTROL_TERMS.compactConfirm, exact: true }).click();
  await expect(dialog).toHaveCount(0, { timeout: 30_000 });

  // It may pass through "대화를 압축하는 중…" too quickly to see; the end is what counts.
  const outcome = pane.locator('[data-compaction="ended"], [data-compaction="failed"]');
  await expect(outcome).toBeVisible({ timeout: 90_000 });
  await expect(outcome, "the compaction ended (not failed)").toHaveAttribute("data-compaction", "ended");
  await expect(outcome).toContainText("대화를 압축했습니다.");
  await expect(outcome).toContainText(ACTIVITY_TERMS.compacted);
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 60_000 });
  // Still there once the run it made is over.
  await expect(outcome).toHaveAttribute("data-compaction", "ended");
  await shot(page, `native-compaction-${s.version}-desktop.png`);

  await resize(page, pane, MOBILE);
  await expect(outcome).toBeVisible();
  await expect(outcome).toHaveAttribute("data-compaction", "ended");
  await expectNoSidewaysOverflow(pane);
  await shot(page, `native-compaction-${s.version}-mobile.png`);
  await resize(page, pane, DESKTOP);
}

test.describe("Native 기능", () => {
  test.skip(!enabled(), "Run with EZ_CODE_TEST_NATIVE=1 and EZ_NATIVE_LIVE on an isolated instance");

  test("실행 중인 셸 출력, 재시도 예정, 백그라운드 전환, 대화 압축: 등록된 각 OpenCode 버전, 데스크톱과 390×844", async ({ page }) => {
    const sessions = liveSessions();
    test.setTimeout(60_000 + sessions.length * 300_000);
    await page.setViewportSize(DESKTOP);
    await page.emulateMedia({ colorScheme: "dark" });
    const { base } = await openPrivateBrowser(page);
    for (const s of sessions) {
      await test.step(`${s.version} (${s.provider})`, async () => {
        const pane = await openSession(page, base, s.key);
        await test.step("셸 출력 (데스크톱)", () => checkProgress(page, pane, s, "desktop"));
        await test.step("셸 출력 (390×844)", async () => {
          await resize(page, pane, MOBILE);
          await checkProgress(page, pane, s, "mobile");
          await resize(page, pane, DESKTOP);
        });
        await test.step("재시도 예정", () => checkRetry(page, pane, s));
        await test.step("백그라운드로 전환", () => checkBackground(page, base, pane, s));
        await test.step("대화 압축", () => checkCompaction(page, pane, s));
      });
    }
  });
});
