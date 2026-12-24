import { expect, test, type Browser, type Page, type Route } from "@playwright/test";
import { existsSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fixtureRead, workFixture } from "./render-fixture";

// Reproducible GPU-disabled CPU-only rendering benchmark comparing Normal Mode
// vs CPU Saver Mode (reducedMotion=true) on Desktop (1440x900) and Mobile (390x844).
// Run with: EZ_CODE_CPU_BENCH=1 pnpm -C web exec playwright test tests/cpu-rendering.pw.ts

const ORIGIN = "http://ez-code.test";
const DIST = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");

function pct(values: number[], p: number): number {
  if (!values.length) return 0;
  const s = [...values].sort((a, b) => a - b);
  return Math.round(s[Math.max(0, Math.ceil(s.length * p) - 1)] * 100) / 100;
}
function round2(n: number): number {
  return Math.round(n * 100) / 100;
}

function makeRichMessages(count: number) {
  const msgs = [];
  for (let i = 0; i < count; i++) {
    const id = `msg-${String(i + 1).padStart(5, "0")}`;
    if (i % 2 === 0) {
      msgs.push({ id, role: "user", text: `Turn ${i / 2 + 1}: Analyze performance and render summary.` });
    } else {
      const turnIdx = Math.floor(i / 2);
      const parts = [];
      let text = `Summary for turn ${turnIdx + 1} with \`internal/ade/state.go:120\` reference and **성능(기준치)**이 중요합니다.\n\n`;
      if (turnIdx % 5 === 0) {
        text += "```mermaid\nflowchart LR\n  A[Client] --> B[Gateway]\n  B --> C[Daemon]\n  C --> D[Provider]\n  D --> E[SQLite]\n```\n\n";
      }
      if (turnIdx % 5 === 1) {
        text += '```a2ui\n{"kind":"panel","title":"Cost Calc","fallback":"calc","state":{"seats":10,"price":29},"blocks":[{"kind":"slider","label":"Seats","bind":"seats","min":1,"max":50},{"kind":"metric","label":"Total","expr":"fmt($seats * $price)"},{"kind":"bar","label":"Latency","items":[{"label":"TTFT","value":120},{"label":"Gen","value":450},{"label":"Tool","value":210}]}]}\n```\n\n';
      }
      if (turnIdx % 2 === 0) {
        text += "```typescript\nexport function computeScore(items: number[]): number {\n  return items.reduce((acc, x) => acc + x * 1.5, 0);\n}\n```\n";
      }
      if (turnIdx % 3 === 0) {
        for (let t = 0; t < 6; t++) {
          parts.push({
            id: `${id}-tool-${t}`,
            kind: t === 0 ? "reasoning" : "tool",
            name: t === 0 ? "reasoning" : t % 2 === 0 ? "read_file" : "edit_file",
            status: "completed",
            text: t === 0 ? "Inspecting workspace files and checking benchmarks..." : undefined,
            input: t > 0 ? JSON.stringify({ path: `src/file_${t}.ts` }) : undefined,
            output: t > 0 ? "ok" : undefined,
            diff: t % 2 === 1 ? `--- a/src/file_${t}.ts\n+++ b/src/file_${t}.ts\n@@ -1,2 +1,3 @@\n-old\n+new\n+added\n` : undefined,
            startedAt: 1000 + t * 50,
            completedAt: 1040 + t * 50,
          });
        }
      }
      msgs.push({ id, role: "assistant", text, ...(parts.length ? { parts } : {}) });
    }
  }
  return msgs;
}

function makeLongPlainMessages(turns: number) {
  return Array.from({ length: turns * 2 }, (_, index) => ({
    id: "render-message-" + String(index + 1).padStart(6, "0"),
    role: index % 2 ? "assistant" : "user",
    text: `Line ${index + 1} of the conversation, with \`inline code\` in it.` + (index % 6 === 5 ? "\n\n```txt\nA block.\n```" : ""),
  }));
}

async function openBenchPage(
  browser: Browser,
  opts: { viewport: { width: number; height: number }; reducedMotion: boolean; splitMode?: boolean; sessions: Array<Record<string, unknown>>; messagesBySession: Record<string, unknown[]> },
) {
  const context = await browser.newContext({ viewport: opts.viewport });
  const page: Page = await context.newPage();
  const state = {
    epoch: "bench-gen",
    revision: 0,
    cloneRoot: "/fixture",
    features: ["a2ui-rich-v2"],
    projects: [{
      id: "proj-1",
      name: "Bench Project",
      directory: "/fixture/bench",
      order: 0,
      favorite: false,
      workspaces: [{ id: "ws-1", directory: "/fixture/bench", host: "local" }],
    }],
    providers: [{
      id: "prov-1",
      name: "Bench Provider",
      version: "2.6.3",
      lifecycle: "running",
      epoch: "bench-epoch",
      models: ["demo/demo"],
      agents: ["build"],
      health: { api: true, stream: true, process: true }, capabilities: { reasons: {} },
    }],
    sessions: opts.sessions,
  };

  const work = workFixture(state.projects);
  const problems = new Set<string>();
  page.on("pageerror", (error) => problems.add(error.message));
  page.on("console", (msg) => {
    if (msg.type() === "error" && msg.text().includes("ErrorBoundary")) problems.add(msg.text());
  });
  await page.route("**/*", (route: Route) => {
    const url = new URL(route.request().url());
    if (url.origin !== ORIGIN) return route.abort();
    const path = url.pathname;
    if (path === "/api/state") return route.fulfill({ json: state });
    if (path.endsWith("/messages")) {
      const m = path.match(/\/api\/sessions\/([^/]+)\/messages/);
      const key = m ? decodeURIComponent(m[1]) : String(opts.sessions[0].key);
      return route.fulfill({ json: { epoch: "bench-epoch", revision: 0, messages: opts.messagesBySession[key] ?? [] } });
    }
    if (path === "/api/attention" || path === "/api/tasks" || path.endsWith("/execution") || path.endsWith("/queue") || path.endsWith("/surfaces") || path.endsWith("/checkpoints")) {
      return route.fulfill({ json: { items: [], revision: 0, surfaces: [], checkpoints: [] } });
    }
    if (path.endsWith("/plan")) return route.fulfill({ json: { revision: 0, items: [] } });
    if (path.endsWith("/git/status")) return route.fulfill({ json: { available: true, branch: "main", staged: [], unstaged: [] } });
    const reply = fixtureRead(url, work);
    if (reply) return route.fulfill({ json: reply });
    if (path.startsWith("/api/")) {
      if (route.request().method() !== "GET") return route.fulfill({ status: 204, body: "" });
      problems.add("missing fixture: " + path);
      return route.fulfill({ status: 404, body: "missing fixture" });
    }
    const file = join(DIST, path);
    return route.fulfill({ path: existsSync(file) && statSync(file).isFile() ? file : join(DIST, "index.html") });
  });

  const keys = opts.sessions.map((s) => String(s.key));
  await page.addInitScript(({ keys, reducedMotion, splitMode }) => {
    const w = window as unknown as Record<string, unknown>;
    w.__ezRenders = {};
    const streams: Array<{ open: boolean; text: (key: string, id: string, text: string) => void }> = [];
    w.__ezStreams = streams;
    let serial = 100;
    class BenchEventSource extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 0;
      onopen: ((e: Event) => void) | null = null;
      onerror: ((e: Event) => void) | null = null;
      url: string;
      constructor(path: string | URL) {
        super();
        this.url = new URL(path, location.href).href;
        const ctrl = {
          open: false,
          text: (key: string, id: string, text: string) => this.dispatchEvent(new MessageEvent("text", {
            data: JSON.stringify({ key, providerEpoch: "bench-epoch", id, role: "assistant", text }),
            lastEventId: "bench:" + ++serial,
          })),
        };
        streams.push(ctrl);
        window.setTimeout(() => {
          if (this.readyState === BenchEventSource.CLOSED) return;
          this.readyState = BenchEventSource.OPEN;
          const ev = new Event("open");
          this.onopen?.(ev);
          this.dispatchEvent(ev);
          ctrl.open = true;
        }, 15);
      }
      close() {
        this.readyState = BenchEventSource.CLOSED;
      }
    }
    window.EventSource = BenchEventSource as unknown as typeof EventSource;

    let measuring = false;
    let frameTimes: number[] = [];
    let lastFrame = 0;
    let rafId = 0;
    let longTasks: number[] = [];
    let typingLatencies: number[] = [];
    let phaseStart = 0;
    try {
      new PerformanceObserver((list) => {
        if (!measuring) return;
        for (const e of list.getEntries()) {
          if (e.startTime >= phaseStart) longTasks.push(e.duration);
        }
      }).observe({ type: "longtask", buffered: false });
    } catch { /* ignore */ }
    document.addEventListener("keydown", (e) => {
      if (!measuring || e.key !== "x") return;
      const t0 = performance.now();
      requestAnimationFrame(() => requestAnimationFrame(() => {
        if (measuring) typingLatencies.push(performance.now() - t0);
      }));
    }, { capture: true });
    const tick = (now: number) => {
      if (!measuring) return;
      if (lastFrame > 0) frameTimes.push(now - lastFrame);
      lastFrame = now;
      rafId = requestAnimationFrame(tick);
    };
    w.__benchProbe = {
      start() {
        phaseStart = performance.now();
        measuring = true;
        frameTimes = [];
        lastFrame = 0;
        longTasks = [];
        typingLatencies = [];
        rafId = requestAnimationFrame(tick);
      },
      stop() {
        measuring = false;
        cancelAnimationFrame(rafId);
        return {
          frameTimes,
          longTasks,
          typingLatencies,
          domNodes: document.querySelectorAll("*").length,
          mermaidCount: document.querySelectorAll("[data-mermaid-diagram='ready']").length,
        };
      },
    };
    localStorage.setItem("ez-code-ui-v4", JSON.stringify({
      version: 0,
      state: {
        mainView: "session",
        openTabs: keys,
        splitMode: Boolean(splitMode),
        activeSessionLeft: keys[0],
        activeSessionRight: splitMode ? keys[1] : null,
        focusedPane: "left",
        reducedMotion,
      },
    }));
  }, { keys, reducedMotion: opts.reducedMotion, splitMode: opts.splitMode });

  const cdp = await context.newCDPSession(page);
  await cdp.send("Performance.enable");
  const getMetrics = async () => {
    const { metrics } = await cdp.send("Performance.getMetrics");
    const map: Record<string, number> = {};
    for (const m of metrics) map[m.name] = m.value;
    return map;
  };
  const close = async () => {
    await context.close();
    expect([...problems]).toEqual([]);
  };
  return { close, page, cdp, getMetrics };
}

test.use({
  trace: "off",
  launchOptions: {
    args: ["--disable-gpu", "--disable-gpu-compositing", "--disable-accelerated-2d-canvas", "--disable-webgl"],
  },
});

test("GPU 비활성 CPU 렌더링 벤치마크: 일반 모드 vs CPU 절약 모드", async ({ browser }) => {
  test.skip(process.env.EZ_CODE_CPU_BENCH !== "1", "Set EZ_CODE_CPU_BENCH=1 to run CPU rendering benchmark");
  test.setTimeout(180_000);
  if (!existsSync(join(DIST, "index.html"))) throw Error(`No built app in ${DIST}`);

  const results: Array<Record<string, unknown>> = [];
  const DESKTOP = { width: 1440, height: 900 };
  const MOBILE = { width: 390, height: 844 };

  // 1. Plain 2,000-turn streaming (Desktop 4x + Mobile 4x)
  for (const [label, viewport] of [["plain-stream-2000t-desktop-4x", DESKTOP], ["plain-stream-2000t-mobile-4x", MOBILE]] as const) {
    for (const reducedMotion of [false, true]) {
      const key = "s-plain";
      const { close, page, cdp, getMetrics } = await openBenchPage(browser, {
        viewport,
        reducedMotion,
        sessions: [{ key, native: "n1", project: "proj-1", workspace: "ws-1", provider: "prov-1", model: "demo/demo", agent: "build", title: "Long", updated: 1000, status: "running", attention: { known: true, permissions: 0, questions: 0 } }],
        messagesBySession: { [key]: makeLongPlainMessages(2000) },
      });
      try {
        await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
        const pane = page.locator(`[data-session-key="${key}"]`);
        await expect(pane.locator("textarea")).toBeVisible({ timeout: 30_000 });
        await page.waitForFunction(() => (window as unknown as { __ezStreams: Array<{ open: boolean }> }).__ezStreams.some((s) => s.open));
        await cdp.send("Emulation.setCPUThrottlingRate", { rate: 4 });
        const send = async (n: number) => {
          await page.evaluate(({ key, n }) => {
            const s = (window as unknown as { __ezStreams: Array<{ open: boolean; text: (k: string, id: string, t: string) => void }> }).__ezStreams.find((x) => x.open)!;
            s.text(key, "live-plain", "Streamed text of the answer with details. ".repeat(n));
          }, { key, n });
          await page.waitForTimeout(90);
        };
        for (let n = 1; n <= 3; n++) await send(n);
        await expect(pane.getByText("Streamed text of the answer with details.").last()).toBeVisible();
        const m0 = await getMetrics();
        const r0 = await page.evaluate(() => ({ ...(window as unknown as { __ezRenders: Record<string, number> }).__ezRenders }));
        await page.evaluate(() => (window as unknown as { __benchProbe: { start(): void } }).__benchProbe.start());
        const EVENTS = 25;
        for (let n = 4; n < 4 + EVENTS; n++) await send(n);
        const probe = await page.evaluate(() => (window as unknown as { __benchProbe: { stop(): { frameTimes: number[]; longTasks: number[]; domNodes: number } } }).__benchProbe.stop());
        const m1 = await getMetrics();
        const r1 = await page.evaluate(() => ({ ...(window as unknown as { __ezRenders: Record<string, number> }).__ezRenders }));
        results.push({
          scenario: label,
          reducedMotion,
          turnRendersPerEvent: round2(((r1.turn ?? 0) - (r0.turn ?? 0)) / EVENTS),
          paneRendersPerEvent: round2(((r1.pane ?? 0) - (r0.pane ?? 0)) / EVENTS),
          scriptMsPerEvent: round2(((m1.ScriptDuration - m0.ScriptDuration) * 1000) / EVENTS),
          recalcStyleMsPerEvent: round2(((m1.RecalcStyleDuration - m0.RecalcStyleDuration) * 1000) / EVENTS),
          taskMsPerEvent: round2(((m1.TaskDuration - m0.TaskDuration) * 1000) / EVENTS),
          frameP95Ms: pct(probe.frameTimes, 0.95),
          droppedFramesOver33ms: probe.frameTimes.filter((x) => x > 33.3).length,
          longTasks: probe.longTasks.length,
          domNodes: probe.domNodes,
        });
      } finally {
        await close();
      }
    }
  }

  // 2. Scroll + Mermaid/A2UI remount (Desktop 4x)
  for (const reducedMotion of [false, true]) {
    const key = "s-scroll";
    const { close, page, cdp, getMetrics } = await openBenchPage(browser, {
      viewport: DESKTOP,
      reducedMotion,
      sessions: [{ key, native: "n2", project: "proj-1", workspace: "ws-1", provider: "prov-1", model: "demo/demo", agent: "build", title: "Scroll", updated: 1000, status: "idle", attention: { known: true, permissions: 0, questions: 0 } }],
      messagesBySession: { [key]: makeRichMessages(120) },
    });
    try {
      await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
      await expect(page.locator(`[data-session-key="${key}"] textarea`)).toBeVisible({ timeout: 30_000 });
      await expect(page.locator("[data-conversation-history] [data-transcript-row]").first()).toBeAttached();
      await page.waitForTimeout(400);
      await cdp.send("Emulation.setCPUThrottlingRate", { rate: 4 });
      const m0 = await getMetrics();
      await page.evaluate(() => (window as unknown as { __benchProbe: { start(): void } }).__benchProbe.start());
      for (let i = 0; i < 20; i++) {
        await page.evaluate((step) => {
          const sc = document.querySelector("[data-conversation-history]");
          if (!sc || sc.scrollHeight <= sc.clientHeight) throw Error("No scrollable conversation");
          const max = sc.scrollHeight - sc.clientHeight;
          const ratio = step < 10 ? 1 - step / 10 : (step - 10) / 10;
          sc.scrollTop = Math.round(max * ratio);
        }, i);
        await page.waitForTimeout(100);
      }
      const probe = await page.evaluate(() => (window as unknown as { __benchProbe: { stop(): { frameTimes: number[]; longTasks: number[]; domNodes: number } } }).__benchProbe.stop());
      const m1 = await getMetrics();
      results.push({
        scenario: "scroll-remount-rich-desktop-4x",
        reducedMotion,
        scriptTotalMs: round2((m1.ScriptDuration - m0.ScriptDuration) * 1000),
        recalcStyleTotalMs: round2((m1.RecalcStyleDuration - m0.RecalcStyleDuration) * 1000),
        taskTotalMs: round2((m1.TaskDuration - m0.TaskDuration) * 1000),
        frameP95Ms: pct(probe.frameTimes, 0.95),
        droppedFramesOver33ms: probe.frameTimes.filter((x) => x > 33.3).length,
        longTasks: probe.longTasks.length,
        longTaskTotalMs: round2(probe.longTasks.reduce((a, b) => a + b, 0)),
      });
    } finally {
      await close();
    }
  }

  // 3. Split-pane typing under active streaming (Desktop 4x)
  for (const reducedMotion of [false, true]) {
    const k1 = "s-left";
    const k2 = "s-right";
    const { close, page, cdp, getMetrics } = await openBenchPage(browser, {
      viewport: DESKTOP,
      reducedMotion,
      splitMode: true,
      sessions: [
        { key: k1, native: "nl", project: "proj-1", workspace: "ws-1", provider: "prov-1", model: "demo/demo", agent: "build", title: "Left", updated: 1000, status: "running", attention: { known: true, permissions: 0, questions: 0 } },
        { key: k2, native: "nr", project: "proj-1", workspace: "ws-1", provider: "prov-1", model: "demo/demo", agent: "build", title: "Right", updated: 999, status: "idle", attention: { known: true, permissions: 0, questions: 0 } },
      ],
      messagesBySession: { [k1]: makeRichMessages(60), [k2]: makeRichMessages(60) },
    });
    try {
      await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
      const textarea = page.locator(`[data-session-key="${k2}"] textarea`);
      await expect(textarea).toBeVisible({ timeout: 30_000 });
      await page.waitForFunction(() => (window as unknown as { __ezStreams: Array<{ open: boolean }> }).__ezStreams.some((s) => s.open));
      await cdp.send("Emulation.setCPUThrottlingRate", { rate: 4 });
      await textarea.click();
      const m0 = await getMetrics();
      await page.evaluate(() => (window as unknown as { __benchProbe: { start(): void } }).__benchProbe.start());
      const timerId = await page.evaluate((key) => {
        let n = 1;
        return window.setInterval(() => {
          const s = (window as unknown as { __ezStreams: Array<{ open: boolean; text: (k: string, id: string, t: string) => void }> }).__ezStreams.find((x) => x.open);
          if (s) s.text(key, "live-split", "```ts\nconst x = " + n + ";\n```\nStreaming update ".repeat(Math.min(n, 30)));
          n++;
        }, 60);
      }, k1);
      await textarea.pressSequentially("x".repeat(25), { delay: 55 });
      await page.evaluate((id) => window.clearInterval(id), timerId);
      await page.waitForTimeout(100);
      const probe = await page.evaluate(() => (window as unknown as { __benchProbe: { stop(): { frameTimes: number[]; longTasks: number[]; typingLatencies: number[] } } }).__benchProbe.stop());
      const m1 = await getMetrics();
      expect(probe.typingLatencies.length).toBeGreaterThan(0);
      results.push({
        scenario: "split-typing-under-stream-desktop-4x",
        reducedMotion,
        typingP50Ms: pct(probe.typingLatencies, 0.5),
        typingP95Ms: pct(probe.typingLatencies, 0.95),
        typingMaxMs: pct(probe.typingLatencies, 1),
        droppedFramesOver33ms: probe.frameTimes.filter((x) => x > 33.3).length,
        longTasks: probe.longTasks.length,
        scriptTotalMs: round2((m1.ScriptDuration - m0.ScriptDuration) * 1000),
      });
    } finally {
      await close();
    }
  }

  console.log("cpu-rendering-bench: " + JSON.stringify(results));
  if (process.env.EZ_CODE_CPU_BENCH_REPORT) {
    writeFileSync(process.env.EZ_CODE_CPU_BENCH_REPORT, JSON.stringify(results, null, 2));
  }
  expect(results.length).toBeGreaterThanOrEqual(8);
});
