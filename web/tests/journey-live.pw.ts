import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { startNetworkCutProxy, type NetworkCutProxy } from "./network-cut-proxy";
import { openPrivateBrowser } from "./private-browser";
import { atRest, openTool, sessionMenu } from "./session-page";

// The browser half of the journey (scripts/journey-test.py): what a user of an
// externally registered OpenCode does in the app, on desktop (1440×900) and
// on a phone (390×844). The harness has already walked each session through
// the Daemon API and restarted the Daemon; this opens the same sessions.
//
// Runs only with EZ_CODE_TEST_JOURNEY=1 on the harness's isolated instance.
// EZ_JOURNEY_LIVE is {"sessions": [{version, key, title, project, real,
// contextUsage, prompts and mobile: {plain, reasoning, edit, approval}}]},
// one set per size (contextUsage: the Provider serves the session's context
// window usage; cut: a slow answer the desktop run loses the network during;
// workspace: the session's workspace directory):
// the prompts the harness's model answers (with a real model, `real` is true
// and the reasoning block may be absent). With EZ_JOURNEY_SCREENSHOTS set,
// desktop-*.png and mobile-*.png are saved there.

const enabled = () => process.env.EZ_CODE_TEST_JOURNEY === "1";
const shots = process.env.EZ_JOURNEY_SCREENSHOTS;

const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };

interface JourneySession {
  version: string;
  key: string;
  title: string;
  project: string;
  real: boolean;
  contextUsage: boolean;
  prompts: { plain: string; reasoning: string; edit: string; approval: string };
  mobile: { plain: string; reasoning: string; edit: string; approval: string };
  cut: string;
  workspace: string;
}

function journeySessions(): JourneySession[] {
  const parsed = JSON.parse(process.env.EZ_JOURNEY_LIVE ?? "{}") as { sessions?: JourneySession[] };
  const sessions = parsed.sessions ?? [];
  if (sessions.length === 0 || sessions.some((s) => !s.key || !s.prompts?.plain || !s.mobile?.approval || !s.cut || !s.workspace)) {
    throw new Error("EZ_JOURNEY_LIVE must list the harness's sessions and their prompts");
  }
  return sessions;
}

const css = (value: string) => value.replace(/["\\]/g, "\\$&");
const history = (pane: Locator) => pane.locator("[data-conversation-history]");

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  await page.screenshot({ path: join(shots, name) });
}

/** The newest message the Daemon has for the session; null when a read fails. */
async function lastMessage(page: Page, base: string, key: string) {
  const res = await page.request.get(`${base}/api/sessions/${encodeURIComponent(key)}/messages`);
  if (!res.ok()) return null;
  const list = ((await res.json()) as { messages?: { id: string; role: string; text: string }[] }).messages ?? [];
  return list[list.length - 1] ?? null;
}

/** From the overview: the Project is listed, and the session opens from it. */
async function openFromOverview(page: Page, base: string, s: JourneySession, size: Size): Promise<Locator> {
  // A browser that has been here before restores its last session; the
  // overview is one action away from anywhere (AGENTS.md).
  await page.goto(base);
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(page.getByText(s.project).first()).toBeVisible({ timeout: 30_000 });
  await shot(page, `${size}-${s.version}-overview.png`);
  await page.getByText(s.title, { exact: true }).first().click();
  const pane = page.locator(`[data-session-key="${css(s.key)}"]`);
  await expect(pane).toBeVisible({ timeout: 30_000 });
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 90_000 });
  // The restart cut an answer of this session (journey-cut.pw.ts saw the
  // notice); runs have ended since, so the conversation no longer says so.
  await expect(pane.locator("[data-message-id]").first()).toBeVisible({ timeout: 30_000 });
  await expect(pane.locator("[data-run-cut]")).toHaveCount(0);
  return pane;
}

/** Sends from the composer and waits until a new answer is in the history and the pane is idle. */
async function send(page: Page, base: string, pane: Locator, key: string, text: string, timeout = 90_000) {
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout });
  const before = (await lastMessage(page, base, key))?.id ?? "";
  await pane.locator('textarea[placeholder*="메시지"]').fill(text);
  await pane.getByRole("button", { name: "메시지 보내기" }).click();
  await expect(pane.getByText(text, { exact: true }).last()).toBeVisible({ timeout: 30_000 });
  return before;
}

async function settled(page: Page, base: string, pane: Locator, key: string, before: string, timeout = 90_000) {
  await expect
    .poll(async () => {
      const last = await lastMessage(page, base, key);
      return Boolean(last && last.id !== before && last.role === "assistant");
    }, { message: "the answer reached the history", timeout, intervals: [500] })
    .toBe(true);
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout });
}

type Size = "desktop" | "mobile";

/**
 * The workspace tools: the right sidebar on desktop, a full-screen sheet over
 * the conversation on a phone (AppShell.tsx; the sheet is the dialog
 * "작업 경로 도구", the sidebar has no accessible name).
 */
function toolsPanel(page: Page, size: Size) {
  return size === "mobile"
    ? page.locator("div.fixed.inset-0").filter({ has: page.getByRole("button", { name: "우측 도구 닫기" }) })
    : page.locator("#right-sidebar");
}

async function openTools(page: Page, size: Size) {
  const panel = toolsPanel(page, size);
  if (size === "mobile") {
    await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경" }).click();
  } else if (!(await panel.isVisible())) {
    await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  }
  await expect(panel).toBeVisible();
  return panel;
}

/** On a phone, closing the tools returns to the conversation (AGENTS.md). */
async function closeTools(page: Page, pane: Locator, size: Size) {
  if (size !== "mobile") return;
  await page.getByRole("button", { name: "우측 도구 닫기" }).click();
  await expect(toolsPanel(page, size)).toBeHidden();
  await expect(pane.locator('textarea[placeholder*="메시지"]')).toBeVisible();
  await expect(history(pane)).toBeVisible();
}

/** Prompts from the composer: each answer renders as the newest row, with its thought, the lines of its steps and its approval card. */
async function conversation(page: Page, base: string, pane: Locator, s: JourneySession, size: Size, prompts: JourneySession["prompts"]) {
  const newest = () => pane.locator("[data-transcript-row]").last();
  let before = await send(page, base, pane, s.key, prompts.plain);
  await settled(page, base, pane, s.key, before);
  await expect(newest()).not.toBeEmpty();

  before = await send(page, base, pane, s.key, prompts.reasoning);
  await settled(page, base, pane, s.key, before);
  const reasoning = newest().locator("[data-reasoning-card]").getByRole("button");
  if (s.real) {
    test.info().annotations.push({ type: "reasoning", description: `${s.version} ${size}: ${(await reasoning.count()) > 0 ? "shown" : "absent"} (real model)` });
  } else {
    await expect(reasoning).toBeVisible();
    await reasoning.click(); // opened, so the screenshot shows it
  }
  await shot(page, `${size}-${s.version}-reasoning.png`);

  before = await send(page, base, pane, s.key, prompts.edit);
  await settled(page, base, pane, s.key, before);
  const cluster = newest().locator("[data-tool-cluster]").first();
  if ((await cluster.count()) > 0) {
    await expect(cluster).toBeVisible();
    await cluster.locator("button").first().click();
  }
  const cards = newest().locator("[data-tool-card]");
  await expect(cards.first()).toBeVisible();
  await expect(cards.first()).toHaveAttribute("data-tool-status", "done");
  await shot(page, `${size}-${s.version}-conversation.png`);

  before = await send(page, base, pane, s.key, prompts.approval);
  const allow = pane.getByRole("button", { name: /이번만 허용/ }).first();
  await expect(allow).toBeVisible({ timeout: 60_000 });
  await shot(page, `${size}-${s.version}-approval.png`);
  await allow.click();
  await expect(allow).toBeHidden({ timeout: 30_000 });
  await settled(page, base, pane, s.key, before);
}

/**
 * What changed stands in the title line, on a phone at the bottom of the
 * screen, and leads to the tool: it lists the file the edit chain wrote, and
 * its review shows the hunk.
 */
async function gitReview(page: Page, pane: Locator, s: JourneySession, size: Size) {
  const panel = toolsPanel(page, size);
  const changed = size === "mobile"
    ? page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: /^변경 커밋하지 않은 파일 \d+개$/ })
    : pane.locator("[data-change-chip]");
  await expect(changed).toHaveText(/^변경 \d+/, { timeout: 30_000 });
  await changed.click();
  await expect(panel.getByRole("tab", { name: "변경", exact: true })).toHaveAttribute("aria-selected", "true");
  await expect(panel.getByText("journey.txt", { exact: true }).first()).toBeVisible({ timeout: 30_000 });
  await shot(page, `${size}-${s.version}-git.png`);
  await panel.getByRole("button", { name: "검토", exact: true }).click();
  const review = page.getByRole("dialog", { name: "변경 사항 리뷰" });
  await expect(review).toBeVisible();
  // On a phone the files are in a drawer, and the bar that opens it names the current one.
  if (size === "mobile") await review.getByRole("button", { expanded: false }).click();
  await review.getByTitle("journey.txt", { exact: true }).last().click();
  await expect(review.getByText(/^@@ /).first()).toBeVisible({ timeout: 30_000 });
  await shot(page, `${size}-${s.version}-diff.png`);
  await review.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(review).toHaveCount(0);
  await closeTools(page, pane, size);
}

/** The terminal tool runs a command in the workspace. */
async function terminal(page: Page, pane: Locator, s: JourneySession, size: Size) {
  const panel = await openTools(page, size);
  await panel.getByRole("tab", { name: "터미널", exact: true }).click();
  await panel.getByRole("button", { name: "새 터미널 열기" }).click();
  const tabs = page.getByRole("button", { name: /^터미널 \d+ 닫기$/ });
  await expect(tabs).toHaveCount(1);
  const token = `journey-browser-${Date.now().toString(36)}`;
  await panel.locator(".xterm:visible textarea").first().focus();
  // The shell computes the suffix, so only its output, not the typed line, has it.
  await page.keyboard.type(`echo ${token}-$((40+2))\n`);
  await expect(panel.locator(".xterm:visible .xterm-rows")).toContainText(`${token}-42`, { timeout: 15_000 });
  await shot(page, `${size}-${s.version}-terminal.png`);
  await tabs.first().click();
  await page.getByRole("dialog", { name: "실행 중인 터미널 닫기" }).getByRole("button", { name: "터미널 닫기", exact: true }).click();
  await expect(tabs).toHaveCount(0);
  await closeTools(page, pane, size);
}

/**
 * The usage tool shows the session's context window where the Provider
 * serves it (a bar of measured against limit, the compaction trigger, the
 * largest parts), and nothing where it does not.
 */
async function contextUsage(page: Page, base: string, pane: Locator, s: JourneySession, size: Size) {
  // What the Daemon answers. The panel may have asked already: the tools can
  // open on the usage tab the last journey left selected.
  const response = await page.request.get(`${base}/api/sessions/${encodeURIComponent(s.key)}/context-usage`);
  expect(response.status()).toBe(s.contextUsage ? 200 : 409);
  const panel = await openTools(page, size);
  await openTool(panel, "사용량");
  const section = panel.locator("[data-context-usage]");
  // The figure the usage ledger derives from the session's last turn. It is
  // shown where the Provider does not measure the window itself, and gives
  // way where it does: one figure for the window, not two that disagree.
  const fromLedger = panel.getByText("컨텍스트 창 (마지막 턴)", { exact: true });
  if (!s.contextUsage) {
    await expect(panel.getByText("프로젝트 사용량", { exact: true })).toBeVisible();
    await expect(section).toHaveCount(0);
    if (!s.real) await expect(fromLedger).toBeVisible({ timeout: 30_000 });
    await closeTools(page, pane, size);
    return;
  }
  await expect(section).toBeVisible({ timeout: 30_000 });
  await expect(section.getByRole("heading", { name: "컨텍스트 사용량" })).toBeVisible();
  await expect(panel.getByText("이 세션", { exact: true })).toBeVisible({ timeout: 30_000 });
  await expect(fromLedger).toHaveCount(0);
  if (!s.real) {
    // The fixture model reports 10 input tokens against its 200,000 limit and a trigger at 170,000.
    await expect(section).toContainText("10 / 200K · <1%");
    await expect(section.getByRole("meter")).toBeVisible();
    await expect(section).toContainText("자동 압축 지점 170K");
    await expect(section.getByRole("list", { name: "구성" }).getByRole("listitem")).toHaveCount(4);
  }
  await section.scrollIntoViewIfNeeded();
  await shot(page, `${size}-${s.version}-context-usage.png`);
  await closeTools(page, pane, size);
}

/**
 * The browser loses the network while an answer streams and the Git tool is
 * open. Meanwhile the answer ends and a file appears in the workspace. Once
 * the network is back, the same page (no reload) shows the whole answer, an
 * idle session and the new file in the Git tool.
 */
async function networkCut(page: Page, base: string, pane: Locator, s: JourneySession, network: NetworkCutProxy) {
  if (s.real) {
    test.info().annotations.push({ type: "network cut", description: `${s.version}: skipped (fixture only)` });
    return;
  }
  const panel = await openTools(page, "desktop");
  await panel.getByRole("tab", { name: "변경", exact: true }).click();
  await expect(panel.getByText("journey.txt", { exact: true }).first()).toBeVisible({ timeout: 30_000 });
  const marker = `journey-no-reload-${Date.now().toString(36)}`;
  await page.evaluate((m) => ((window as unknown as { journeyMarker: string }).journeyMarker = m), marker);
  const status = page.locator("[data-stream-status]").first();
  await expect(status).toHaveAttribute("data-stream-status", "open");

  // While the network is cut, the Daemon is asked outside the browser.
  const cookie = (await page.context().cookies(base)).map((c) => `${c.name}=${c.value}`).join("; ");
  const daemon = async (path: string) => {
    const res = await fetch(base + path, { headers: { cookie } });
    expect(res.ok, path).toBe(true);
    return res.json();
  };
  const last = async () => {
    const list = ((await daemon(`/api/sessions/${encodeURIComponent(s.key)}/messages`)) as { messages?: { id: string; role: string; text: string }[] }).messages ?? [];
    return list[list.length - 1] ?? null;
  };

  const before = await send(page, base, pane, s.key, s.cut);
  await expect(history(pane)).toHaveAttribute("data-live", "running", { timeout: 30_000 });
  await expect(pane.getByText(/tick \d+/).last()).toBeVisible({ timeout: 30_000 });
  // The browser goes offline and every connection it has is reset.
  await page.context().setOffline(true);
  network.cut();
  // The cut is real: the app noticed it lost the Daemon.
  await expect(status).toHaveAttribute("data-stream-status", "reconnecting", { timeout: 60_000 });
  const file = `network-cut-${s.version}.txt`;
  writeFileSync(join(s.workspace, file), "written while the browser was offline\n");
  await expect
    .poll(async () => {
      const message = await last();
      return Boolean(message && message.id !== before && message.role === "assistant" && message.text.includes("The journey fixture finished."));
    }, { message: "the answer ended while the browser was offline", timeout: 60_000, intervals: [500] })
    .toBe(true);
  const answer = (await last())!;
  await expect(status).toHaveAttribute("data-stream-status", "reconnecting");
  await shot(page, `desktop-${s.version}-network-cut.png`);

  network.restore();
  await page.context().setOffline(false);
  await expect(status).toHaveAttribute("data-stream-status", "open", { timeout: 60_000 });
  await expect(history(pane)).toHaveAttribute("data-live", "idle", { timeout: 60_000 });
  const row = pane.locator(`[data-message-id="${css(answer.id)}"]`);
  await expect(row).toBeVisible({ timeout: 30_000 });
  await expect(row).toContainText("The journey fixture finished.");
  await expect(row).toContainText(answer.text.trim().split(/\s+/).slice(-6).join(" "));
  await expect(panel.getByText(file, { exact: true }).first()).toBeVisible({ timeout: 30_000 });
  expect(await page.evaluate(() => (window as unknown as { journeyMarker?: string }).journeyMarker)).toBe(marker);
  await shot(page, `desktop-${s.version}-network-back.png`);
}

/**
 * The browser's own button, which the three engines carry out differently:
 * from the session's usage to the conversation, also after a reload, and from
 * there to the overview it was opened from. On a phone it closes the tools first.
 */
async function wayBack(page: Page, pane: Locator, s: JourneySession, size: Size) {
  if (size === "mobile") {
    const panel = await openTools(page, size);
    await atRest(page, 1);
    await page.goBack();
    await expect(panel).toBeHidden();
    await atRest(page);
  }
  await sessionMenu(pane, "사용량");
  await expect(page.getByRole("heading", { name: "사용량", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: /모든 사용량 보기$/ })).toContainText(s.title);
  await shot(page, `${size}-${s.version}-session-usage.png`);
  await page.goBack();
  await expect(history(pane)).toBeVisible();
  await page.reload();
  await expect(history(pane)).toBeVisible({ timeout: 30_000 });
  await page.goBack();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
}

async function journey(page: Page, base: string, s: JourneySession, size: Size, network: NetworkCutProxy | null) {
  await page.setViewportSize(size === "mobile" ? MOBILE : DESKTOP);
  const pane = await openFromOverview(page, base, s, size);
  await conversation(page, base, pane, s, size, size === "mobile" ? s.mobile : s.prompts);
  await gitReview(page, pane, s, size);
  if (size === "desktop" && network) await networkCut(page, base, pane, s, network);
  await terminal(page, pane, s, size);
  await contextUsage(page, base, pane, s, size);
  await wayBack(page, pane, s, size);
}

test.describe("사용자 여정", () => {
  test.skip(!enabled(), "Run scripts/journey-test.py (./scripts/test-stack journey)");

  test("외부 등록 OpenCode: 전체 프로젝트, 대화, 도구와 승인, Git 리뷰, 터미널, 네트워크 단절, 뒤로 가기 (데스크톱, 390×844)", async ({ browser, browserName }) => {
    const sessions = journeySessions();
    test.setTimeout(60_000 + sessions.length * (sessions[0].real ? 900_000 : 300_000));
    // Everything the browser sends goes through a proxy the network cut can
    // unplug. Playwright's WebKit does not carry the terminal's WebSocket
    // through that proxy (the terminal stays empty), so the WebKit pass runs
    // without the proxy and the network cut, which the Chromium pass covers.
    const network = browserName === "webkit" ? null : await startNetworkCutProxy();
    const context = await browser.newContext({ ...(network ? { proxy: network.proxy } : {}), viewport: DESKTOP });
    try {
      const page = await context.newPage();
      const { base } = await openPrivateBrowser(page);
      if (network) expect(network.seen(), "the browser reaches the app through the proxy").toBeGreaterThan(0);
      for (const s of sessions) {
        await test.step(`${s.version} 데스크톱`, () => journey(page, base, s, "desktop", network));
        await test.step(`${s.version} 390×844`, () => journey(page, base, s, "mobile", network));
      }
    } finally {
      await context.close();
      await network?.close();
    }
  });
});
