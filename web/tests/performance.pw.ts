import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync, realpathSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { PerfDescriptor } from "./performance-fixture";
import { installPerformanceProbe, percentiles, type PageSample } from "./performance-probe";

declare global {
  interface Window {
    __ezPerformance: { start(): void; stop(keys: string[]): PageSample };
  }
}

test("분할 대화의 이력 조회·입력 지연과 Workspace 검색·파일 트리를 측정한다", async ({ page, context }) => {
  test.skip(process.env.EZ_CODE_PERF !== "1", "Run the native soak benchmark");
  test.setTimeout(180_000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  if (!root.startsWith(join(homedir(), ".cache/ez-code-test-")) || access.Public !== 0) throw Error("Private fixture required");
  const base = "http://localhost:" + access.Local;
  const fixture: PerfDescriptor = JSON.parse(readFileSync(join(root, "performance.json"), "utf8"));
  const keys = fixture.sessions.map(s => s.key);
  const cookie = execFileSync("python3", ["-c", "from instance import gateway_cookie; print(gateway_cookie().split('=', 1)[1])"],
    { cwd: resolve("../scripts"), encoding: "utf8" }).trim();
  await context.addCookies([{ url: base, name: "ez_session", value: cookie }]);
  await page.setViewportSize({ width: 1600, height: 1000 });
  await page.addInitScript((tabs) => localStorage.setItem("ez-code-ui-v4", JSON.stringify({
    version: 0, state: { mainView: "session", openTabs: tabs, splitMode: true,
      focusedPane: "left", activeSessionLeft: tabs[0], activeSessionRight: tabs[1] },
  })), keys);
  await installPerformanceProbe(page, false);
  await page.goto(base, { waitUntil: "domcontentloaded" });
  const panes = keys.map(key => page.locator(`[data-session-key="${key}"]`));
  for (const pane of panes) await expect(pane.locator("textarea")).toBeVisible();
  const cdp = await context.newCDPSession(page);
  await cdp.send("Emulation.setCPUThrottlingRate", { rate: fixture.cpuThrottleRate ?? 1 });
  const historyMs: number[] = [];
  for (const [index, pane] of panes.entries()) {
    const path = `/api/sessions/${encodeURIComponent(keys[index])}/messages`;
    const older = pane.getByRole("button", { name: "이전 메시지 불러오기" });
    for (let i = 0; i < (fixture.historyPages ?? 1); i++) {
      // Each page has at most 100 messages. A slow render must not silently
      // shorten the sample when we know this pane has more history.
      if (fixture.knownMessageCounts[index] > (i + 1) * 100) await expect(older).toBeVisible();
      else if (!await older.isVisible()) break;
      const start = performance.now();
      const response = page.waitForResponse(r => {
        const url = new URL(r.url());
        return url.pathname === path && url.searchParams.has("cursor");
      });
      await older.click();
      const result = await response;
      expect(result.ok()).toBeTruthy();
      expect((await result.json()).messages.length).toBeGreaterThan(0);
      historyMs.push(performance.now() - start);
    }
  }
  await page.evaluate(() => window.__ezPerformance.start());
  const input = panes[0].locator("textarea");
  const count = fixture.typingSamples ?? 25;
  await input.pressSequentially("x".repeat(count), { delay: 50 });
  await page.evaluate(() => new Promise<void>(r => requestAnimationFrame(() => requestAnimationFrame(() => r()))));
  const sample = await page.evaluate(tabs => window.__ezPerformance.stop(tabs), keys);
  expect(sample.typingMs.length).toBe(count);
  if (process.env.EZ_CODE_PERF_EXPECT_BOUNDED === "1") {
    for (const rows of sample.historyArticles) {
      expect(rows).toBeGreaterThan(0);
      expect(rows).toBeLessThan(40);
    }
  }
  const treeMs: number[] = [];
  const workspace = base + "/api/workspaces/" + fixture.workspace;
  let cursor = "", entries = 0;
  do {
    const start = performance.now();
    const res = await page.request.get(workspace + "/tree", { params: { path: "", cursor } });
    expect(res.ok()).toBeTruthy();
    const body = await res.json();
    entries += body.entries.length;
    cursor = body.nextCursor ?? "";
    treeMs.push(performance.now() - start);
  } while (cursor);
  expect(entries).toBeGreaterThanOrEqual(fixture.rootEntries!);
  const start = performance.now();
  const result = await page.request.get(workspace + "/search", { params: { mode: "name", q: "entry-0000" } });
  expect((await result.json()).matches[0].path).toBe("entry-0000.md");
  const report = { typingMs: percentiles(sample.typingMs), historyMs: percentiles(historyMs),
    treeMs: percentiles(treeMs), searchMs: performance.now() - start, entries, mountedRows: sample.historyArticles,
    samplesMs: { typing: sample.typingMs, history: historyMs, tree: treeMs } };
  writeFileSync(join(root, "browser-performance.json"), JSON.stringify(report));
});
