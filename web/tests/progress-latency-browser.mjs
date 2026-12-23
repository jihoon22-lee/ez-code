// The page's half of scripts/progress-latency.py: opens the web app on the
// overview and reports what the page is sent, shows and asks for.
//
// stdin, one JSON value a line: first the settings
//   {base, cookie, titles, running, finished, holdMs}
// then commands: {"do": "clock"}, {"do": "open", title, text}, {"do": "overview"}.
// stdout, one JSON object a line, `at` in ms of the machine's wall clock:
//   {"event": "session", key, status, at}  a session event reached the page
//   {"row": title, state, at}              the row of that session changed its state
//   {"request": path, method, at}          the page asked the Gateway for something
//   {"pageError": message}
//   {"answer": value} or {"failed": message}, one for the settings and for each command
import { createInterface } from "node:readline";
import { chromium } from "@playwright/test";

const say = (value) => void process.stdout.write(JSON.stringify(value) + "\n");
const input = createInterface({ input: process.stdin })[Symbol.asyncIterator]();
const next = async () => {
  const { value, done } = await input.next();
  return done ? null : JSON.parse(value);
};

/** Runs in the page, before the app. */
function watch({ titles, running, finished, holdMs }) {
  // Wall clock, as the Provider's own times are: performance.now() drifts
  // from it over the minutes a page is open.
  const Native = window.EventSource;
  window.EventSource = class extends Native {
    constructor(...args) {
      super(...args);
      if (new URL(this.url).pathname !== "/api/events") return;
      // Added before the app's own listener, so it runs before the app works.
      super.addEventListener("session", ({ data }) => {
        const at = Date.now();
        const { key, status } = JSON.parse(data);
        window.__ezSay({ event: "session", key, status, at });
      });
    }
    addEventListener(type, listener, options) {
      // The check of the measurement: the app gets every event this much later.
      super.addEventListener(type, holdMs ? (event) => setTimeout(() => listener.call(this, event), holdMs) : listener, options);
    }
  };

  // A row says its state in words or, from v0.12.0 on, with a dot that has a name.
  const stateIn = (box) => {
    const text = [box.textContent, ...[...box.querySelectorAll("[role=img][aria-label]")].map((mark) => mark.ariaLabel)].join("\n");
    return running.some((label) => text.includes(label)) ? "running" : finished.some((label) => text.includes(label)) ? "finished" : "";
  };
  const shown = new Map(titles.map((title) => [title, ""]));
  new MutationObserver(() => {
    const at = Date.now();
    if (!document.body) return;
    const names = [];
    const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    while (texts.nextNode()) {
      const { data, parentElement } = texts.currentNode;
      if (shown.has(data) && !parentElement.closest("[data-sidebar-session], [data-status-surface]")) names.push(texts.currentNode);
    }
    // A session is listed under more than one heading. It runs as soon as one
    // of its rows says so and is done when none does.
    const now = new Map(titles.map((title) => [title, ""]));
    for (const name of names) {
      // The row is the nearest box around the title that also names a state,
      // whatever it is built of; a box with another session's title is a list.
      for (let box = name.parentElement; box && !names.some((other) => other !== name && box.contains(other)); box = box.parentElement) {
        const state = stateIn(box);
        if (!state) continue;
        if (now.get(name.data) !== "running") now.set(name.data, state);
        break;
      }
    }
    for (const [title, state] of now) {
      if (shown.get(title) === state) continue;
      shown.set(title, state);
      window.__ezSay({ row: title, state, at });
    }
  }).observe(document, { subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ["aria-label"] });
}

const { base, cookie, ...watched } = await next();
const browser = await chromium.launch({
  headless: true,
  args: ["--disable-gpu", "--disable-gpu-compositing", "--disable-accelerated-2d-canvas", "--disable-webgl"],
});
try {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  await context.addCookies([{ url: base, name: "ez_session", value: cookie, httpOnly: true }]);
  const page = await context.newPage();
  page.on("pageerror", (error) => say({ pageError: error.message }));
  page.on("request", (request) => {
    const { pathname } = new URL(request.url());
    if (pathname.startsWith("/api/")) say({ request: pathname, method: request.method(), at: Date.now() });
  });
  await page.exposeFunction("__ezSay", say);
  await page.addInitScript(watch, watched);
  const overview = page.getByRole("heading", { name: "전체 프로젝트", exact: true });
  const commands = {
    clock: () => page.evaluate(() => Date.now()),
    /** Opens a session from one of its rows and waits until the page shows `text`. */
    open: async ({ title, text }) => {
      await page.getByText(title, { exact: true }).first().click();
      await page.getByText(text, { exact: true }).first().waitFor();
    },
    overview: async () => {
      await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
      await overview.waitFor();
    },
  };
  await page.goto(base, { waitUntil: "domcontentloaded" });
  await overview.waitFor();
  say({ answer: browser.version() });
  for (let command = await next(); command; command = await next()) {
    try {
      say({ answer: (await commands[command.do](command)) ?? null });
    } catch (error) {
      say({ failed: error.message });
    }
  }
} finally {
  await browser.close();
}
