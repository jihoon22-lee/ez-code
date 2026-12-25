import { expect, test, type Browser, type Page, type Route } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { cpus, loadavg } from "node:os";
import { join, resolve } from "node:path";
import { fixtureRead, workFixture } from "./render-fixture";
import { percentiles } from "./performance-probe";
import { daemonFeatures, GENERATION, RUNNING, scenario, serverAt, SESSIONS, withFramesFrom, type ReplayFrame, type Scenario } from "./session-list-fixture";
import { installListProbe, probe, type PhaseResult, type ReplayResult } from "./session-list-probe";

// How much the lists of the overview and the sidebar cost while agents work,
// and how soon a change is on screen: the built app (web/dist) with 200
// sessions, 20 of them running, replaying 30 s of a Daemon's events on a CPU
// slowed down four times, without a GPU. It reports; it holds no target. Run
// it on two releases and compare:
//
//   EZ_CODE_LIST_BENCH=1 EZ_CODE_LIST_BENCH_REPORT=/tmp/run.json \
//     pnpm -C web exec playwright test tests/session-list.pw.ts
//
// EZ_CODE_WEB_DIST             another build of the app
// EZ_CODE_LIST_BENCH_REPORT    writes /tmp/run.desktop.json and /tmp/run.phone.json
// EZ_CODE_LIST_BENCH_EVERY_MS  how often each running session changes (1000)
// EZ_CODE_LIST_BENCH_SECONDS   length of the replay (30)
// EZ_CODE_LIST_BENCH_TASKS     tasks across the eight Projects (0)
// EZ_CODE_LIST_BENCH_FRAMES    a JSON file of more frames for the same replay (withFramesFrom)
// EZ_CODE_LIST_BENCH_FEATURES  the Daemon's capabilities, comma-separated (this checkout's Daemon's)
// EZ_CODE_LIST_BENCH_FAULT     checks the measurement itself: "block" stops the page for 100 ms
//                              at every tenth change and must show in the numbers; "silent" sends
//                              frames the page does not know and must fail
//
// Compare runs only while machine.speedMs is about the same and
// machine.cpuBusy is low: other work on the machine moves every number here.

const ORIGIN = "http://ez-code.test";
const DIST = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");
const SECONDS = Number(process.env.EZ_CODE_LIST_BENCH_SECONDS ?? 30);
const EVERY_MS = Number(process.env.EZ_CODE_LIST_BENCH_EVERY_MS ?? 1000);
const FAULT = process.env.EZ_CODE_LIST_BENCH_FAULT ?? "";
const TASKS = Number(process.env.EZ_CODE_LIST_BENCH_TASKS ?? 0);
const CPU_RATE = 4;
const IDLE_MS = 10_000;
/** The part of the replay played once more to count frames. */
const FRAME_COUNT_MS = 10_000;
/** The release's target for a change to be on screen. */
const TARGET_MS = 500;
/** A mark that has not shown this long after the last frame is missed, and counts as this slow. */
const PATIENCE_MS = 5000;
const MISSED_ALLOWED = 0.01;
const BLOCK = { every: 10, ms: 100 };

const round = (n: number) => Math.round(n * 100) / 100;
const sum = (values: number[]) => values.reduce((a, b) => a + b, 0);

type Metrics = Record<string, number>;

test.use({
  launchOptions: { args: ["--disable-gpu", "--disable-gpu-compositing", "--disable-accelerated-2d-canvas", "--disable-webgl"] },
  // The suite's trace films the page and copies its DOM the whole time.
  trace: "off",
  screenshot: "off",
});

/** Serves the built app and answers its reads the way the Daemon would at that moment of the replay. */
async function serve(page: Page, world: Scenario, elapsed: () => number) {
  const work = workFixture(world.snapshot.projects, TASKS);
  const requests: string[] = [];
  const unanswered = new Set<string>();
  await page.route("**/*", (route: Route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin !== ORIGIN) return route.abort();
    const path = url.pathname;
    if (!path.startsWith("/api/")) {
      const file = join(DIST, path);
      return route.fulfill({ path: existsSync(file) && statSync(file).isFile() ? file : join(DIST, "index.html") });
    }
    requests.push(`${request.method()} ${path}`);
    const now = serverAt(world, elapsed());
    if (path === "/api/state") return route.fulfill({ json: now.snapshot });
    if (path === "/api/attention") return route.fulfill({ json: { items: now.inbox, revision: now.snapshot.revision } });
    if (path === "/api/surfaces/status") return route.fulfill({ json: now.status });
    const reply = fixtureRead(url, work);
    if (reply) return route.fulfill({ json: reply });
    unanswered.add(`${request.method()} ${path}`);
    if (request.method() !== "GET") return route.fulfill({ status: 204, body: "" });
    return route.fulfill({ json: {} });
  });
  return { requests, unanswered };
}

/** Opens the overview, sees that every running session is on it, and slows the page down. */
async function open(browser: Browser, viewport: { width: number; height: number }, world: Scenario) {
  const context = await browser.newContext({ viewport });
  const page = await context.newPage();
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (msg) => {
    if (msg.type() === "error" && msg.text().includes("ErrorBoundary")) errors.push(msg.text());
  });
  const clock = { replayFrom: Infinity };
  // The Daemon is ahead of the frame it sent: a read that follows one finds
  // what it announced, also when the clocks of page and test differ a little.
  const { requests, unanswered } = await serve(page, world, () => Date.now() - clock.replayFrom + 50);
  await installListProbe(page, GENERATION, world.snapshot);
  const cdp = await context.newCDPSession(page);
  await cdp.send("Performance.enable");
  const metrics = async (): Promise<Metrics> =>
    Object.fromEntries((await cdp.send("Performance.getMetrics")).metrics.map((metric) => [metric.name, metric.value]));
  const memory = async () => {
    await cdp.send("HeapProfiler.collectGarbage");
    const { Nodes, JSHeapUsedSize } = await metrics();
    return { domNodes: Nodes, domElements: await page.evaluate(() => document.querySelectorAll("*").length), jsHeapMB: round(JSHeapUsedSize / 1e6) };
  };

  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await expect(page.getByRole("heading", { name: "전체 프로젝트" })).toBeVisible({ timeout: 30_000 });
  await expect.poll(() => probe(page, "ready")).toBe(true);
  if (TASKS) await expect(page.getByRole("region", { name: "확인할 작업" }).locator("[data-task-row]").first()).toBeVisible();
  // A row that is not laid out shows no change, whatever the numbers say.
  const running = world.snapshot.sessions.filter((row) => row.status === "running").map((row) => row.native.slice(-3));
  expect(running).toHaveLength(RUNNING);
  await expect.poll(() => probe(page, "laidOut", running), { message: "running sessions shown in the overview" }).toEqual(running);
  await cdp.send("Emulation.setCPUThrottlingRate", { rate: CPU_RATE });
  await page.waitForTimeout(2000);
  return { context, page, errors, clock, requests, unanswered, metrics, memory };
}

type Opened = Awaited<ReturnType<typeof open>>;

/** Replays the frames and waits until what they announce is on screen. */
async function replay({ page, clock }: Opened, frames: ReplayFrame[]) {
  const sent = frames.map(({ at, kind, data, mark }) => ({ at, kind: FAULT === "silent" ? kind + "-unknown" : kind, data, mark }));
  clock.replayFrom = await probe(page, "replay", sent, FAULT === "block" ? BLOCK : null);
  await page.waitForTimeout(frames.at(-1)!.at);
  await expect.poll(() => probe(page, "settled", PATIENCE_MS), {
    message: "the page caught up with the replay", timeout: SECONDS * 2000 + PATIENCE_MS, intervals: [250],
  }).toBe(true);
}

function phase(result: PhaseResult, before: Metrics, after: Metrics) {
  const ms = (name: string) => round((after[name] - before[name]) * 1000);
  return {
    wallMs: Math.round(result.wallMs),
    longTasks: { count: result.longTasks.length, totalMs: round(sum(result.longTasks)), longestMs: round(Math.max(0, ...result.longTasks)) },
    scriptMs: ms("ScriptDuration"),
    styleMs: ms("RecalcStyleDuration"),
    layoutMs: ms("LayoutDuration"),
    taskMs: ms("TaskDuration"),
    observerMs: round(result.observerMs),
  };
}

/** From the moment a frame was due (a blocked page also sends it late) until its mark was in the page. */
function latency(rows: { at: number; shown: number | null }[]) {
  const values = rows.map(({ at, shown }) => round(shown === null ? PATIENCE_MS : shown - at));
  // No samples: null, never a number that reads as fast.
  return { ...percentiles(values), withinTarget: values.length ? round(values.filter((ms) => ms <= TARGET_MS).length / values.length) : null };
}

function latencies(frames: ReplayFrame[], result: ReplayResult) {
  const marked = frames.flatMap(({ at, kind, mark, label }, i) =>
    (mark ? [{ at, sent: result.sent[i], mark, label: label ?? kind, shown: result.overview[i], sidebar: result.sidebar[i] }] : []));
  const missed = marked.filter((row) => row.shown === null);
  return {
    expected: marked.length,
    missed: missed.length,
    missedMarks: missed.slice(0, 20).map((row) => row.mark),
    overview: latency(marked),
    // Keep the end-to-end latency above. A busy main thread may receive
    // an event late even though displaying the mark itself costs little.
    receivedToOverview: latency(marked.map(({ sent, shown }) => ({ at: sent, shown }))),
    byLabel: Object.fromEntries([...new Set(marked.map((row) => row.label))].map((label) => [label, latency(marked.filter((row) => row.label === label))])),
    // The sidebar only has the rows it has room for: no row there is no miss.
    sidebar: latency(marked.filter((row) => row.sidebar !== null).map(({ at, sidebar }) => ({ at, shown: sidebar }))),
    // How late the page itself was with sending, which the latencies include.
    sendDelayP95: percentiles(frames.map((frame, i) => round(result.sent[i] - frame.at))).p95,
  };
}

/** Share of all CPUs that was busy since `before`, with whatever ran on the machine. */
function busySince(before: ReturnType<typeof cpus>) {
  const total = (list: ReturnType<typeof cpus>) => sum(list.flatMap((cpu) => Object.values(cpu.times)));
  const idle = (list: ReturnType<typeof cpus>) => sum(list.map((cpu) => cpu.times.idle));
  const after = cpus();
  return round(1 - (idle(after) - idle(before)) / Math.max(1, total(after) - total(before)));
}

const VIEWPORTS = {
  desktop: { width: 1440, height: 900 },
  phone: { width: 390, height: 844 },
};

for (const [name, viewport] of Object.entries(VIEWPORTS)) {
  test(`전체 프로젝트와 사이드바의 이벤트 처리 비용과 표시 지연: ${name}`, async ({ browser }) => {
    test.skip(process.env.EZ_CODE_LIST_BENCH !== "1", "Set EZ_CODE_LIST_BENCH=1 to run the session list benchmark");
    test.setTimeout(120_000 + IDLE_MS + SECONDS * 5000);
    if (!existsSync(join(DIST, "index.html"))) throw Error(`No built app in ${DIST}`);
    if (!["", "block", "silent"].includes(FAULT)) throw Error(`Unknown EZ_CODE_LIST_BENCH_FAULT "${FAULT}"`);

    const features = process.env.EZ_CODE_LIST_BENCH_FEATURES?.split(",").filter(Boolean) ?? daemonFeatures();
    const build = (now: number) => {
      const base = scenario({ now, seconds: SECONDS, every: EVERY_MS, features });
      return process.env.EZ_CODE_LIST_BENCH_FRAMES ? withFramesFrom(process.env.EZ_CODE_LIST_BENCH_FRAMES, base) : base;
    };
    const startedAt = new Date().toISOString();
    const loadBefore = loadavg();

    // What the page costs with nothing arriving, then with the replay.
    const world = build(Date.now());
    const { frames } = world;
    const list = await open(browser, viewport, world);
    const { page, requests, metrics } = list;
    if (name === "desktop") await expect(page.locator("[data-sidebar-session]").first()).toBeVisible();
    const speedBefore = await probe(page, "speed");
    const memoryBefore = await list.memory();
    const idleFrom = requests.length;
    const m0 = await metrics();
    await probe(page, "start", false);
    await page.waitForTimeout(IDLE_MS);
    const idle = phase(await probe(page, "stop"), m0, await metrics());

    const replayFrom = requests.length;
    const cpuBefore = cpus();
    const m1 = await metrics();
    await probe(page, "start", false);
    await replay(list, frames);
    const watched = await probe(page, "stop");
    const played = phase(watched, m1, await metrics());
    const cpuBusy = busySince(cpuBefore);
    const result = await probe(page, "result");
    const asked = requests.slice(replayFrom);
    const memoryAfter = await list.memory();
    const speedAfter = await probe(page, "speed");
    await list.context.close();

    // Counting frames is itself expensive (see the probe), so it has a page
    // of its own and only this number comes from it.
    const counted = build(Date.now());
    const second = await open(browser, viewport, counted);
    await probe(second.page, "start", true);
    await replay(second, counted.frames.filter((frame) => frame.at < FRAME_COUNT_MS));
    const { frameTimes, wallMs } = await probe(second.page, "stop");
    await second.context.close();

    const shown = latencies(frames, result);
    const perChange = (ms: number) => round(ms / Math.max(1, shown.expected));
    const problems = [
      ...new Set([...list.unanswered, ...second.unanswered].map((path) => "missing fixture: " + path)),
      ...[...list.errors, ...second.errors].map((message) => `page error: ${message}`),
      ...(shown.expected === shown.missed ? [`none of the ${shown.expected} changes reached the page`] : []),
      ...(shown.missed > shown.expected * MISSED_ALLOWED ? [`${shown.missed} of ${shown.expected} changes never reached the page`] : []),
    ];
    const tally = (values: string[]) => Object.fromEntries([...new Set(values)].sort().map((value) => [value, values.filter((other) => other === value).length]));
    const report = {
      name, viewport, valid: problems.length === 0, problems, ...(FAULT ? { fault: FAULT, blocks: result.blocks } : {}),
      latencyMs: shown,
      longTasks: played.longTasks,
      perChange: { scriptMs: perChange(played.scriptMs), styleMs: perChange(played.styleMs), layoutMs: perChange(played.layoutMs), taskMs: perChange(played.taskMs) },
      frames: {
        wallMs: Math.round(wallMs), count: frameTimes.length,
        droppedOver33ms: frameTimes.filter((ms) => ms > 33.3).length, longestMs: round(Math.max(0, ...frameTimes)),
      },
      apiRequests: { total: asked.length, byPath: tally(asked), whileIdle: replayFrom - idleFrom, unanswered: [...list.unanswered].sort() },
      memory: { before: memoryBefore, after: memoryAfter },
      replay: played, idle,
      scenario: {
        sessions: SESSIONS, running: RUNNING, tasks: TASKS, seconds: SECONDS, everyMs: EVERY_MS, cpuRate: CPU_RATE, frames: tally(frames.map((frame) => frame.kind)),
        // The same for every run with the same frames, whatever the time.
        framesSha256: createHash("sha256").update(JSON.stringify(build(0).frames)).digest("hex").slice(0, 16),
      },
      app: {
        checkout: execFileSync("git", ["rev-parse", "HEAD"], { encoding: "utf8" }).trim(),
        // The page names its scripts by their content, so this names the build, wherever it is from.
        indexSha256: createHash("sha256").update(readFileSync(join(DIST, "index.html"))).digest("hex").slice(0, 16),
      },
      machine: {
        chromium: browser.version(), cpus: cpus().length, cpuBusy, speedMs: [round(speedBefore), round(speedAfter)],
        loadBefore: loadBefore.map(round), loadAfter: loadavg().map(round),
      },
      startedAt,
    };
    console.log(`session-list-bench: ${JSON.stringify(report)}`);
    if (process.env.EZ_CODE_LIST_BENCH_REPORT) {
      writeFileSync(process.env.EZ_CODE_LIST_BENCH_REPORT.replace(/(\.json)?$/, `.${name}.json`), JSON.stringify(report, null, 2) + "\n");
    }
    expect(problems).toEqual([]);
    if (FAULT === "block") {
      expect(result.blocks).toBeGreaterThan(0);
      expect(watched.longTasks.filter((ms) => ms >= BLOCK.ms).length, "every block is a long task").toBeGreaterThanOrEqual(result.blocks);
      expect(shown.overview.max, "a change due during a block is late by it").toBeGreaterThanOrEqual(BLOCK.ms);
    }
  });
}

test("세션 제목이 바뀌면 메뉴 이름과 키보드 포커스도 그 행을 따라간다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_LIST_BENCH !== "1", "Set EZ_CODE_LIST_BENCH=1");
  const world = scenario({ now: Date.now(), seconds: 5, every: 1000, features: daemonFeatures() });
  const { unanswered } = await serve(page, world, () => 0);
  await installListProbe(page, GENERATION, world.snapshot);
  await page.goto(ORIGIN, { waitUntil: "domcontentloaded" });
  await expect.poll(() => probe(page, "ready")).toBe(true);
  const target = world.snapshot.sessions.find((s) => s.status === "running" && !s.attention.permissions)!;
  const row = page.locator(`[data-progress-row="${target.key}"]`);
  const trigger = row.getByRole("button", { name: `${target.title} 메뉴`, exact: true });
  await trigger.click();
  const menu = page.getByRole("menu").first();
  await expect(menu).toHaveAccessibleName(target.title);
  const title = "새 제목 · 실행 상태";
  await probe(page, "replay", [{ at: 0, kind: "session", data: JSON.stringify({ ...target, title }) }], null);
  await expect(menu).toHaveAccessibleName(title);
  await page.keyboard.press("Escape");
  const now = row.getByRole("button", { name: `${title} 메뉴`, exact: true });
  await expect(now).toBeFocused();
  await row.click({ button: "right" });
  await expect(menu).toHaveAccessibleName(title);
  await page.keyboard.press("Escape");
  expect([...unanswered]).toEqual([]);
});
