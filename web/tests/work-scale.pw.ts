import { expect, test } from "@playwright/test";
import { join, resolve } from "node:path";
import { fixtureRead, workFixture } from "./render-fixture";
import { daemonFeatures, GENERATION, scenario, serverAt } from "./session-list-fixture";
import { installListProbe } from "./session-list-probe";

const ORIGIN = "http://ez-code.test";
const DIST = resolve(process.env.EZ_CODE_WEB_DIST ?? "dist");

// A real scroll pane matters: the day list may be clipped there before
// reaching the browser's viewport. A DOM-only test cannot check that.
for (const phone of [false, true]) {
  test(`작업 개요와 마감 651건의 달력 · ${phone ? "모바일" : "데스크톱"}`, async ({ browser }) => {
    test.skip(process.env.EZ_CODE_TEST_RENDER !== "1", "Run scripts/test-stack experience");
    test.setTimeout(90_000);
    const context = await browser.newContext({
      timezoneId: "UTC", isMobile: phone, hasTouch: phone,
      viewport: phone ? { width: 390, height: 844 } : { width: 1440, height: 960 },
    });
    try {
      const page = await context.newPage();
      const now = Date.now();
      const world = scenario({ now, seconds: 5, every: 1000, features: daemonFeatures() });
      const { snapshot, inbox, status } = serverAt(world, 0);
      const work = workFixture(snapshot.projects, 651);
      const calls: string[] = [];
      const problems: string[] = [];
      page.on("pageerror", (error) => problems.push(error.message));
      await page.route("**/*", (route) => {
        const url = new URL(route.request().url());
        const path = url.pathname;
        if (url.origin !== ORIGIN) return route.abort();
        if (!path.startsWith("/api/")) return route.fulfill({ path: join(DIST, path === "/" ? "index.html" : path) });
        const send = (json: unknown) => route.fulfill({ json });
        if (path === "/api/state") return send(snapshot);
        if (path === "/api/attention") return send({ items: inbox, revision: snapshot.revision });
        if (path === "/api/surfaces/status") return send(status);
        if (path === "/api/calendar") return send({ days: [], now, timezone: "UTC", offset: 0 });
        if (path === "/api/work") {
          const day = url.searchParams.get("overview");
          calls.push(day ? "brief" : "full");
          if (day) {
            for (const project of work) for (const row of project.tasks) row.due = day;
            return send({ projects: work.map((p) => {
              const reviews = p.tasks.filter((t) => t.status === "review");
              return { ...p, tasks: reviews.slice(0, 5), omittedReview: reviews.length - 5 };
            }) });
          }
        }
        const reply = fixtureRead(url, work);
        if (reply) return send(reply);
        problems.push(path);
        return route.fulfill({ status: 404, body: "unexpected request" });
      });
      await installListProbe(page, GENERATION, world.snapshot);
      await page.goto(ORIGIN, { waitUntil: "domcontentloaded" });
      await expect(page.getByRole("region", { name: "확인할 작업" }).locator("[data-task-row]")).toHaveCount(5);
      expect(calls).toEqual(["brief"]);
      if (phone) await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션", exact: true }).click();
      await page.getByRole("button", { name: /^작업과 메모/ }).first().click();
      await expect(page.locator("[data-work-view] [data-task-row]").first()).toBeVisible();
      expect(calls).toEqual(["brief", "full"]);
      await expect(page.locator("[data-work-view] [data-task-row]")).toHaveCount(651, { timeout: 20_000 });
      await page.getByRole("tab", { name: "보드", exact: true }).click();
      await page.locator('[data-board-column="held"] button[aria-expanded="false"]').click();
      const cards = page.locator("[data-board-card]");
      await expect(cards).toHaveCount(651, { timeout: 20_000 });
      expect(await cards.evaluateAll((list) => new Set(list.map((node) => node.getAttribute("data-board-card"))).size)).toBe(651);
      await page.getByRole("tab", { name: "달력", exact: true }).click();
      const rows = page.locator("[data-calendar-item]");
      await expect(rows).toHaveCount(24);
      if (!phone) {
        await rows.first().click({ button: "right" });
        await expect(page.locator("[data-menu-id]").first()).toBeVisible();
        await page.keyboard.press("Escape");
      }
      for (let count = 24; count < 651; count += 24) {
        await rows.last().evaluate((row) => row.scrollIntoView({ block: "end" }));
        await expect(rows).toHaveCount(Math.min(count + 24, 651));
      }
      expect(await rows.evaluateAll((list) => new Set(list.map((node) => node.getAttribute("data-calendar-item"))).size)).toBe(651);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      expect(problems).toEqual([]);
    } finally {
      await context.close();
    }
  });
}
