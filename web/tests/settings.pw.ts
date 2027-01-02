// The app's settings and those of a Project as screens, in the built app:
// every part on both sizes, what is kept as soon as it is chosen, and the ways
// in and out.
import { expect as usual, test, type Browser, type Page } from "@playwright/test";
import { PROJECT_PARTS, SETTINGS_PARTS } from "../src/lib/settings-parts";
import { crampedButtons } from "./cramped";
import { hitOverlaps } from "./hit-overlaps";
import { screenWorld } from "./screen-fixture";
import { openScreen, ORIGIN } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";
import { atRest } from "./session-page";
import { settingsServer } from "./settings-fixture";

test.describe.configure({ mode: "parallel", timeout: 120_000 });
const expect = usual.configure({ timeout: 20_000 });

async function open(browser: Browser, options: Partial<Parameters<typeof openScreen>[2]> = {}) {
  const world = screenWorld(Date.now(), daemonFeatures());
  const server = settingsServer(world);
  const screen = await openScreen(browser, world, {
    ready: "전체 프로젝트로 이동", ...options,
    reply: (request, url) => options.reply?.(request, url) ?? server.reply(request, url),
  });
  return { ...screen, world, server };
}

// The width of the window: a phone, and desktops down to one with two open sidebars and little between them.
for (const width of [390, 768, 1024, 1440])
  test(`너비 ${width}px: 두 설정의 구역이 화면에 들어가고, 버튼이 겹치거나 두 줄이 되지 않는다`, async ({ browser }) => {
    const phone = width < 768;
    const { page, shot, unanswered } = await open(browser, { phone, at: "/?view=settings" });
    await page.setViewportSize({ width, height: 900 });
    const places = [
      ...["", ...SETTINGS_PARTS].map((part) => [`settings-${part || "names"}`, `/?view=settings${part && `&part=${part}`}`]),
      ...["", ...PROJECT_PARTS].map((part) => [`project-${part || "names"}`, `/?view=project&project=pay${part && `&part=${part}`}`]),
    ];
    const wrong: Record<string, unknown> = {};
    for (const [name, at] of places) {
      await page.goto(ORIGIN + at);
      const scroller = page.locator("[data-settings]");
      await expect(scroller.getByRole("heading", { level: 1 })).toBeVisible();
      await page.waitForLoadState("networkidle");
      await expect(scroller.getByText(/읽는 중…|확인하는 중…/)).toHaveCount(0);
      const wide = await scroller.evaluate((el) => el.scrollWidth - el.clientWidth);
      const cramped = await crampedButtons(page, "[data-settings]");
      const overlaps = phone ? await hitOverlaps(page, "[data-settings]") : [];
      if (wide > 0 || cramped.length > 0 || overlaps.length > 0) wrong[name] = { wide, cramped, overlaps };
      await shot(`${name}-${width}`);
    }
    expect(wrong).toEqual({});
    expect([...unanswered]).toEqual([]);
  });

const expectAt = (page: Page, address: string) => expect.poll(() => page.url().slice(ORIGIN.length)).toBe(address);
const title = (page: Page) => page.locator("[data-settings] h1");

test("데스크톱: 구역을 옮겨 다녀도 ‘돌아가기’와 뒤로 가기는 설정을 연 대화로 간다", async ({ browser }) => {
  const { page, world } = await open(browser, { ready: "메시지 보내기" });
  const pane = page.locator(`[data-session-key="${world.focus}"]`);
  const names = page.getByRole("navigation", { name: "설정 목록" });
  const part = (name: string) => names.getByRole("button", { name, exact: true });
  const gear = page.getByRole("banner").getByRole("button", { name: "설정", exact: true });
  await gear.click();
  await expectAt(page, "/?view=settings");
  // No part is chosen: the first one shows. The focus stays on the button, which is still there.
  await expect(part("화면")).toHaveAttribute("aria-current", "page");
  await expect(gear).toBeFocused();
  for (const [name, id] of [["알림", "notify"], ["앱", "app"], ["연결된 브라우저", "browsers"]]) {
    await part(name).click();
    await expect(part(name)).toHaveAttribute("aria-current", "page");
    await expect(part(name)).toBeFocused();
    await expectAt(page, `/?view=settings&part=${id}`);
  }
  await page.reload();
  await expect(part("연결된 브라우저")).toHaveAttribute("aria-current", "page");
  await expect(page.getByText("Safari · iPhone")).toBeVisible();
  await names.getByRole("button", { name: "돌아가기" }).click();
  await expect(pane).toBeVisible();
  await page.goForward();
  await expect(part("연결된 브라우저")).toHaveAttribute("aria-current", "page");
  await page.goBack();
  await expect(pane).toBeVisible();

  // From one screen of the settings to another one: each is a place of its own.
  await gear.click();
  await part("에이전트").click();
  await page.getByRole("button", { name: /^Provider 관리/ }).click();
  await expectAt(page, "/?view=providers");
  await page.goBack();
  await expectAt(page, "/?view=settings&part=agents");
  await expect(part("에이전트")).toHaveAttribute("aria-current", "page");
});

test("휴대폰: 이름의 목록에서 구역으로, 뒤로 가면 목록으로, 카드에서 연 구역에서는 카드로 간다", async ({ browser }) => {
  const { page, world } = await open(browser, { phone: true, ready: "메시지 보내기" });
  const pane = page.locator(`[data-session-key="${world.focus}"]`);
  const row = (name: string) => page.getByRole("navigation", { name: /목록$/ }).getByRole("button", { name: new RegExp(`^${name}`) });
  const back = page.getByRole("button", { name: "돌아가기" });
  await page.getByRole("banner").getByRole("button", { name: "설정", exact: true }).tap();
  await expect(title(page)).toHaveText("설정");
  await row("에이전트").tap();
  await expect(title(page)).toHaveText("에이전트");
  await expect(title(page)).toBeFocused();
  await expectAt(page, "/?view=settings&part=agents");
  await atRest(page);
  await page.goBack();
  await expect(row("에이전트")).toBeFocused();
  // The button above does the same, and is no step of its own.
  await row("알림").tap();
  await page.getByRole("button", { name: "설정 목록" }).tap();
  await expect(row("알림")).toBeFocused();
  await expectAt(page, "/?view=settings");
  await back.tap();
  await expect(pane).toBeVisible();

  const card = page.locator("[data-approval-card]").first();
  await card.getByRole("button", { name: "다른 선택" }).tap();
  await page.getByRole("menuitem", { name: "승인 설정" }).tap();
  await expect(title(page)).toHaveText("승인과 접근");
  await expectAt(page, "/?view=project&project=pay&part=access");
  await atRest(page);
  await page.goBack();
  await expect(card).toBeVisible();
  await atRest(page);
  await page.goForward();
  await expect(title(page)).toHaveText("승인과 접근");
  await page.getByRole("button", { name: "결제 서비스 목록" }).tap();
  await expect(title(page)).toHaveText("결제 서비스");
  await back.tap();
  await expect(card).toBeVisible();
});

test("창을 좁히고 넓혀도 설정이 남고, 고르지 않은 구역은 휴대폰 너비에서 목록으로 보인다", async ({ browser }) => {
  const { page, world } = await open(browser, { ready: "메시지 보내기" });
  await page.getByRole("banner").getByRole("button", { name: "설정", exact: true }).click();
  await expect(page.locator('[data-settings="display"]')).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('[data-settings="names"]')).toBeVisible();
  await page.getByRole("button", { name: /^알림/ }).click();
  await expect(title(page)).toHaveText("알림");
  // The part gets an entry of its own only while the window is narrow, and that a moment after the press.
  await expectAt(page, "/?view=settings&part=notify");
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(page.getByRole("navigation", { name: "설정 목록" }).getByRole("button", { name: "알림", exact: true })).toHaveAttribute("aria-current", "page");
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(title(page)).toHaveText("알림");
  await atRest(page);
  await page.goBack();
  await expect(page.locator('[data-settings="names"]')).toBeVisible();
  await atRest(page);
  await page.goBack();
  await expect(page.locator(`[data-session-key="${world.focus}"]`)).toBeVisible();
});

for (const phone of [false, true])
  test(`${phone ? "휴대폰: " : ""}명령 팔레트가 설정의 구역을 찾고, 늦게 온 결과는 이름이 같은 명령을 밀어내지 않는다`, async ({ browser }) => {
    const { page, shot } = await open(browser, { phone, at: "/?view=overview" });
    let found = () => {};
    let files: string[] = [];
    await page.route("**/api/search?*", (route) => route.fulfill({ json: { items: [], messages: [] } }));
    await page.route("**/api/workspaces/*/search?*", async (route) => {
      await new Promise<void>((go) => (found = go));
      await route.fulfill({ json: { matches: files.map((path) => ({ path })) } });
    });
    const row = page.locator("[cmdk-item]");
    const chosen = page.locator('[cmdk-item][aria-selected="true"]');
    const search = async (query: string, ...answer: string[]) => {
      files = answer;
      if ((await page.locator("[cmdk-input]").count()) === 0) await page.keyboard.press("Control+k");
      const asked = page.waitForRequest("**/api/workspaces/*/search?*");
      await page.locator("[cmdk-input]").fill(query);
      await asked;
    };
    const arrive = async (name: string) => {
      await expect(row.filter({ hasText: name })).toHaveCount(0);
      // The route may still be on its way to its own wait.
      await expect.poll(async () => { found(); return row.filter({ hasText: name }).count(); }).toBe(1);
    };

    await search("프로젝트 등록", "docs/프로젝트 등록.md");
    await expect(chosen).toContainText("로컬 폴더, 새 폴더");
    await arrive("프로젝트 등록.md");
    await expect(row.first()).toContainText("로컬 폴더, 새 폴더");
    await expect(chosen).toContainText("로컬 폴더, 새 폴더");
    expect(await crampedButtons(page, '[role="dialog"]')).toEqual([]);
    if (phone) expect(await hitOverlaps(page, '[role="dialog"]')).toEqual([]);
    await shot("palette-command");
    await page.keyboard.press("Enter");
    await expect(page.getByRole("dialog", { name: "프로젝트 등록" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);

    // What fits better comes to stand on top, and is what Enter opens.
    await search("dcs", "src/dcs.ts");
    await expect(chosen).toContainText("문서 포털");
    await arrive("dcs.ts");
    await expect(row.first()).toContainText("dcs.ts");
    await expect(chosen).toContainText("dcs.ts");

    for (const [query, name, id] of [["푸시", "설정: 알림", "notify"], ["묻지 않고", "프로젝트 설정: 승인과 접근", "access"]]) {
      await search(query);
      await expect(row.first()).toContainText(name);
      await row.first().click();
      await expect(page.locator(`[data-settings="${id}"]`)).toBeVisible();
    }
  });

test("프로젝트 설정은 고르는 즉시 저장하고, 저장하지 못한 것은 고른 그대로 두고 다시 묻는다", async ({ browser }) => {
  let refuse = false;
  const { page, server, world, tell } = await open(browser, {
    at: "/?view=project&project=pay",
    reply: (request) => (refuse && request.method() === "PATCH" ? Response.json({ error: "설정을 저장하지 못했습니다. 저장 공간을 확인하세요." }, { status: 507 }) : undefined),
  });
  const main = page.locator('[role="main"]');
  const sent = () => server.writes.map((w) => w.body);
  const status = main.getByRole("status");

  // One setting, one request, with what it was before and nothing else.
  await main.getByRole("switch", { name: "즐겨찾기" }).click();
  await expect(status).toHaveText("저장했습니다.");
  expect(sent()).toEqual([{ favorite: false, expected: { favorite: true } }]);
  await main.getByLabel("모드").selectOption("plan");
  await expect.poll(sent).toHaveLength(2);
  expect(sent()[1]).toEqual({ defaultAgent: "plan", expected: { defaultAgent: "", defaultProvider: "oc" } });
  // Another Provider has other models: what it does not know goes with the same request.
  await main.getByLabel("Provider").selectOption("cc");
  await expect.poll(sent).toHaveLength(3);
  expect(sent()[2]).toMatchObject({ defaultProvider: "cc", defaultModel: "" });
  await expect(main.getByLabel("모델").locator("option")).toHaveText(["지정 안 함", "claude-sonnet-5-6", "claude-opus-5-6"]);

  // A name is sent once it is typed to its end, also by leaving the screen.
  const name = main.getByRole("textbox", { name: "이름" });
  await name.fill("결제");
  await page.waitForTimeout(300);
  expect(sent()).toHaveLength(3);
  await name.press("Enter");
  await expect.poll(() => server.project.name).toBe("결제");
  await tell(["projects", world.snapshot.projects]);
  await expect(title(page)).toHaveText("결제");
  await name.fill("결제와 정산");
  await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
  await expect.poll(() => server.project.name).toBe("결제와 정산");
  await tell(["projects", world.snapshot.projects]);
  await expect(page.locator("#left-sidebar").getByText("결제와 정산", { exact: true })).toBeVisible();

  // What was not kept stays as it was chosen, with the reason and a way to ask again.
  await page.goBack();
  refuse = true;
  await main.getByLabel("모델").selectOption("claude-opus-5-6");
  const problem = main.getByRole("alert").filter({ hasText: "저장하지 못했습니다" });
  await expect(problem).toContainText("저장 공간을 확인하세요.");
  await expect(main.getByLabel("모델")).toHaveValue("claude-opus-5-6");
  refuse = false;
  await problem.getByRole("button", { name: "다시 시도" }).click();
  await expect(problem).toHaveCount(0);
  await expect(status).toHaveText("저장했습니다.");
  expect(server.project.defaultModel).toBe("claude-opus-5-6");
});
