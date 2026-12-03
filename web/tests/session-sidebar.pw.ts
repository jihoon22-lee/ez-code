import { expect, test } from "@playwright/test";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { installBrowserOnlyFixture } from "./performance-fixture";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (
  !instance ||
  realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")
)
  throw new Error("Use the isolated browser test instance");
const access = JSON.parse(readFileSync(join(instance, "access.json"), "utf8"));
if (access.Public)
  throw new Error("The sidebar test requires a local-only instance");

test("세션 3천 개의 통합 목록에서 그룹·작업 경로·포커스·필터를 유지한다", async ({
  page,
}) => {
  const projects = ["A", "B"].map((id) => ({
    id,
    name: "프로젝트 " + id,
    directory: "/fixture/" + id,
    workspaces: ["main", "feature"].map((name) => ({
      id: id + "-" + name,
      directory: "/fixture/" + id + "/" + name,
      host: "local",
    })),
  }));
  const sessions = Array.from({ length: 3000 }, (_, i) => {
    const project = projects[i % 2],
      workspace = project.workspaces[Math.floor(i / 2) % 2];
    return {
      key: "session-" + i,
      title: "대화 " + i,
      native: "native-" + i,
      project: project.id,
      workspace: workspace.id,
      provider: "provider-fixture",
      status: i === 2999 ? "busy" : "idle",
      agent: "build",
      model: "demo/demo",
      updated: i,
      attention: { known: true, questions: 0, permissions: 0 },
    };
  });
  await installBrowserOnlyFixture(page);
  await page.addInitScript(() => {
    Object.assign(window, {
      __ezPerfTrackSource: (source: EventSource) => {
        Object.assign(window, {
          removeFixtureSession: (key: string) =>
            source.dispatchEvent(
              new MessageEvent("remove", { data: JSON.stringify(key) }),
            ),
        });
      },
    });
  });
  await page.route("**/api/state", (route) =>
    route.fulfill({
      json: {
        epoch: "fixture",
        revision: 1,
        cloneRoot: "/fixture",
        projects,
        sessions,
        providers: [
          {
            id: "provider-fixture",
            name: "Provider",
            version: "2.4.3",
            epoch: "fixture-epoch",
            models: ["demo/demo"],
            agents: ["build"],
            lifecycle: "running",
            health: { process: true, api: true, stream: true },
          },
        ],
      },
    }),
  );
  await page.setViewportSize({ width: 1440, height: 960 });
  await page.goto("http://localhost:" + access.Local);
  const list = page.locator(".session-list");
  const groups = list.locator(".branch-toggle");
  const first = list.getByRole("button", { name: "프로젝트 A 펼침 전환" });
  await expect(first).toHaveAttribute("aria-expanded", "true");
  await expect(list.locator("li").first()).toHaveAttribute(
    "aria-setsize",
    "3006",
  );
  expect(await list.locator("button.session").count()).toBeLessThan(60);
  await first.focus();
  await first.press("End");
  const last = list.locator("button.session").filter({ hasText: "대화 2999" });
  await expect(last).toBeFocused();
  await expect(last).toBeInViewport();
  await expect(last).toHaveAccessibleDescription(
    "프로젝트 B · /fixture/B/feature",
  );
  await list.evaluate((node) => {
    node.scrollTop = 0;
  });
  await expect(last).toBeFocused();
  await last.press("Shift+Tab");
  await expect(list.locator("button.session").filter({ hasText: "대화 2995" })).toBeFocused();
  await page.evaluate(() =>
    (
      window as unknown as { removeFixtureSession(key: string): void }
    ).removeFixtureSession("session-2995"),
  );
  await expect(last).toBeFocused();
  await page.keyboard.press("Home");
  await expect(first).toBeFocused();
  await first.press("Enter");
  await expect(first).toHaveAttribute("aria-expanded", "false");
  await expect(groups).toHaveCount(2);
  await page.getByText("검색 필터", { exact: true }).click();
  const filter = page.getByLabel("세션 상태 필터");
  await filter.selectOption("running");
  await expect(list.locator("button.session")).toHaveCount(1);
  await expect(last).toBeVisible();
  await page.getByLabel("세션 목록 보기").selectOption("status");
  await expect(list.locator(".session-group")).toHaveText(/실행 중/);
  await filter.selectOption("");
  await page.getByLabel("세션 목록 보기").selectOption("project");
  await expect(first).toHaveAttribute("aria-expanded", "false");
  await first.click();
  const search = page.getByRole("textbox", { name: "세션 검색" });
  await search.fill("native-2999");
  await expect(list.locator("button.session")).toHaveCount(1);
  await expect(last).toBeVisible();
  await last.click();
  await search.fill("");
  await expect(last).toHaveAttribute("aria-current", "true");
  await expect(last).toBeInViewport();
  expect(await list.locator("button.session").count()).toBeLessThan(60);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("button", { name: "세션 목록 열기" }).click();
  await expect(last).toBeInViewport();
  await page.getByLabel("사이드바 프로젝트 검색").fill("/fixture/A");
  await expect(list.getByRole("button", { name: "프로젝트 A 펼침 전환" })).toBeVisible();
  await expect(last).toHaveCount(0);
});
