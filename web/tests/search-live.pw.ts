import { expect, test } from "@playwright/test";
import { mkdtempSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { sessionMenu } from "./session-page";

test("프로젝트를 바꿔 같은 이름의 파일을 열고 오래된 검색 결과로 이동한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell");
  test.setTimeout(120_000);
  const { root, base, post } = await openPrivateBrowser(page);
  const create = async (prefix: string) => {
    const directory = mkdtempSync(join(root, "test-workspaces", prefix));
    writeFileSync(join(directory, "weekly.md"), prefix + "보고서");
    return post("/api/projects", { directory, trust: true });
  };
  const a = await create("east-");
  const b = await create("west-");
  const state = await (await page.request.get(base + "/api/state")).json();
  const { key } = await post("/api/sessions", { project: a.id, workspace: a.workspaces[0].id,
    provider: state.providers[0].id, model: "demo/demo", agent: "build", title: "문서 검토" });
  const shots = process.env.EZ_PHASE3_SHOTS;
  const open = async () => {
    await page.goto(base + "/?session=" + encodeURIComponent(key));
    await expect(page.locator(`[data-session-key="${key}"] textarea`)).toBeVisible();
    await page.keyboard.press("Control+k");
    return page.locator("[cmdk-input]");
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.route("**/api/search?*", (route) => route.fulfill({ status: 503, body: "색인 응답 지연" }));
  await (await open()).fill("weekly");
  const hit = page.locator("[cmdk-item]").filter({ hasText: "weekly.md" });
  const searched = (project: { name: string; workspaces: { directory: string }[] }) =>
    page.getByRole("dialog").getByText(`${project.name} · ${project.workspaces[0].directory}`, { exact: true });
  await expect(searched(a)).toBeVisible();
  await expect(hit).toHaveCount(1);
  await page.getByLabel("프로젝트 필터").selectOption(b.id);
  await expect(searched(b)).toBeVisible();
  await expect(page.getByRole("button", { name: "세션·대화 다시 검색" })).toBeVisible();
  if (shots) await page.screenshot({ path: join(shots, "desktop-search.png") });
  await hit.click();
  await expect(page.locator(".cm-content").first()).toContainText("west-보고서");

  // The browser, virtual list and navigation are real. Provide a deterministic
  // 21-page history without making repeated model calls.
  await page.unroute("**/api/search?*");
  await page.route("**/api/search?*", (route) => route.fulfill({ json: {
    messages: [{ session: key, project: a.id, messageId: "m_21", snippet: "과거 기록의 주간 보고서" }],
    items: [], messageCoverage: { complete: 1, sessions: 1, characters: 4000 },
  } }));
  let count = 0;
  await page.route(/\/api\/sessions\/[^/]+\/messages\?/, (route) => {
    const n = Number(new URL(route.request().url()).searchParams.get("cursor") ?? 0);
    if (n) count++;
    return route.fulfill({ json: {
      messages: [{ id: "m_" + n, role: "user", text: n === 21 ? "과거 기록의 주간 보고서" : "검토 요청 " + n }],
      older: n === 21 ? "" : String(n + 1),
    } });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await (await open()).fill("주간 보고서");
  await page.getByLabel("프로젝트 필터").selectOption(a.id);
  await page.locator("[cmdk-item]").filter({ hasText: "과거 기록의 주간 보고서" }).click();
  const more = page.getByRole("button", { name: "이전 기록 더 찾기" });
  await expect(more).toBeVisible({ timeout: 25_000 });
  expect(count).toBe(20);
  if (shots) await page.screenshot({ path: join(shots, "mobile-search-more.png") });
  await more.click();
  const oldest = page.locator('[data-message-id="m_21"]');
  await expect(oldest).toBeInViewport();
  expect(count).toBe(21);
  await sessionMenu(page.locator("[data-session-key]").filter({ visible: true }), "대화 내 검색");
  await page.getByPlaceholder("대화 내용 검색…").fill("주간 보고서");
  await expect(page.getByText("1/1", { exact: true })).toBeVisible();
  if (shots) await page.screenshot({ path: join(shots, "mobile-search-found.png") });
});
