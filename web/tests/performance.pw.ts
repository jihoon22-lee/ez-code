import { workspacePanel } from "./shell-controls";
import { chromium, expect, test, type CDPSession, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { isAbsolute, join, relative, resolve } from "node:path";
import { browserOnlyDescriptor, installBrowserOnlyFixture, type PerfDescriptor } from "./performance-fixture";
import { scanFileTree } from "./file-tree-probe";
import { installPerformanceProbe, percentiles, type PageSample } from "./performance-probe";

const enabled = process.env.EZ_CODE_PERF === "1";

function settings() {
  const instance = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!instance) throw Error("Use a disposable EZ_CODE_INSTANCE_ROOT");
  const root = realpathSync(instance);
  if (root === join(homedir(), ".local/share/ez-code-dev")) throw Error("Use a disposable EZ_CODE_INSTANCE_ROOT");
  const { Local, Public } = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  if (Public !== 0) throw Error("Performance profiling requires a loopback-only Gateway");
  const descriptor = process.env.EZ_CODE_PERF_DESCRIPTOR || join(root, "performance.json");
  const simulated = process.env.EZ_CODE_PERF_BROWSER_ONLY === "1";
  if (!simulated && !existsSync(descriptor)) throw Error("A seeded performance descriptor is required");
  const data = simulated ? browserOnlyDescriptor : JSON.parse(readFileSync(descriptor, "utf8")) as PerfDescriptor;
  if (data.sessions?.length !== 2 || !data.sessions.every(({ key, title }) => key && title) ||
    data.sessions[0].key === data.sessions[1].key || data.knownSessionCount < 100 ||
    data.knownMessageCounts?.length !== 2 || data.knownMessageCounts[0] + data.knownMessageCounts[1] < 10000) {
    throw Error("The descriptor requires two distinct sessions from a 100-session, 10000-message fixture");
  }
  return { root, base: "http://localhost:" + Local, data, simulated };
}

async function renderer(cdp: CDPSession) {
  const [performance, heap, dom] = await Promise.all([
    cdp.send("Performance.getMetrics"), cdp.send("Runtime.getHeapUsage"), cdp.send("Memory.getDOMCounters"),
  ]);
  return {
    metrics: Object.fromEntries(performance.metrics.map(({ name, value }) => [name, value])),
    jsHeapUsedBytes: heap.usedSize,
    jsHeapTotalBytes: heap.totalSize,
    nodes: dom.nodes, documents: dom.documents, listeners: dom.jsEventListeners,
  };
}

async function phase(page: Page, cdp: CDPSession, owners: string[], work: () => Promise<void>, keepResources = false) {
  await page.evaluate((keep) => (window as unknown as { __ezPerformance: { start: (keep: boolean) => void } }).__ezPerformance.start(keep), keepResources);
  const before = await renderer(cdp);
  await work();
  const stats = await page.evaluate((owners) => (
    window as unknown as { __ezPerformance: { stop: (owners: string[]) => PageSample } }
  ).__ezPerformance.stop(owners), owners);
  const after = await renderer(cdp);
  const durations = ["TaskDuration", "ScriptDuration", "LayoutDuration", "RecalcStyleDuration"] as const;
  const mainThreadMs = Object.fromEntries(durations.map((name) => [
    name, 1000 * Math.max(0, (after.metrics[name] ?? 0) - (before.metrics[name] ?? 0)),
  ]));
  const { typingMs, frameIntervalsMs, ...summary } = stats;
  return {
    ...summary,
    firstKeyToSecondFrameMs: percentiles(typingMs),
    frameIntervalMs: percentiles(frameIntervalsMs),
    renderer: {
      mainThreadMs,
      mainThreadTaskRatio: mainThreadMs.TaskDuration / Math.max(1, stats.wallMs),
      before: { nodes: before.nodes, documents: before.documents, listeners: before.listeners,
        jsHeapUsedBytes: before.jsHeapUsedBytes, jsHeapTotalBytes: before.jsHeapTotalBytes },
      after: { nodes: after.nodes, documents: after.documents, listeners: after.listeners,
        jsHeapUsedBytes: after.jsHeapUsedBytes, jsHeapTotalBytes: after.jsHeapTotalBytes },
    },
  };
}

async function choose(page: Page, key: string, title: string) {
  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog", { name: "명령 팔레트" });
  await palette.getByRole("combobox").fill(key);
  await palette.getByRole("option").filter({ has: page.getByText(title, { exact: true }) }).first().click();
  const pane = page.locator("[data-session-key]").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
  await expect(pane).toHaveAttribute("data-session-key", key);
  return pane;
}

async function auth(page: Page, base: string) {
  await page.goto(base, { waitUntil: "domcontentloaded" });
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
}

function bounded(value: number | undefined, min: number, max: number, fallback: number) {
  return Number.isFinite(value) ? Math.min(max, Math.max(min, Math.floor(value!))) : fallback;
}

test("Chromium CPU 렌더러의 개요, 분할 스트림, 대형 트리를 측정한다", async () => {
  test.skip(!enabled, "Set EZ_CODE_PERF=1 separately from the regular browser suite");
  test.setTimeout(300_000);
  const { root, base, data, simulated } = settings();
  const browser = await chromium.launch({
    headless: true,
    args: ["--disable-gpu", "--disable-gpu-compositing", "--disable-gpu-rasterization", "--disable-accelerated-2d-canvas"],
  });
  try {
    const context = await browser.newContext({ viewport: { width: 1600, height: 1000 } });
    context.setDefaultTimeout(12000);
    context.setDefaultNavigationTimeout(15000);
    const stage = (name: string) => { if (process.env.EZ_CODE_PERF_TRACE === "1") console.log("Performance stage " + name); };
    stage("auth");
    const login = await context.newPage();
    await auth(login, base);
    await login.close();
    const page = await context.newPage();
    if (simulated) await installBrowserOnlyFixture(page);
    await installPerformanceProbe(page, simulated);
    const stateResponse = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/state");
    const startPage = performance.now();
    await page.goto(base, { waitUntil: "domcontentloaded" });
    await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
    const overviewReadyMs = performance.now() - startPage;
    const state = await (await stateResponse).json() as { sessions: { key: string }[] };
    expect(state.sessions.length).toBeGreaterThanOrEqual(data.knownSessionCount);
    expect(data.sessions.every(({ key }) => state.sessions.some((session) => session.key === key))).toBe(true);
    const cdp = await context.newCDPSession(page);
    await cdp.send("Performance.enable", { timeDomain: "timeTicks" });
    const browserCDP = await browser.newBrowserCDPSession();
    const { gpu } = await browserCDP.send("SystemInfo.getInfo");
    const software = {
      compositing: gpu.featureStatus?.gpu_compositing ?? null,
      rasterization: gpu.featureStatus?.rasterization ?? null,
      webgl: gpu.featureStatus?.webgl ?? null,
    };
    const throttleRate = bounded(data.cpuThrottleRate, 1, 6, 3);
    const sampleMs = bounded(data.sampleMs, 1000, 90000, 3000);
    const typingSamples = bounded(data.typingSamples, 10, 100, 25);
    const keys = data.sessions.map(({ key }) => key);
    stage("overview");
    const overview = await phase(page, cdp, keys, () => page.waitForTimeout(sampleMs), true);
    stage("split navigation");
    await choose(page, data.sessions[0].key, data.sessions[0].title);
    await choose(page, data.sessions[1].key, data.sessions[1].title);
    await page.getByRole("button", { name: "분할 보기", exact: true }).click();
    const panes = page.locator("[data-session-key]");
    await expect(panes).toHaveCount(2);
    await expect(panes.locator(".history article").first()).toBeVisible();
    stage("history pagination");
    const headPackets = [0, 0];
    const olderPages = bounded(data.historyPages, 0, 90, 3);
    for (let i = 0; i < keys.length; i++) {
      const pane = panes.filter({ has: page.getByRole("heading", { name: data.sessions[i].title, exact: true }) });
      const loadOlder = pane.getByRole("button", { name: "이전 메시지 불러오기", exact: true });
      for (let attempt = 0; attempt < olderPages && await loadOlder.isVisible(); attempt++) {
        const queued = page.waitForResponse((response) => {
          const url = new URL(response.url());
          return url.pathname === "/api/sessions/" + encodeURIComponent(keys[i]) + "/messages" && url.searchParams.has("cursor");
        });
        await loadOlder.click();
        const response = await queued;
        expect(response.ok()).toBeTruthy();
        headPackets[i]++;
        await expect(pane.getByRole("button", { name: "이전 메시지를 불러오는 중…", exact: true })).toHaveCount(0);
      }
    }
    await panes.locator(".history").evaluateAll((histories) => {
      for (const history of histories) history.scrollTop = history.scrollHeight;
    });
    const editor = panes.filter({ has: page.getByRole("heading", { name: data.sessions[0].title, exact: true }) }).getByRole("textbox", { name: "메시지" });
    const exercise = async () => {
      await editor.focus();
      await editor.pressSequentially("x".repeat(typingSamples), { delay: 70 });
      await expect(editor).toHaveValue("x".repeat(typingSamples));
      await page.waitForTimeout(sampleMs);
      await editor.fill("");
    };
    stage("split typing");
    const split = await phase(page, cdp, keys, exercise);
    expect(split.subscribedPanes).toEqual([1, 1]);
    expect(split.openDocumentStreams).toBe(1);
    expect(split.firstKeyToSecondFrameMs.samples).toBe(typingSamples);
    stage("slow consumer");
    const slowConsumer = await (async () => {
      await cdp.send("Emulation.setCPUThrottlingRate", { rate: throttleRate });
      try {
        return await phase(page, cdp, keys, exercise);
      } finally {
        await cdp.send("Emulation.setCPUThrottlingRate", { rate: 1 });
      }
    })();
    const minimum = bounded(data.minimumTextEvents, 1, 1000, 1);
    for (const observed of split.textEvents) expect(observed).toBeGreaterThanOrEqual(minimum);
    for (const observed of slowConsumer.textEvents) expect(observed).toBeGreaterThan(0);
    for (const observed of split.historyMutationBatches) expect(observed).toBeGreaterThan(0);

    stage("workspace tree");
    let loadedTreePages = 0;
    let treeButtons = 0;
    let fileTree: Awaited<ReturnType<typeof scanFileTree>> | undefined;
    const tree = data.workspace ? await phase(page, cdp, keys, async () => {
      await panes.filter({ has: page.getByRole("heading", { name: data.sessions[0].title, exact: true }) })
        .getByRole("button", { name: "작업 경로 도구", exact: true }).click();
      const dialog = workspacePanel(page);
      await dialog.getByLabel("도구 작업 경로").selectOption(data.workspace!);
      const files = dialog.locator(".workspace-list");
      await expect(files.locator(".file-tree-entry, button").first()).toBeVisible();
      const more = dialog.getByRole("button", { name: "항목 더 보기", exact: true });
      const treePages = bounded(data.treePages, 0, 90, 4);
      let lastFile: string | undefined;
      for (let attempt = 0; attempt < treePages && await more.isVisible(); attempt++) {
        const response = page.waitForResponse((response) => {
          const url = new URL(response.url());
          return url.pathname === "/api/workspaces/" + encodeURIComponent(data.workspace!) + "/tree" && url.searchParams.has("cursor");
        });
        await more.click();
        const received = await response;
        expect(received.ok()).toBeTruthy();
        const contents = await received.json() as { entries: { name: string; kind: string }[] };
        lastFile = [...contents.entries].reverse().find(({ kind }) => kind === "file")?.name;
        loadedTreePages++;
      }
      treeButtons = await files.getByRole("button").count();
      const final = data.treeLastFile ?? (await more.isVisible() ? undefined : lastFile);
      if (final) fileTree = await scanFileTree(files, final);
      await page.waitForTimeout(sampleMs);
    }) : undefined;
    const output = process.env.EZ_CODE_PERF_OUTPUT ?? join(root, "browser-performance.json");
    const resolved = resolve(output);
    const beneathRoot = relative(root, resolved);
    if (!beneathRoot || beneathRoot.startsWith("..") || isAbsolute(beneathRoot)) throw Error("Write the report inside the disposable instance");
    const report = {
      schema: 1, mode: simulated ? "synthetic-browser-only" : "native-live",
      chromium: browser.version(), software, viewport: { width: 1600, height: 1000 },
      fixture: { sessions: state.sessions.length, messageCounts: data.knownMessageCounts, rootEntries: data.rootEntries },
      workload: { sampleMs, typingSamples, throttleRate, loadedOlderPages: headPackets, loadedTreePages, treeButtons },
      overviewReadyMs, overview, split, slowConsumer, tree,
      fileTree: fileTree ? { ...fileTree, frames: undefined, frameMs: percentiles(fileTree.frames) } : undefined,
    };
    writeFileSync(resolved, JSON.stringify(report, null, 2) + "\n", { mode: 0o600 });
    if (process.env.EZ_CODE_PERF_EXPECT_BOUNDED === "1") {
      for (const history of split.historyGeometry) {
        expect(history).not.toBeNull();
        expect(history!.clientHeight).toBeLessThan(1000);
        expect(history!.scrollHeight).toBeGreaterThan(history!.clientHeight);
      }
      for (const count of split.historyArticles) expect(count).toBeLessThan(40);
    }
    console.log(JSON.stringify({ mode: report.mode, overviewReadyMs, typing: split.firstKeyToSecondFrameMs,
      slowTyping: slowConsumer.firstKeyToSecondFrameMs, streamedTextEvents: split.textEvents }));
  } finally {
    await browser.close();
  }
});
