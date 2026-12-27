import { expect, test, type Browser, type Page, type Route } from "@playwright/test";
import { existsSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fixtureRead, workFixture } from "./render-fixture";

// Reproducible browser memory harness for long-lived tabs:
//   1. Session cache & rapid tab switching across 36 rich sessions.
//   2. Multi-terminal open/output/hide switching across 4 PTY tabs.
//
// Run with:
//   EZ_CODE_MEMORY_BENCH=1 pnpm -C web exec playwright test tests/memory-soak.pw.ts
//
// Optional environment variables:
//   EZ_CODE_WEB_DIST             built web bundle directory (default: dist)
//   EZ_CODE_MEMORY_BENCH_CYCLES  session switches after warmup (default: 120)
//   EZ_CODE_MEMORY_BENCH_REPORT  write JSON summary to this path

const ORIGIN = "http://ez-code.test";
const DIST = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");
const SESSION_COUNT = 36;
const TURNS_PER_SESSION = 60;
const WARMUP_SWITCHES = 18;
const SWITCH_CYCLES = Number(process.env.EZ_CODE_MEMORY_BENCH_CYCLES ?? 120);
const TERMINAL_TABS = 4;
const TERMINAL_LINES = 1200;

const round2 = (n: number) => Math.round(n * 100) / 100;

test.use({
  launchOptions: { args: ["--disable-gpu", "--disable-gpu-compositing", "--disable-accelerated-2d-canvas", "--disable-webgl"] },
  trace: "off",
  screenshot: "off",
});

function makeMessages(sessionIdx: number, turns: number) {
  const out = [];
  for (let i = 0; i < turns * 2; i++) {
    const id = `mem-${sessionIdx}-${String(i + 1).padStart(4, "0")}`;
    if (i % 2 === 0) {
      out.push({ id, role: "user", text: `Session ${sessionIdx + 1} turn ${i / 2 + 1}: review the parser and inspect diff.` });
    } else {
      const code = `export function step_${sessionIdx}_${i}(v: number[]): number {\n  return v.reduce((a, b) => a + b, ${i});\n}`;
      out.push({
        id,
        role: "assistant",
        text: `Analyzed session ${sessionIdx + 1} step ${i} in \`internal/ade/state.go:${100 + i}\`.\n\n\`\`\`typescript\n${code}\n\`\`\`\n\n` + "Details: ".repeat(18),
      });
    }
  }
  return out;
}

async function sampleMemory(page: Page, cdp: Awaited<ReturnType<Browser["newContext"]>> extends infer C ? C extends { newCDPSession(p: Page): Promise<infer S> } ? S : never : never) {
  await cdp.send("HeapProfiler.collectGarbage");
  await cdp.send("HeapProfiler.collectGarbage");
  const { metrics } = await cdp.send("Performance.getMetrics");
  const map = Object.fromEntries(metrics.map((m) => [m.name, m.value]));
  const dom = await page.evaluate(() => ({
    elements: document.querySelectorAll("*").length,
    xtermScreens: document.querySelectorAll(".xterm").length,
  }));
  return {
    jsHeapMB: round2((map.JSHeapUsedSize ?? 0) / 1e6),
    domNodes: Math.round(map.Nodes ?? 0),
    jsEventListeners: Math.round(map.JSEventListeners ?? 0),
    domElements: dom.elements,
    xtermScreens: dom.xtermScreens,
  };
}

test("메모리 하네스: 36세션 전환과 다중 터미널 탭에서 JS 힙·DOM·리스너를 측정한다", async ({ browser }) => {
  test.setTimeout(180_000);
  test.skip(process.env.EZ_CODE_MEMORY_BENCH !== "1", "Set EZ_CODE_MEMORY_BENCH=1 to run memory harness");
  if (!existsSync(join(DIST, "index.html"))) throw Error(`No built app in ${DIST}`);

  const sessions = Array.from({ length: SESSION_COUNT }, (_, idx) => ({
    key: `prov-1~sess-${idx + 1}`,
    native: `sess-${idx + 1}`,
    project: "proj-1",
    workspace: "ws-1",
    provider: "prov-1",
    model: "demo/demo",
    agent: "build",
    title: `Memory Session ${String(idx + 1).padStart(2, "0")}`,
    updated: 1_700_000_000_000 - idx * 1000,
    status: "succeeded",
    attention: { known: true, permissions: 0, questions: 0 },
  }));
  const messagesByKey = Object.fromEntries(sessions.map((s, idx) => [s.key, makeMessages(idx, TURNS_PER_SESSION)]));
  const state = {
    epoch: "mem-gen",
    revision: 0,
    cloneRoot: "/fixture",
    features: ["terminals", "terminal-history-v1", "session-progress-v1"],
    projects: [{
      id: "proj-1",
      name: "Memory Project",
      directory: "/fixture/mem",
      order: 0,
      favorite: false,
      workspaces: [{ id: "ws-1", directory: "/fixture/mem", host: "local" }],
    }],
    providers: [{
      id: "prov-1",
      name: "Memory Provider",
      version: "2.6.7",
      lifecycle: "running",
      epoch: "mem-epoch",
      models: ["demo/demo"],
      agents: ["build"],
      health: { api: true, stream: true, process: true },
      capabilities: { reasons: {} },
    }],
    sessions,
  };
  const work = workFixture(state.projects);
  const terminals: Array<{ id: string; epoch: string; project: string; workspace: string; cwd: string; status: string; started: number }> = [];

  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await context.newPage();
  const problems: string[] = [];
  page.on("pageerror", (err) => problems.push(err.message));
  page.on("console", (msg) => {
    if (msg.type() === "error" && msg.text().includes("ErrorBoundary")) problems.push(msg.text());
  });

  await page.route("**/*", (route: Route) => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.origin !== ORIGIN) return route.abort();
    const path = url.pathname;
    if (!path.startsWith("/api/")) {
      const file = join(DIST, path);
      return route.fulfill({ path: existsSync(file) && statSync(file).isFile() ? file : join(DIST, "index.html") });
    }
    if (path === "/api/state") return route.fulfill({ json: state });
    if (path.endsWith("/messages")) {
      const m = path.match(/\/api\/sessions\/([^/]+)\/messages/);
      const key = m ? decodeURIComponent(m[1]) : sessions[0].key;
      return route.fulfill({ json: { epoch: "mem-epoch", revision: 0, messages: messagesByKey[key] ?? [] } });
    }
    if (path === "/api/workspaces/ws-1/terminals") {
      if (req.method() === "POST") {
        const id = `term-${terminals.length + 1}`;
        const view = { id, epoch: "mem-gen", project: "proj-1", workspace: "ws-1", cwd: "", status: "running", started: Date.now() };
        terminals.push(view);
        return route.fulfill({ json: view });
      }
      return route.fulfill({ json: { terminals } });
    }
    if (/\/api\/workspaces\/ws-1\/terminals\/[^/]+\/history$/.test(path)) {
      return route.fulfill({ json: { data: "", start: 0, end: 0, oldest: 0, truncated: false } });
    }
    if (path === "/api/attention" || path === "/api/tasks" || path.endsWith("/execution") || path.endsWith("/queue") || path.endsWith("/surfaces") || path.endsWith("/checkpoints") || path === "/api/surfaces/status") {
      return route.fulfill({ json: { items: [], revision: 0, surfaces: [], checkpoints: [], projects: {} } });
    }
    const reply = fixtureRead(url, work);
    if (reply) return route.fulfill({ json: reply });
    if (req.method() !== "GET") return route.fulfill({ status: 204, body: "" });
    return route.fulfill({ json: {} });
  });

  await page.addInitScript(({ firstKey, lines }) => {
    class MockEventSource extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 1;
      onopen: ((ev: Event) => void) | null = null;
      onerror: ((ev: Event) => void) | null = null;
      url: string;
      constructor(u: string | URL) {
        super();
        this.url = new URL(u, location.href).href;
        window.setTimeout(() => {
          this.onopen?.(new Event("open"));
          this.dispatchEvent(new Event("open"));
        }, 10);
      }
      close() {
        this.readyState = 2;
      }
    }
    window.EventSource = MockEventSource as unknown as typeof EventSource;

    const payload = Array.from({ length: lines }, (_, i) => `\x1b[32m[mem-term]\x1b[0m output line ${i + 1} padding-payload-0123456789abcdef\r\n`).join("");
    const encoded = new TextEncoder().encode(payload);
    class MockWebSocket extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSING = 2;
      static CLOSED = 3;
      readyState = 0;
      binaryType = "arraybuffer";
      onopen: ((ev: Event) => void) | null = null;
      onmessage: ((ev: MessageEvent) => void) | null = null;
      onerror: ((ev: Event) => void) | null = null;
      onclose: ((ev: CloseEvent) => void) | null = null;
      url: string;
      constructor(u: string | URL) {
        super();
        this.url = String(u);
        window.setTimeout(() => {
          if (this.readyState !== 0) return;
          this.readyState = 1;
          this.onopen?.(new Event("open"));
          this.dispatchEvent(new Event("open"));
          const replay = JSON.stringify({ type: "replay", start: 0, end: encoded.byteLength, oldest: 0, live: true, truncated: false });
          this.onmessage?.(new MessageEvent("message", { data: replay }));
          const copy = encoded.slice().buffer;
          this.onmessage?.(new MessageEvent("message", { data: copy }));
        }, 15);
      }
      send(_data: unknown) {}
      close() {
        this.readyState = 3;
      }
    }
    window.WebSocket = MockWebSocket as unknown as typeof WebSocket;
    (window as { __ezTerminalDormantMs?: number }).__ezTerminalDormantMs = 200;

    localStorage.setItem("ez-code-ui-v4", JSON.stringify({
      version: 0,
      state: {
        mainView: "session",
        openTabs: [firstKey],
        activeSessionLeft: firstKey,
        focusedPane: "left",
        leftOpen: true,
        rightOpen: true,
        rightTab: "terminal",
      },
    }));
  }, { firstKey: sessions[0].key, lines: TERMINAL_LINES });

  const cdp = await context.newCDPSession(page);
  await cdp.send("Performance.enable");
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await expect(page.getByText("Memory Session 01").first()).toBeVisible({ timeout: 30_000 });

  // Part 1: Session switching soak across all 36 sessions (scrolling virtualized sidebar as needed).
  const sidebar = page.getByRole("complementary", { name: "프로젝트와 세션" });
  const openSession = async (idx: number) => {
    const key = sessions[idx].key;
    const row = page.locator(`[data-sidebar-session="${key}"]`).first();
    if (!(await row.isVisible().catch(() => false))) {
      await sidebar.evaluate((el, frac) => {
        const scroller = [...el.querySelectorAll("div")].find((d) => d.scrollHeight > d.clientHeight + 20);
        if (scroller) scroller.scrollTop = Math.round(Math.max(0, scroller.scrollHeight * frac - scroller.clientHeight / 2));
      }, idx / SESSION_COUNT);
      await row.waitFor({ state: "visible", timeout: 10_000 });
    }
    await row.click();
    await expect(page.getByText(`Session ${idx + 1} turn ${TURNS_PER_SESSION}`, { exact: false }).first()).toBeVisible({ timeout: 15_000 });
  };

  for (let i = 0; i < WARMUP_SWITCHES; i++) {
    await openSession(i % SESSION_COUNT);
  }
  const afterWarmup = await sampleMemory(page, cdp);

  for (let i = 0; i < SWITCH_CYCLES; i++) {
    await openSession((WARMUP_SWITCHES + i) % SESSION_COUNT);
  }
  const afterSessions = await sampleMemory(page, cdp);

  // Part 2: Open right tools -> Terminal tab, spawn 4 terminals, feed output, and switch across tabs.
  const toolsBtn = page.getByRole("button", { name: "우측 도구" });
  if ((await toolsBtn.getAttribute("aria-pressed")) !== "true") {
    await toolsBtn.click();
  }
  const terminalTab = page.getByRole("tab", { name: /터미널/ }).or(page.getByRole("button", { name: /^터미널$/ })).first();
  if (await terminalTab.isVisible().catch(() => false)) {
    await terminalTab.click();
  }
  for (let t = 0; t < TERMINAL_TABS; t++) {
    const btn = page.getByRole("button", { name: t === 0 ? /새 터미널 열기|새 터미널/ : /^새 터미널$/ }).first();
    await btn.waitFor({ state: "visible", timeout: 10_000 });
    await btn.click();
    await page.waitForTimeout(120);
  }
  await expect.poll(() => page.locator(".xterm").count(), { timeout: 10_000 }).toBeGreaterThanOrEqual(1);
  // Wait past the configured dormant threshold so hidden terminal viewports release xterm DOM.
  await page.waitForTimeout(350);
  const afterTerminals = await sampleMemory(page, cdp);

  // Re-activating the first dormant terminal tab must remount xterm cleanly.
  await page.locator(`[data-terminal-id="term-1"] button`).first().click();
  await expect.poll(() => page.locator(`[data-terminal-dormant="term-1"]`).count(), { timeout: 5_000 }).toBe(0);
  await expect.poll(() => page.locator(".xterm").count(), { timeout: 5_000 }).toBeGreaterThanOrEqual(1);

  const growthPct = afterWarmup.jsHeapMB > 0
    ? round2(((afterSessions.jsHeapMB - afterWarmup.jsHeapMB) / afterWarmup.jsHeapMB) * 100)
    : 0;

  const report = {
    scenario: {
      sessions: SESSION_COUNT,
      turnsPerSession: TURNS_PER_SESSION,
      warmupSwitches: WARMUP_SWITCHES,
      measuredSwitches: SWITCH_CYCLES,
      terminalTabsRequested: TERMINAL_TABS,
      terminalLinesEach: TERMINAL_LINES,
    },
    afterWarmup,
    afterSessions,
    sessionHeapGrowthPct: growthPct,
    afterTerminals,
    problems,
  };
  if (process.env.EZ_CODE_MEMORY_BENCH_REPORT) {
    writeFileSync(process.env.EZ_CODE_MEMORY_BENCH_REPORT, JSON.stringify(report, null, 2) + "\n");
  }
  console.log("memory-soak:", JSON.stringify(report));

  expect(problems, problems.join("\n")).toEqual([]);
  expect(afterWarmup.jsHeapMB).toBeGreaterThan(0);
  expect(afterSessions.jsHeapMB).toBeGreaterThan(0);
  await context.close();
});
