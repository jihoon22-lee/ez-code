import { expect, test, type Locator } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// The journey's restart step (scripts/journey-test.py, step m) runs this
// between the Daemon restart and the resume of the stopped prompt: each
// session's last answer was cut with its Provider process, the row reads
// interrupted, and the conversation has to say why. Nothing is sent from
// here, so the harness finds every session as it left it.
//
// Beside the text answers, two sessions per version were cut with a
// reasoning step and a tool call still open (kind "reasoning", "tool"), and
// one run was stopped by the user while its shell command ran (kind
// "stopped-tool", step o): nothing in any of them may read as running, and
// the call that ran reads as stopped or unfinished, not as failed.
//
// Runs only with EZ_CODE_TEST_JOURNEY=1. EZ_JOURNEY_CUT is
// [{version, key, kind, printed?}]. With EZ_JOURNEY_SCREENSHOTS set, desktop-<version>-cut.png
// and mobile-<version>-cut.png are saved there.

const enabled = () => process.env.EZ_CODE_TEST_JOURNEY === "1";
const shots = process.env.EZ_JOURNEY_SCREENSHOTS;

const SIZES = [
  { name: "desktop", viewport: { width: 1440, height: 900 } },
  { name: "mobile", viewport: { width: 390, height: 844 } },
] as const;

const css = (value: string) => value.replace(/["\\]/g, "\\$&");

const KINDS = ["text", "reasoning", "tool", "stopped-tool"] as const;
type Kind = (typeof KINDS)[number];

// Native's own words when it closes the call that ran at the stop: 2.2.5
// (and every version for a call other than a shell command) "Tool execution
// interrupted"; the shell of 2.4.3 and 2.5.1 a line naming the output file,
// a path under the instance root, and the stop.
const CLOSING = ["Tool execution interrupted", "output file", "full output saved", "Command interrupted", "/profiles/"];

/**
 * The card of the call that ran when its reply ended: 중단됨 when the user
 * stopped it, 끝나지 않음 when the run was cut, on every pinned version.
 * Never 실패 or running, and none of Native's closing words. What the command
 * printed before the stop, when Native kept it (`printed`), is on the card.
 */
async function expectToolSettled(history: Locator, s: { version: string; kind: string; printed?: string }) {
  const card = history.locator("[data-tool-status]").last();
  await expect(card).toBeVisible();
  const stopped = s.kind === "stopped-tool";
  await expect(card, `${s.version} ${s.kind}`).toHaveAttribute("data-tool-status", stopped ? "stopped" : "unfinished");
  await expect(card).toContainText(stopped ? "중단됨" : "끝나지 않음");
  await expect(card).not.toContainText("실패");
  const text = await card.innerText();
  for (const words of CLOSING) expect(text, `${s.version} ${s.kind}: the card shows Native's closing words`).not.toContain(words);
  if (s.printed) await expect(card).toContainText(s.printed);
  await expect(history.locator('[data-tool-status="error"]'), "no call of the reply reads as failed").toHaveCount(0);
  console.log(`journey-cut ${s.version} ${s.kind}: tool card ${await card.getAttribute("data-tool-status")}: ${text.replace(/\s+/g, " ").slice(0, 160)}`);
}

test.describe("사용자 여정: 끊긴 응답", () => {
  test.skip(!enabled(), "Run scripts/journey-test.py (./scripts/test-stack journey)");

  test("Daemon 재기동으로 끊긴 응답을 대화가 알린다 (데스크톱, 390×844)", async ({ page }) => {
    const sessions = JSON.parse(process.env.EZ_JOURNEY_CUT ?? "[]") as { version: string; key: string; kind: Kind; printed?: string }[];
    if (sessions.length === 0 || sessions.some((s) => !s.version || !s.key || !KINDS.includes(s.kind))) {
      throw new Error("EZ_JOURNEY_CUT must list the sessions whose run the restart cut");
    }
    test.setTimeout(60_000 + sessions.length * 120_000);
    await page.setViewportSize(SIZES[0].viewport);
    const { base } = await openPrivateBrowser(page);
    for (const s of sessions) {
      for (const size of SIZES) {
        await test.step(`${s.version} ${s.kind} ${size.name}`, async () => {
          await page.setViewportSize(size.viewport);
          await page.goto(`${base}/?session=${encodeURIComponent(s.key)}`);
          const pane = page.locator(`[data-session-key="${css(s.key)}"]`);
          await expect(pane).toBeVisible({ timeout: 30_000 });
          const history = pane.locator("[data-conversation-history]");
          if (s.kind === "stopped-tool") {
            // The user stopped it: the reply says 중단됨, and there is no cut notice.
            await expect(history).toContainText("중단됨", { timeout: 60_000 });
            await expect(pane.locator("[data-run-cut]")).toHaveCount(0);
            await expectToolSettled(history, s);
          } else {
            const notice = pane.locator("[data-run-cut]");
            await expect(notice).toBeVisible({ timeout: 60_000 });
            await expect(notice).toContainText("응답이 끊겼습니다");
            // It closes the conversation: it is drawn under the last message.
            await notice.scrollIntoViewIfNeeded();
            const gap = await notice.evaluate((el) => {
              const history = el.closest("[data-conversation-history]");
              const messages = history ? [...history.querySelectorAll("[data-message-id]")] : [];
              if (messages.length === 0) return null;
              const lowest = Math.max(...messages.map((m) => m.getBoundingClientRect().bottom));
              return el.getBoundingClientRect().top - lowest;
            });
            expect(gap, "the notice has messages drawn above it").not.toBeNull();
            expect(gap!, "the notice starts under the last message").toBeGreaterThanOrEqual(-1);
            if (s.kind === "reasoning") {
              await expect(history.locator("[data-reasoning-card]").getByText("생각", { exact: true }).last()).toBeVisible();
              await expect(history.getByText("생각하는 중")).toHaveCount(0);
            }
            if (s.kind === "tool") await expectToolSettled(history, s);
            // Native closes a reply that ended with its process the way it
            // closes one the user stopped, so no line of a conversation says
            // who stopped a reply. Nobody pressed 중단 on this one.
            await expect(history).not.toContainText("사용자가 중단");
          }
          // Nothing in the conversation still claims to be running.
          await expect(pane.locator('[data-conversation-history] [data-tool-status="running"]')).toHaveCount(0);
          await expect(pane.locator("[data-conversation-history]")).toHaveAttribute("data-live", "idle");
          if (shots) {
            mkdirSync(shots, { recursive: true });
            await page.screenshot({ path: join(shots, `${size.name}-${s.version}-${s.kind === "text" ? "cut" : s.kind}.png`) });
          }
        });
      }
    }
  });
});
