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
    scriptMsPerEvent: Math.round(((scriptAfter - scriptBefore) * 1000 / EVENTS) * 100) / 100,
  };
  console.log("stream render: " + JSON.stringify(report));
  if (process.env.EZ_CODE_RENDER_REPORT) writeFileSync(process.env.EZ_CODE_RENDER_REPORT, JSON.stringify(report));

  expect(mounted).toBeGreaterThan(10);
  expect(report.paneRendersPerEvent).toBeGreaterThan(0);
  // The live turn, not the rows on screen with it. Before turns kept their
  // identity across a batch this was 13.55 with 15 rows mounted.
  expect(report.turnRendersPerEvent).toBeLessThanOrEqual(2);
});

test("긴 대화에서 다이어그램과 코드를 열 때 모듈 오류나 새로고침이 없다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_RENDER !== "1", "Run scripts/test-stack experience");
  const failures: string[] = [];
  let documents = 0;
  page.on("framenavigated", (frame) => { if (frame === page.mainFrame()) documents++; });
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
