import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { gunzipSync } from "node:zlib";
import { openPrivateBrowser } from "./private-browser";

// A terminal's output beyond the Daemon's 256 KiB ring: a stream cut while
// the shell printed more than that resumes without drawing the screen again,
// a reloaded page pages older output in down to the first line, and what the
// Daemon keeps in memory reaches no log, bundle, browser storage or file.
// With EZ_TERMINAL_SCREENSHOTS set, scrollback-*.png are saved there.

const shots = process.env.EZ_TERMINAL_SCREENSHOTS;

async function shot(page: Page, name: string) {
  if (shots) {
    mkdirSync(shots, { recursive: true });
    await page.screenshot({ path: join(shots, name + ".png") });
  }
}

async function type(page: Page, text: string) {
  await page.locator(".xterm:visible").first().click();
  await page.keyboard.type(text + "\n");
}

/** The numbers of the numbered lines among rows of the screen. */
function numbered(rows: string[]): number[] {
  return rows.flatMap((row) => {
    const match = /\bL(\d{6})\b/.exec(row);
    return match ? [Number(match[1])] : [];
  });
}

/** Whether the numbers follow one another, and there are enough of them to tell. */
function consecutive(numbers: number[]): boolean {
  return numbers.length >= 10 && numbers.every((n, i) => i === 0 || n === numbers[i - 1] + 1);
}

/**
 * The regular files under the instance root that hold `text`, without
 * following links (the build and the pinned runtimes are links). Returns how
 * many files were read as well. A file that goes in the meantime (a
 * Provider's temporary file) is passed over.
 */
function filesHolding(dir: string, skip: string, text: string): { read: number; holding: string[] } {
  const found = { read: 0, holding: [] as string[] };
  let names: string[];
  try {
    names = readdirSync(dir);
  } catch {
    return found;
  }
  for (const name of names) {
    const path = join(dir, name);
    if (path === skip) continue;
    try {
      const info = lstatSync(path);
      if (info.isDirectory()) {
        const below = filesHolding(path, skip, text);
        found.read += below.read;
        found.holding.push(...below.holding);
      } else if (info.isFile()) {
        if (readFileSync(path).includes(text)) found.holding.push(path);
        found.read++;
      }
    } catch {
      // gone in the meantime
    }
  }
  return found;
}

test("256 KiB를 넘는 출력이 끊긴 동안 쌓여도 터미널은 이어 받고, 이전 출력은 첫 줄까지 불러온다", async ({ page, browserName }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(300_000);
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/terminal-scrollback-"));
  await page.setViewportSize({ width: 1440, height: 900 });
  const project = await post("/api/projects", { directory: dir, trust: true });
  const title = "터미널 스크롤백 " + project.id;
  const state = await (await page.request.get(base + "/api/state")).json();
  expect(state.features).toContain("terminal-history-v1");
  await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: state.providers[0].id, model: "demo/demo", agent: "build", title });
  await page.getByText(title, { exact: true }).first().click();
  const panel = page.locator("#right-sidebar");
  const openTerminalTab = async () => {
    if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
    await panel.getByRole("tab", { name: "터미널", exact: true }).click();
  };
  const tabs = () => page.getByRole("button", { name: /^터미널 \d+ 닫기$/ });
  await openTerminalTab();
  await panel.getByRole("button", { name: "새 터미널 열기" }).click();
  await expect(tabs()).toHaveCount(1);

  const workspace = project.workspaces[0].id;
  const listed = await (await page.request.get(`${base}/api/workspaces/${workspace}/terminals`)).json();
  const epoch: string = listed.epoch;
  const terminal: string = listed.items[0].id;
  // What the Daemon keeps, read the way the page pages it in (the request
  // does not go through the browser, so it works while the page is offline).
  const history = async (before?: number, limit = 1 << 20) => {
    const params = new URLSearchParams({ epoch, limit: String(limit) });
    if (before !== undefined) params.set("before", String(before));
    const res = await page.request.get(`${base}/api/workspaces/${workspace}/terminals/${terminal}/history?${params}`);
    expect(res.status()).toBe(200);
    // The Gateway says no-store of every answer as well: the header comes twice.
    expect(res.headers()["cache-control"].split(",").map((part) => part.trim())).toContain("no-store");
    const body = (await res.json()) as { start: number; end: number; oldest: number; data: string };
    return { ...body, bytes: Buffer.from(body.data, "base64") };
  };

  // The terminal shown, and the numbers it carries for tests.
  const frame = () => page.locator("[data-terminal-redraws]:visible").first();
  const attr = async (name: string) => {
    const value = await frame().getAttribute(`data-terminal-${name}`);
    return value === null ? null : Number(value);
  };
  const rows = () => frame().locator(".xterm-rows > div").allTextContents();
  const olderButton = () => frame().getByRole("button", { name: "이전 출력 불러오기" });
  const caughtUp = async () => (await attr("end")) === (await history(undefined, 1)).end;
  // The rows on screen are drawn in an animation frame: two of them make
  // sure they show where the terminal is.
  const drawn = () => page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  // To the very top through the scrollbar, which shows while the pointer is
  // over the terminal: pressed at its top, the slider jumps there (or, when
  // it is there already, is taken), and is dragged up past it. (A wheel turn
  // from Playwright moves xterm by three lines, however large its delta.)
  const toTop = async () => {
    await frame().hover();
    const bar = frame().locator(".xterm-scrollable-element > .scrollbar.vertical");
    await expect(bar).toHaveClass(/(^|\s)visible(\s|$)/);
    const box = (await bar.boundingBox())!;
    const x = box.x + box.width / 2;
    await page.mouse.move(x, box.y + 2);
    await page.mouse.down();
    await page.mouse.move(x, 0, { steps: 4 });
    await page.mouse.up();
    await expect.poll(() => attr("top")).toBe(0);
    await drawn();
  };

  // A secret printed first, put together by the shell so that what is typed
  // never holds it whole. Over 4 MiB follow it: only the Daemon's memory and
  // the page keep it.
  const secret = "EZSCROLL" + randomBytes(12).toString("hex") + "SECRET";
  await type(page, `A=${secret.slice(0, 16)}; B=${secret.slice(16)}; printf '%s%s\\n' "$A" "$B"`);
  // Lines of about 180 and 300 bytes, padded with colour resets that take no
  // cell, so each is one row: 22,000 rows and about 4.0 MiB in all, within
  // what the Daemon keeps (4.25 MiB) and below the rows a terminal holds.
  await type(page, `P=$(printf '\\033[0m%.0s' $(seq 40)); Q=$(printf '\\033[0m%.0s' $(seq 71))`);
  await type(page, `printf "L%06d scrollback$P\\n" $(seq 1 20000)`);
  await expect(frame().locator(".xterm-rows")).toContainText("L020000", { timeout: 60_000 });
  // 600 KB more, held until a file appears.
  await type(page, `while [ ! -e go ]; do sleep 0.1; done; printf "L%06d burst$Q\\n" $(seq 20001 22000)`);
  await expect(frame().locator(".xterm-rows")).toContainText("seq 20001 22000");
  await expect.poll(caughtUp, { timeout: 30_000 }).toBe(true);
  expect(await attr("redraws")).toBe(0);
  expect(await attr("start")).toBe(0);
  const cut = (await attr("end"))!;

  // The cut: the page goes offline and the Gateway restarts, which ends the
  // stream for certain. The burst is printed while the page cannot connect.
  await page.context().setOffline(true);
  execFileSync(resolve("../scripts/dev"), ["restart"], { stdio: "pipe" });
  await expect(frame().locator("[data-terminal-stream]")).toBeVisible({ timeout: 30_000 });
  writeFileSync(join(dir, "go"), "");
  await expect.poll(async () => (await history(undefined, 8192)).bytes.includes("L022000 burst"), { timeout: 30_000 }).toBe(true);
  const held = (await history(undefined, 1)).end;
  expect(held - cut).toBeGreaterThan(256 * 1024);
  // None of it reached the page yet.
  await expect(frame().locator("[data-terminal-stream]")).toBeVisible();
  expect(await attr("end")).toBe(cut);
  await page.context().setOffline(false);

  // The stream resumes at the byte where it stopped: nothing is drawn again,
  // and the lines run on across the cut.
  await expect(frame().locator("[data-terminal-stream]")).toHaveCount(0, { timeout: 60_000 });
  await expect.poll(caughtUp, { timeout: 30_000 }).toBe(true);
  expect(await attr("redraws")).toBe(0);
  expect(await attr("start")).toBe(0);
  await expect.poll(async () => numbered(await rows()).at(-1)).toBe(22000);
  expect(consecutive(numbered(await rows()))).toBe(true);
  await shot(page, "scrollback-desktop-resumed");
  // PageUp overlaps the next screen by just one row. The prompt and
  // echoed command between the two markers can wrap over several rows.
  // Once either marker appears, scroll a few lines towards the other.
  await frame().locator(".xterm-screen").click();
  for (let step = 0; step < 200; step++) {
    const shown = numbered(await rows());
    const beforeCut = shown.includes(20000);
    const afterCut = shown.includes(20001);
    if (beforeCut && afterCut) break;
    const top = await attr("top");
    if (beforeCut || afterCut) await page.mouse.wheel(0, afterCut ? -100 : 100);
    else await page.keyboard.press("Shift+PageUp");
    await expect.poll(() => attr("top")).not.toBe(top);
    await drawn();
  }
  await expect.poll(async () => {
    const shown = numbered(await rows());
    return consecutive(shown) && shown.includes(20000) && shown.includes(20001);
  }).toBe(true);
  await toTop();
  await expect.poll(async () => consecutive(numbered(await rows()))).toBe(true);
  expect(await attr("redraws")).toBe(0);

  // A reloaded page starts from a tail and pages older output in: each load
  // keeps the line that was at the top in place, down to the first line.
  await page.reload();
  await page.getByText(title, { exact: true }).first().click();
  await openTerminalTab();
  await expect(tabs()).toHaveCount(1);
  await expect.poll(() => attr("start"), { timeout: 30_000 }).toBeGreaterThan(0);
  await expect.poll(caughtUp, { timeout: 30_000 }).toBe(true);
  expect(await attr("oldest")).toBe(0);
  expect(await attr("redraws")).toBe(0);
  const rebuilds: { bytes: number; ms: number }[] = [];
  for (;;) {
    await toTop();
    if ((await attr("start")) === 0) break;
    await expect(olderButton()).toBeVisible();
    const top = numbered(await rows())[0];
    expect(top).toBeGreaterThan(0);
    if (rebuilds.length === 0) {
      await shot(page, "scrollback-desktop-older");
      await olderButton().click();
    } else {
      // A wheel turn up at the top asks for it as well.
      await frame().hover();
      await page.mouse.wheel(0, -100);
    }
    await expect.poll(() => attr("rebuilds"), { timeout: 60_000 }).toBe(rebuilds.length + 1);
    await expect.poll(() => attr("rebuild-ms"), { timeout: 60_000 }).not.toBeNull();
    await expect.poll(async () => numbered(await rows())[0]).toBe(top);
    expect(consecutive(numbered(await rows()))).toBe(true);
    rebuilds.push({ bytes: (await attr("end"))! - (await attr("start"))!, ms: (await attr("rebuild-ms"))! });
    if (rebuilds.length === 1) await shot(page, "scrollback-desktop-loaded");
    expect(rebuilds.length).toBeLessThan(8);
  }
  expect(rebuilds.length).toBeGreaterThanOrEqual(2);
  await expect(olderButton()).toHaveCount(0);
  await expect.poll(async () => numbered(await rows()).slice(0, 3)).toEqual([1, 2, 3]);
  expect(await attr("lines")).toBeGreaterThanOrEqual(22000);
  expect(await attr("redraws")).toBe(0);
  await shot(page, "scrollback-desktop-start");
  for (const { bytes, ms } of rebuilds) {
    const line = `${browserName}: rebuilt ${(bytes / (1 << 20)).toFixed(2)} MiB of terminal output in ${ms} ms`;
    console.log(line);
    test.info().annotations.push({ type: "rebuild", description: line });
  }

  // The secret is still held, older than the last 256 KiB ...
  const pages: Buffer[] = [];
  let before: number | undefined;
  for (;;) {
    const older = await history(before);
    pages.unshift(older.bytes);
    if (older.start <= older.oldest) break;
    before = older.start;
  }
  const kept = Buffer.concat(pages);
  const at = kept.indexOf(secret);
  expect(at).toBeGreaterThanOrEqual(0);
  expect(kept.length - at).toBeGreaterThan(256 * 1024);
  // ... and in no log, diagnostics bundle, browser storage or file of the instance.
  const bundle = execFileSync(resolve("../scripts/dev"), ["diagnose"], { encoding: "utf8" }).trim().split("\n").at(-1)!;
  expect(existsSync(bundle)).toBe(true);
  expect(gunzipSync(readFileSync(bundle)).includes(secret)).toBe(false);
  const stored = JSON.stringify(await page.context().storageState({ indexedDB: true }));
  expect(stored.includes(secret)).toBe(false);
  const session = await page.evaluate(async () => {
    const values = [JSON.stringify(Object.entries(sessionStorage)), JSON.stringify(Object.entries(localStorage))];
    for (const name of await caches.keys()) {
      const cache = await caches.open(name);
      for (const request of await cache.keys()) values.push((await (await cache.match(request))?.text()) ?? "");
    }
    return values.join("\n");
  });
  expect(session.includes(secret)).toBe(false);
  for (const log of ["daemon.log", "gateway.log"]) expect(existsSync(join(root, log))).toBe(true);
  // The browser test's own output (a failure's trace holds what the page showed) is not the instance's.
  const files = filesHolding(root, join(root, "playwright"), secret);
  expect(files.read).toBeGreaterThan(0);
  expect(files.holding).toEqual([]);

  // A phone: the same older output from the top of the sheet.
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경" }).click();
  await page.getByRole("tab", { name: "터미널", exact: true }).click();
  await expect.poll(() => attr("start"), { timeout: 30_000 }).toBeGreaterThan(0);
  await expect.poll(caughtUp, { timeout: 30_000 }).toBe(true);
  await toTop();
  await expect(olderButton()).toBeVisible();
  const mobileTop = numbered(await rows())[0];
  await shot(page, "scrollback-mobile-older");
  await olderButton().click();
  await expect.poll(() => attr("rebuild-ms"), { timeout: 60_000 }).not.toBeNull();
  await expect.poll(async () => numbered(await rows())[0]).toBe(mobileTop);
  await shot(page, "scrollback-mobile-loaded");

  await type(page, "exit 0");
  await expect(tabs()).toHaveCount(0);
  await expect.poll(async () => (await (await page.request.get(`${base}/api/workspaces/${workspace}/terminals`)).json()).items.length).toBe(0);
});
