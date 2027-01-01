import { expect, test, type Page, type Route } from "@playwright/test";
import { existsSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fixtureRead, workFixture } from "./render-fixture";

// How much of a long conversation is worked through again for each batch of
// streamed text. The app is the built bundle, served from disk; the Daemon is
// this file: one running session with TURNS turns already in its history and
// a stream the test feeds one event at a time.
//
// Counted per event: renders of a turn and of the pane (the counter in
// src/lib/render-probe.ts), and the browser's script time.

const ORIGIN = "http://ez-code.test";
const TURNS = Number(process.env.EZ_CODE_RENDER_TURNS ?? 2000);
const EVENTS = 40;
const KEY = "render-session";
const EPOCH = "render-epoch";
const LIVE = "render-live";

declare global {
  interface Window {
    __ezRenders: Record<string, number>;
    __ezStream: { open: boolean; text(text: string): void };
  }
}

async function serve(page: Page, diagram = false) {
  const dist = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");
  if (!existsSync(join(dist, "index.html"))) throw Error(`No built app in ${dist}`);
  const session = {
    key: KEY, native: "native-render", project: "render-project", workspace: "render-workspace", provider: "render-provider",
    model: "demo/demo", agent: "build", title: "Long conversation", updated: 1000, status: "running",
    attention: { known: true, permissions: 0, questions: 0 },
  };
  const state = {
    epoch: "render-generation", revision: 0, cloneRoot: "/fixture", features: [],
    projects: [{
      id: session.project, name: "Render fixture", directory: "/fixture/render", order: 0, favorite: false,
      workspaces: [{ id: session.workspace, directory: "/fixture/render", host: "local" }],
    }],
    providers: [{
      id: session.provider, name: "Render fixture", version: "fixture", lifecycle: "running", epoch: EPOCH,
      models: ["demo/demo"], agents: ["build"], health: { api: true, stream: true, process: true }, capabilities: { reasons: {} },
    }],
    sessions: [session],
  };
  const messages = Array.from({ length: TURNS * 2 }, (_, index) => ({
    id: "render-message-" + String(index + 1).padStart(6, "0"),
    role: index % 2 ? "assistant" : "user",
    text: `Line ${index + 1} of the conversation, with \`inline code\` in it.` + (index % 6 === 5 ? "\n\n```txt\nA block.\n```" : ""),
  }));
  if (diagram) {
    messages[messages.length - 1].text = [
      "검사 순서", "```mermaid", "flowchart LR", "  A[Client] --> B[Gateway]", "  B --> C[Daemon]", "  C --> D[Provider]", "  D --> E[SQLite]", "```",
      "", "```typescript", "const order = ['build', 'test'];", "```",
    ].join("\n");
  }
  const work = workFixture(state.projects);
  const api = (route: Route, url: URL) => {
    const path = url.pathname;
    const reply = fixtureRead(url, work);
    if (reply) return route.fulfill({ json: reply });
    if (path === "/api/state") return route.fulfill({ json: state });
    if (path.endsWith("/messages")) return route.fulfill({ json: { epoch: EPOCH, revision: 0, messages } });
    if (path === "/api/attention" || path === "/api/tasks" || path.endsWith("/execution") || path.endsWith("/queue")) {
      return route.fulfill({ json: { items: [], revision: 0 } });
    }
    if (route.request().method() !== "GET") return route.fulfill({ status: 503, body: "fixture" });
    return route.fulfill({ status: 404, body: "fixture" });
  };
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== ORIGIN) return route.abort();
    if (url.pathname.startsWith("/api/")) return api(route, url);
    const file = join(dist, url.pathname);
    return route.fulfill({ path: existsSync(file) && statSync(file).isFile() ? file : join(dist, "index.html") });
  });
  await page.addInitScript(({ key, epoch, live }) => {
    window.__ezRenders = {};
    const stream = { open: false, text: (_text: string) => {} };
    window.__ezStream = stream;
    let serial = 100;
    class FixtureEventSource extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      readyState = 0;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      url: string;
      constructor(path: string | URL) {
        super();
        this.url = new URL(path, location.href).href;
        window.setTimeout(() => {
          if (this.readyState === FixtureEventSource.CLOSED) return;
          this.readyState = FixtureEventSource.OPEN;
          const event = new Event("open");
          this.onopen?.(event);
          this.dispatchEvent(event);
          stream.open = true;
          stream.text = (text) => this.dispatchEvent(new MessageEvent("text", {
            data: JSON.stringify({ key, providerEpoch: epoch, id: live, role: "assistant", text }),
            lastEventId: "render:" + ++serial,
          }));
        }, 20);
      }
      close() {
        this.readyState = FixtureEventSource.CLOSED;
      }
    }
    window.EventSource = FixtureEventSource as unknown as typeof EventSource;
    localStorage.setItem("ez-code-ui-v4", JSON.stringify({
      version: 0, state: { mainView: "session", openTabs: [key], activeSessionLeft: key, focusedPane: "left" },
    }));
  }, { key: KEY, epoch: EPOCH, live: LIVE });
}

test(`스트리밍: ${TURNS}턴 대화에서 글 한 묶음이 올 때 다시 그리는 턴 수와 스크립트 시간을 잰다`, async ({ page, context }) => {
  test.skip(process.env.EZ_CODE_TEST_RENDER !== "1", "Run scripts/test-stack experience");
  test.setTimeout(180_000);
  await page.setViewportSize({ width: 1440, height: 900 });
  await serve(page);
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  const pane = page.locator(`[data-session-key="${KEY}"]`);
  await expect(pane.locator("textarea")).toBeVisible({ timeout: 30_000 });
  // The end of the history is on screen.
  await expect(pane.getByText(`Line ${TURNS * 2} of the conversation`)).toBeVisible({ timeout: 60_000 });
  await page.waitForFunction(() => window.__ezStream.open);

  const cdp = await context.newCDPSession(page);
  await cdp.send("Performance.enable");
  const scriptSeconds = async () => {
    const { metrics } = await cdp.send("Performance.getMetrics");
    return metrics.find((m) => m.name === "ScriptDuration")!.value;
  };
  const send = async (n: number) => {
    await page.evaluate((n) => window.__ezStream.text("Streamed text of the answer. ".repeat(n)), n);
    // One event per batch: the pane gathers what arrives within 50 ms.
    await page.waitForTimeout(120);
    // A blocked browser can merge two updates. Do not report less than
    // one render by counting a batch whose text was never displayed.
    await page.waitForFunction((n) => {
      const row = document.querySelector("[data-transcript-row]:last-child");
      return row?.textContent?.includes("Streamed text of the answer. ".repeat(n).trim());
    }, n);
  };

  // The first events open the live turn; they are not what is measured.
  for (let n = 1; n <= 3; n++) await send(n);
  await expect(pane.getByText("Streamed text of the answer.").last()).toBeVisible();
  const mounted = await pane.locator("[data-transcript-row]").count();
  const before = await page.evaluate(() => ({ ...window.__ezRenders }));
  const scriptBefore = await scriptSeconds();
  for (let n = 4; n < 4 + EVENTS; n++) await send(n);
  const scriptAfter = await scriptSeconds();
  const after = await page.evaluate(() => ({ ...window.__ezRenders }));

  const per = (name: string) => ((after[name] ?? 0) - (before[name] ?? 0)) / EVENTS;
  const report = {
    turns: TURNS,
    events: EVENTS,
    mountedRows: mounted,
    turnRendersPerEvent: per("turn"),
    paneRendersPerEvent: per("pane"),
    windowRendersPerEvent: per("window"),
    scriptMsPerEvent: Math.round(((scriptAfter - scriptBefore) * 1000 / EVENTS) * 100) / 100,
  };
  console.log("stream render: " + JSON.stringify(report));
  if (process.env.EZ_CODE_RENDER_REPORT) writeFileSync(process.env.EZ_CODE_RENDER_REPORT, JSON.stringify(report));

  expect(mounted).toBeGreaterThan(10);
  expect(report.paneRendersPerEvent).toBeGreaterThanOrEqual(1);
  // Row measurement and following the growing answer used to render
  // the whole pane a second time. Leave headroom for other UI updates.
  expect(report.paneRendersPerEvent).toBeLessThanOrEqual(1.5);
  expect(report.turnRendersPerEvent).toBeGreaterThanOrEqual(1);
  // The live turn, not the rows on screen with it. Before turns kept their
  // identity across a batch this was 13.55 with 15 rows mounted.
  expect(report.turnRendersPerEvent).toBeLessThanOrEqual(2);
});

test("긴 대화에서 다이어그램과 코드를 열 때 모듈 오류나 새로고침이 없다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_RENDER !== "1", "Run scripts/test-stack experience");
  const failures: string[] = [];
  let documents = 0;
  // Not "framenavigated": that is told of every change of the address as well.
  page.on("domcontentloaded", () => documents++);
  page.on("pageerror", (error) => failures.push(error.message));
  // A failed lazy import can trigger a successful automatic reload. A ready
  // SVG in the next document must not conceal that failure.
  await page.addInitScript(() => {
    window.addEventListener("vite:preloadError", () => sessionStorage.setItem("fixture-preload-error", "yes"));
  });
  await serve(page, true);
  await page.goto(ORIGIN + "/", { waitUntil: "domcontentloaded" });
  await expect(page.locator("[data-mermaid-svg] svg").first()).toBeVisible({ timeout: 20_000 });
  await expect(page.getByText("검사 순서", { exact: true }).first()).toBeVisible();
  expect(await page.evaluate(() => sessionStorage.getItem("fixture-preload-error"))).toBeNull();
  expect(failures).toEqual([]);
  expect(documents).toBe(1);
});

for (const small of [false, true]) {
  test(`승인 버튼을 누르는 사이 도착한 메시지가 클릭을 가로채지 않는다 · ${small ? "모바일" : "데스크톱"}`, { tag: "@permission-press" }, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_RENDER !== "1", "Run scripts/test-stack experience");
    await page.setViewportSize(small ? { width: 390, height: 844 } : { width: 1440, height: 900 });
    await serve(page);
    const item = {
      kind: "permission", id: "ask", session: KEY, epoch: EPOCH, version: "first", message: LIVE,
      native: "native-render", project: "render-project", workspace: "render-workspace", provider: "render-provider",
      status: "pending", title: "명령 확인", since: Date.now(), resources: ["echo example"], decisions: ["once", "reject"],
    };
    const replies: unknown[] = [];
    await page.route("**/api/attention", (r) => r.fulfill({ json: { items: replies.length ? [] : [item] } }));
    await page.route(`**/api/sessions/${KEY}/messages?*`, (r) => r.fulfill({
      json: { epoch: EPOCH, revision: 0, messages: [{ id: "question", role: "user", text: "승인 시험" }] },
    }));
    await page.route(`**/api/sessions/${KEY}/attention/permission/ask`, (r) => {
      replies.push(r.request().postDataJSON());
      return r.fulfill({ status: 204 });
    });
    await page.goto(ORIGIN, { waitUntil: "domcontentloaded" });
    const history = page.locator("[data-conversation-history]");
    const allow = history.getByRole("button", { name: /이번만 허용/ });
    await expect(history.getByText("승인 시험")).toBeVisible();
    await expect(allow).toBeInViewport();
    await page.waitForFunction(() => window.__ezStream.open);
    // Releasing outside the button must not submit anything.
    await allow.hover();
    await page.mouse.down();
    await page.mouse.move(1, 1);
    await page.mouse.up();
    await allow.hover();
    await page.mouse.down();
    const previous = await page.evaluate(() => {
      window.__ezStream.text("새 메시지 ".repeat(30) + "대화 끝");
      return window.__ezRenders.pane;
    });
    await page.waitForFunction((previous) => window.__ezRenders.pane > previous, previous);
    expect(replies).toEqual([]);
    await page.mouse.up();
    await expect(history.getByText(/대화 끝/)).toBeVisible();
    await expect(allow).toHaveCount(0);
    expect(replies).toEqual([{ epoch: EPOCH, version: "first", action: "once" }]);
  });

  test(`위의 글이 늘어나도 승인 버튼은 한 프레임도 움직이지 않는다 · ${small ? "모바일" : "데스크톱"}`, { tag: "@permission-press" }, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_RENDER !== "1", "Run scripts/test-stack experience");
    await page.setViewportSize(small ? { width: 390, height: 844 } : { width: 1440, height: 900 });
    await serve(page);
    await page.route("**/api/attention", (r) => r.fulfill({ json: { items: [{
      kind: "permission", id: "ask", session: KEY, epoch: EPOCH, version: "first", message: LIVE,
      native: "native-render", project: "render-project", workspace: "render-workspace", provider: "render-provider",
      status: "pending", title: "명령 확인", since: Date.now(), resources: ["echo example"], decisions: ["once", "reject"],
    }] } }));
    await page.goto(ORIGIN, { waitUntil: "domcontentloaded" });
    const history = page.locator("[data-conversation-history]");
    const allow = history.getByRole("button", { name: /이번만 허용/ });
    await expect(history.getByText(`Line ${TURNS * 2} of the conversation`)).toBeVisible({ timeout: 30_000 });
    await expect(allow).toBeInViewport();
    // The page has come to rest.
    await expect.poll(() => history.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop)).toBeLessThanOrEqual(1);
    await page.waitForTimeout(300);
    // A press lands where the button was drawn and is let go in another frame:
    // with the button elsewhere in between, the click is not on it.
    const moves = await allow.evaluate(async (button) => {
      const rows = document.querySelectorAll("[data-conversation-history] [data-transcript-row]");
      const grows = rows[rows.length - 2].firstElementChild as HTMLElement;
      const place = () => button.getBoundingClientRect().top;
      const start = place();
      const seen: number[] = [];
      for (const px of [40, 90, 0]) {
        grows.style.paddingBottom = `${px}px`;
        for (let i = 0; i < 5; i++) {
          await new Promise(requestAnimationFrame);
          seen.push(place() - start);
        }
      }
      return seen;
    });
    // The end of the conversation may rest a fraction of a pixel away.
    expect(moves.filter((px) => Math.abs(px) > 1), `the button moved: ${moves}`).toEqual([]);
  });

  test(`스트리밍 중 대화가 자라거나 위로 스크롤해도 행이 겹치지 않는다 · ${small ? "모바일" : "데스크톱"}`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_RENDER !== "1", "Run scripts/test-stack experience");
    await page.setViewportSize(small ? { width: 390, height: 844 } : { width: 1440, height: 900 });
    await serve(page);
    await page.goto(ORIGIN, { waitUntil: "domcontentloaded" });
    const box = page.locator("[data-conversation-history]");
    await expect(box.getByText(`Line ${TURNS * 2} of the conversation`)).toBeVisible({ timeout: 30_000 });
    await page.waitForFunction(() => window.__ezStream.open);
    const layout = () => box.evaluate((el) => {
      const rows = Array.from(el.querySelectorAll("[data-transcript-row]"), (row) => row.getBoundingClientRect());
      return {
        overlap: rows.some((row, i) => i > 0 && row.top + 1 < rows[i - 1].bottom),
        visible: rows.some((row) => row.top < el.getBoundingClientRect().bottom && row.bottom > el.getBoundingClientRect().top),
        bottom: el.scrollHeight - el.clientHeight - el.scrollTop <= 2,
        rows: rows.length,
      };
    });
    const send = (n: number) => page.evaluate((n) => window.__ezStream.text("응답 줄입니다. ".repeat(n) + `끝 ${n}`), n);
    for (const n of [10, 80, 160]) {
      await send(n);
      await expect(box.getByText(`끝 ${n}`, { exact: false }).last()).toBeVisible();
      await expect.poll(layout).toMatchObject({ overlap: false, visible: true, bottom: true });
    }
    await box.hover();
    await page.mouse.wheel(0, -1100);
    await expect.poll(layout).toMatchObject({ overlap: false, visible: true, bottom: false });
    await send(230);
    await page.waitForTimeout(400);
    await expect.poll(layout).toMatchObject({ overlap: false, visible: true, bottom: false });
    await box.evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await expect(box.getByText("끝 230", { exact: false }).last()).toBeVisible();
    await expect.poll(layout).toMatchObject({ overlap: false, visible: true, bottom: true });
  });
}
