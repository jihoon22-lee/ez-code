import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync } from "node:fs";
import { join, resolve } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { openPrivateBrowser } from "./private-browser";

// Transcript stability on both pinned OpenCode binaries: the prompt bubble is
// instant and never remounts, streamed text never shrinks at run completion,
// a new session never flashes the empty state, and offline/failed reads keep
// the conversation. The fixture model holds after its first chunk.

const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };

type Probe = {
  enterAt: number;
  bubbleAt: number;
  bubbleKey: string;
  removedKeys: string[];
  shrinks: [number, number][];
  maxProse: number;
  emptyFlash: boolean;
};

function controlModel(action: "hold" | "release") {
  execFileSync("python3", ["-c",
    `from instance import daemon_request; assert daemon_request("/ipc/test-model/${action}", method="POST")[0] < 300`],
  { cwd: resolve("../scripts") });
}

// Observes one pane's transcript: bubble timing and identity, prose length,
// removed turn rows and any empty-state flash.
async function installProbe(page: Page, key: string) {
  await page.evaluate((sessionKey) => {
    const w = window as unknown as { __ezProbe?: { stop(): void } };
    w.__ezProbe?.stop();
    const pane = document.querySelector(`[data-session-key="${sessionKey}"]`)!;
    const hist = pane.querySelector("[data-conversation-history]")!;
    const textarea = pane.querySelector("textarea")!;
    const state = {
      enterAt: 0, bubbleAt: 0, bubbleKey: "", watch: "", bubble: null as Element | null,
      removedKeys: [] as string[], shrinks: [] as [number, number][], maxProse: 0, emptyFlash: false,
    };
    const prose = () => {
      let n = 0;
      hist.querySelectorAll("article .prose-ez").forEach((el) => { n += (el.textContent ?? "").length; });
      return n;
    };
    const check = () => {
      if (state.watch && !state.bubble) {
        const found = [...hist.querySelectorAll("[data-pending]")].find((el) => el.textContent?.includes(state.watch));
        if (found) {
          state.bubble = found;
          state.bubbleAt = performance.now();
          state.bubbleKey = found.getAttribute("data-turn-key") ?? "";
        }
      }
      const p = prose();
      if (p < state.maxProse) state.shrinks.push([state.maxProse, p]);
      state.maxProse = Math.max(state.maxProse, p);
      if (state.enterAt && hist.textContent?.includes("대화를 시작하세요")) state.emptyFlash = true;
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Enter" && !e.shiftKey) state.enterAt = performance.now();
    };
    textarea.addEventListener("keydown", onKey, true);
    const observer = new MutationObserver((records) => {
      for (const r of records) {
        for (const n of r.removedNodes) {
          if (!(n instanceof Element)) continue;
          for (const el of [n, ...n.querySelectorAll("[data-turn-key]")]) {
            const k = el.getAttribute("data-turn-key");
            if (k) state.removedKeys.push(k);
          }
        }
      }
      check();
    });
    observer.observe(hist, { subtree: true, childList: true, characterData: true, attributes: true });
    Object.assign(window, {
      __ezProbe: {
        stop() { observer.disconnect(); textarea.removeEventListener("keydown", onKey, true); },
        watch(text: string) { state.watch = text; state.bubble = null; state.bubbleAt = 0; state.bubbleKey = ""; },
        read() {
          const b = state.bubble;
          return {
            enterAt: state.enterAt, bubbleAt: state.bubbleAt, bubbleKey: state.bubbleKey,
            removedKeys: state.removedKeys, shrinks: state.shrinks, maxProse: state.maxProse, emptyFlash: state.emptyFlash,
            bubbleConnected: Boolean(b?.isConnected),
            bubbleMessageId: b?.getAttribute("data-message-id") ?? "",
            bubblePending: b?.getAttribute("data-pending") ?? "",
          };
        },
      },
    });
  }, key);
}

const probe = (page: Page) =>
  page.evaluate(() => (window as unknown as { __ezProbe: { read(): Probe & { bubbleConnected: boolean; bubbleMessageId: string; bubblePending: string } } }).__ezProbe.read());
const watch = (page: Page, text: string) =>
  page.evaluate((t) => (window as unknown as { __ezProbe: { watch(t: string): void } }).__ezProbe.watch(t), text);

async function openSession(page: Page, key: string) {
  await page.keyboard.press("Control+k");
  await page.locator("[cmdk-input]").fill(key);
  await page.locator("[cmdk-item]").first().click();
  const pane = page.locator(`[data-session-key="${key}"]`);
  await expect(pane).toBeVisible();
  return pane;
}

async function expectBubbleSettled(page: Page) {
  await expect.poll(async () => {
    const p = await probe(page);
    return p.bubbleConnected && p.bubbleMessageId.startsWith("msg_") && p.bubblePending === "";
  }, { timeout: 30000 }).toBe(true);
  const p = await probe(page);
  expect(p.removedKeys).not.toContain(p.bubbleKey);
}

test("대화 전송과 실행 완료가 깜빡이지 않고 오프라인·실패 상태에서도 대화를 유지한다", async ({ page }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  test.setTimeout(240000);
  const shots = process.env.EZ_EXPERIENCE_SHOTS;
  if (shots) mkdirSync(shots, { recursive: true });
  const shot = async (name: string) => {
    if (shots) await page.screenshot({ path: join(shots, name) });
  };

  await page.setViewportSize(DESKTOP);
  // Drops exactly one text-delta event when armed, producing a real stream gap.
  await page.addInitScript(() => {
    const w = window as unknown as { __ezDropDelta?: boolean; __ezDropped?: number };
    const add = EventSource.prototype.addEventListener;
    EventSource.prototype.addEventListener = function (this: EventSource, type: string, listener: unknown, options?: unknown) {
      if (type === "text-delta" && typeof listener === "function") {
        const inner = listener as (ev: Event) => void;
        const wrapped = (ev: Event) => {
          if (w.__ezDropDelta) {
            w.__ezDropDelta = false;
            w.__ezDropped = (w.__ezDropped ?? 0) + 1;
            return;
          }
          inner(ev);
        };
        return add.call(this, type, wrapped as EventListener, options as AddEventListenerOptions);
      }
      return add.call(this, type, listener as EventListener, options as AddEventListenerOptions);
    } as typeof EventSource.prototype.addEventListener;
  });
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/rendering-"));
  const project: Project = await post("/api/projects", { directory: dir, trust: true });
  const state: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
  const providers = [...state.providers].sort((a, b) => a.version.localeCompare(b.version));
  expect(providers.length).toBeGreaterThanOrEqual(2);

  const sessions: { key: string; title: string }[] = [];
  for (const [index, viewport] of [DESKTOP, MOBILE].entries()) {
    const provider = providers[index];
    const tag = viewport === DESKTOP ? "desktop" : "mobile";
    await page.setViewportSize(viewport);
    const title = `렌더링 검증 ${provider.version}`;
    const created = await post("/api/sessions", {
      project: project.id, workspace: project.workspaces[0].id, provider: provider.id, agent: "build", model: "demo/demo", title,
    });
    sessions.push({ key: created.key, title });
    const pane = await openSession(page, created.key);
    const composer = pane.locator("textarea");
    // A new session legitimately shows the empty state before anything is sent.
    await expect(pane.getByText("대화를 시작하세요")).toBeVisible();
    await installProbe(page, created.key);

    // (a) instant bubble even when the POST is slow; (b) monotonic text.
    let releasePrompt: () => void = () => {};
    const slow = new Promise<void>((r) => { releasePrompt = r; });
    await page.route("**/api/sessions/*/prompt", async (route) => {
      await slow;
      await route.continue().catch(() => undefined);
    });
    controlModel("hold");
    try {
      await watch(page, "첫 번째 렌더링 작업");
      await composer.fill("첫 번째 렌더링 작업");
      await composer.press("Enter");
      await expect(pane.locator('[data-pending="sending"]')).toBeVisible();
      const sent = await probe(page);
      expect(sent.bubbleAt).toBeGreaterThan(0);
      expect(sent.bubbleAt - sent.enterAt).toBeLessThan(150);
      await shot(`${tag}-sending.png`);
      releasePrompt();
      await page.unroute("**/api/sessions/*/prompt");
      await expectBubbleSettled(page);
      await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeVisible();

      if (viewport === DESKTOP) {
        // Steer while running: accepted at once, lands after the current answer.
        await pane.getByRole("button", { name: /^보내는 방식/ }).click();
        await page.locator('[data-menu-id="send-steer"]').click();
        await expect(pane.getByRole("button", { name: "메시지 보내기, 지금 전달" })).toBeVisible();
        await watch(page, "실행 중 추가 지시");
        await composer.fill("실행 중 추가 지시");
        await composer.press("Enter");
        await expect(pane.locator('[data-pending="accepted"]')).toContainText("현재 응답이 끝나면 반영됩니다");
        await shot(`${tag}-steer-accepted.png`);
      } else {
        // Stream gap: drop the next delta. The pane must re-anchor (snapshot
        // via a subscription update) and keep streaming before the run ends.
        await expect(pane.locator("article .prose-ez").last()).toContainText("데모 작업을 시작했습니다.");
        await page.evaluate(() => { (window as unknown as { __ezDropDelta: boolean }).__ezDropDelta = true; });
        controlModel("release");
        await expect.poll(async () => page.evaluate((k) => {
          const pane = document.querySelector(`[data-session-key="${k}"]`)!;
          const hist = pane.querySelector("[data-conversation-history]")!;
          const text = [...hist.querySelectorAll("article .prose-ez")].map((el) => el.textContent ?? "").join("");
          return { gap: (window as unknown as { __ezDropped?: number }).__ezDropped ?? 0, anchored: text.includes("두 Provider는"), live: hist.getAttribute("data-live") };
        }, created.key), { timeout: 15000, intervals: [100] }).toEqual({ gap: 1, anchored: true, live: "running" });
      }
    } finally {
      releasePrompt();
      controlModel("release");
    }
    if (viewport === DESKTOP) await expectBubbleSettled(page);
    await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeHidden({ timeout: 60000 });
    await expect(pane.locator("article .prose-ez").last()).toContainText("로컬 모델 응답을 완료했습니다.");
    await expect(pane.locator("[data-conversation-history]")).toHaveAttribute("data-live", "idle", { timeout: 30000 });
    let p = await probe(page);
    expect(p.shrinks).toEqual([]);
    expect(p.emptyFlash).toBe(false);
    expect(p.maxProse).toBeGreaterThan(0);

    // Failed POST: bubble shows retry/discard; retry re-sends in place.
    await page.route("**/api/sessions/*/prompt", (route) =>
      route.fulfill({ status: 503, contentType: "text/plain", body: "전송 상태를 저장하거나 확인할 수 없습니다." }));
    await watch(page, "실패 후 다시 보내기");
    await composer.fill("실패 후 다시 보내기");
    await composer.press("Enter");
    const failed = pane.locator('[data-pending="failed"]');
    await expect(failed.getByRole("button", { name: "다시 시도" })).toBeVisible();
    await expect(failed.getByRole("button", { name: "지우기" })).toBeVisible();
    await expect(composer).toHaveValue("실패 후 다시 보내기");
    await shot(`${tag}-failed.png`);
    await page.unroute("**/api/sessions/*/prompt");
    await failed.getByRole("button", { name: "다시 시도" }).click();
    await expect(composer).toHaveValue("");
    await expectBubbleSettled(page);
    await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeHidden({ timeout: 60000 });
    await expect(pane.locator("[data-conversation-history]")).toHaveAttribute("data-live", "idle", { timeout: 30000 });
    p = await probe(page);
    expect(p.shrinks).toEqual([]);
    expect(p.emptyFlash).toBe(false);

    const route = base + "/api/sessions/" + encodeURIComponent(created.key) + "/messages";
    const { messages } = await (await page.request.get(route)).json();
    const users = messages.filter((m: { role: string }) => m.role === "user").map((m: { text: string }) => m.text);
    expect(users).toEqual(viewport === DESKTOP
      ? ["첫 번째 렌더링 작업", "실행 중 추가 지시", "실패 후 다시 보내기"]
      : ["첫 번째 렌더링 작업", "실패 후 다시 보내기"]);
    await expect(pane.locator("[data-turn-key]").filter({ hasText: "실패 후 다시 보내기" })).toHaveCount(1);
  }

  // (d) Offline history keeps the last loaded conversation (cached pane remount).
  for (const viewport of [DESKTOP, MOBILE]) {
    const tag = viewport === DESKTOP ? "desktop" : "mobile";
    await page.setViewportSize(viewport);
    const [first, second] = sessions;
    await openSession(page, second.key);
    await page.route(`**/api/sessions/${encodeURIComponent(first.key)}/messages*`, (route) =>
      route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ messages: [], offline: true }) }));
    const pane = await openSession(page, first.key);
    await expect(pane.locator("[data-history-offline]")).toContainText("Provider 오프라인 — 마지막으로 불러온 대화");
    await expect(pane.getByText("첫 번째 렌더링 작업")).toBeVisible();
    await expect(pane.getByText("대화를 시작하세요")).toHaveCount(0);
    await shot(`${tag}-offline.png`);
    await page.unroute(`**/api/sessions/${encodeURIComponent(first.key)}/messages*`);
    await expect(pane.locator("[data-history-offline]")).toBeHidden({ timeout: 10000 });
  }

  // Failed initial load shows an error with retry instead of the empty state.
  for (const viewport of [DESKTOP, MOBILE]) {
    const tag = viewport === DESKTOP ? "desktop" : "mobile";
    await page.setViewportSize(viewport);
    const { key } = sessions[1];
    await openSession(page, key);
    let reads = 0;
    await page.route(`**/api/sessions/${encodeURIComponent(key)}/messages*`, (route) => {
      reads++;
      return route.fulfill({ status: 502, contentType: "text/plain", body: "Native 응답을 확인할 수 없습니다." });
    });
    await page.reload();
    const pane = page.locator(`[data-session-key="${key}"]`);
    const errorBlock = pane.locator("[data-history-error]");
    await expect(errorBlock).toContainText("대화를 불러오지 못했습니다");
    await expect(pane.getByText("대화를 시작하세요")).toHaveCount(0);
    await shot(`${tag}-history-error.png`);
    // The button reads again (still failing); automatic retries continue with backoff.
    const before = reads;
    await errorBlock.getByRole("button", { name: "다시 시도" }).click();
    await expect.poll(() => reads).toBeGreaterThan(before);
    await expect(errorBlock).toBeVisible();
    await page.unroute(`**/api/sessions/${encodeURIComponent(key)}/messages*`);
    // Trigger the read deterministically; an automatic retry may win the race.
    await errorBlock.getByRole("button", { name: "다시 시도" }).click({ timeout: 2000 }).catch(() => undefined);
    await expect(pane.getByText("첫 번째 렌더링 작업")).toBeVisible({ timeout: 10000 });
    await expect(errorBlock).toHaveCount(0);
  }

  // (c) Draft → session: the first prompt shows at once, never the empty state.
  for (const [index, viewport] of [DESKTOP, MOBILE].entries()) {
    const tag = viewport === DESKTOP ? "desktop" : "mobile";
    await page.setViewportSize(viewport);
    await page.getByRole("button", { name: "새 세션", exact: true }).click();
    const draft = page.getByRole("textbox", { name: "새 세션 첫 프롬프트" });
    await expect(draft).toBeVisible();
    const providerSelect = page.getByRole("combobox", { name: "Provider 선택" });
    if (await providerSelect.count()) await providerSelect.selectOption(providers[index].id);
    const text = `새 세션 첫 요청 ${tag}`;
    await page.evaluate((watchText) => {
      const w = window as unknown as { __ezDraft?: { flash: boolean; bubbleAt: number; enterAt: number; stop(): void } };
      w.__ezDraft?.stop();
      const state = { flash: false, bubbleAt: 0, enterAt: 0 };
      const onKey = (e: KeyboardEvent) => { if (e.key === "Enter" && !e.shiftKey) state.enterAt = performance.now(); };
      document.addEventListener("keydown", onKey, true);
      const observer = new MutationObserver(() => {
        if (!state.enterAt) return;
        const panes = document.querySelectorAll("[data-conversation-history]");
        for (const h of panes) {
          if (h.textContent?.includes("대화를 시작하세요")) state.flash = true;
          if (!state.bubbleAt && [...h.querySelectorAll("[data-turn-key]")].some((el) => el.textContent?.includes(watchText))) {
            state.bubbleAt = performance.now();
          }
        }
      });
      observer.observe(document.body, { subtree: true, childList: true, characterData: true });
      Object.assign(state, { stop() { observer.disconnect(); document.removeEventListener("keydown", onKey, true); } });
      w.__ezDraft = state as typeof state & { stop(): void };
    }, text);
    await draft.fill(text);
    await draft.press("Enter");
    const pane = page.locator("[data-session-key]").filter({ hasText: text });
    await expect(pane.locator("[data-turn-key]").filter({ hasText: text })).toBeVisible();
    await shot(`${tag}-draft-first-prompt.png`);
    await expect(pane.locator("article .prose-ez").last()).toContainText("로컬 모델 응답을 완료했습니다.", { timeout: 60000 });
    const draftProbe = await page.evaluate(() => (window as unknown as { __ezDraft: { flash: boolean; bubbleAt: number; enterAt: number } }).__ezDraft);
    expect(draftProbe.flash).toBe(false);
    expect(draftProbe.bubbleAt).toBeGreaterThan(0);
    await expect(pane.locator('[data-pending]')).toHaveCount(0);
  }

  // Real offline blip: stop the 2.2.5 provider, reopen its cached session,
  // then start it again. The conversation stays; the notice comes and goes.
  await page.setViewportSize(DESKTOP);
  const dev = (...args: string[]) => execFileSync(resolve("../scripts/dev"), args, { encoding: "utf8" });
  const [first, second] = sessions;
  await expect((await openSession(page, first.key)).getByText("첫 번째 렌더링 작업")).toBeVisible();
  await openSession(page, second.key);
  dev("provider", "stop", providers[0].id);
  try {
    await expect.poll(async () => (await (await page.request.get(
      base + "/api/sessions/" + encodeURIComponent(first.key) + "/messages?timeline=1")).json()).offline, { timeout: 30000 }).toBe(true);
    const pane = await openSession(page, first.key);
    await installProbe(page, first.key);
    await expect(pane.locator("[data-history-offline]")).toBeVisible();
    await expect(pane.getByText("첫 번째 렌더링 작업")).toBeVisible();
    await shot("desktop-offline-provider-stopped.png");
  } finally {
    dev("provider", "start", providers[0].id);
  }
  await expect(page.locator(`[data-session-key="${first.key}"] [data-history-offline]`)).toBeHidden({ timeout: 60000 });
  const blip = await probe(page);
  expect(blip.emptyFlash).toBe(false);
  expect(blip.shrinks).toEqual([]);
});
