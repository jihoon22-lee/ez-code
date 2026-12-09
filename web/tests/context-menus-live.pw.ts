import { expect, test, type Locator, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { createNativeChild } from "./native-children";
import { openPrivateBrowser } from "./private-browser";

// Context menus: right-click, long-press, the visible "…" buttons and the
// keyboard menu key open one shared item list per target.

const shots = process.env.EZ_PHASE5_SHOTS;

// Projects a test registered; they are unregistered afterwards so the sidebar
// of the shared instance only lists the current test's rows.
const registered: { base: string; id: string }[] = [];
test.afterEach(async ({ page }) => {
  for (const p of registered.splice(0)) await page.request.delete(`${p.base}/api/projects/${p.id}`, { headers: { Origin: p.base } });
});

async function setup(page: Page, scheme: "dark" | "light" = "dark") {
  await page.emulateMedia({ colorScheme: scheme });
  const { root, base, post } = await openPrivateBrowser(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const dir = mkdtempSync(join(root, "test-workspaces/menus-"));
  const git = (cwd: string, ...args: string[]) =>
    execFileSync("git", ["-c", "user.name=ez", "-c", "user.email=ez@example.invalid", ...args], { cwd, stdio: "pipe" });

  // A Git workspace with one committed file changed and one untracked, and a plain folder.
  const atlas = join(dir, "Atlas API");
  mkdirSync(join(atlas, "src"), { recursive: true });
  writeFileSync(join(atlas, "src/app.ts"), "export const a = 1;\n");
  writeFileSync(join(atlas, "README.md"), "# Atlas\n");
  git(atlas, "init", "-q", "-b", "main");
  git(atlas, "add", ".");
  git(atlas, "commit", "-q", "-m", "init");
  writeFileSync(join(atlas, "src/app.ts"), "export const a = 2;\n");
  writeFileSync(join(atlas, "notes.txt"), "todo\n");
  const plain = join(dir, "Mobile Client");
  mkdirSync(plain);
  const projects: Project[] = [await post("/api/projects", { directory: atlas }), await post("/api/projects", { directory: plain })];

  for (const p of projects) registered.push({ base, id: p.id });
  const state = async (): Promise<StateSnapshot> => (await page.request.get(base + "/api/state")).json();
  const providers = (await state()).providers.sort((x, y) => x.version.localeCompare(y.version, undefined, { numeric: true }));
  const create = async (project: number, provider: number, title: string): Promise<string> =>
    (await post("/api/sessions", {
      project: projects[project].id,
      workspace: projects[project].workspaces[0].id,
      provider: providers[provider].id,
      model: "demo/demo",
      agent: "build",
      title,
    })).key;
  const a = await create(0, 1, "라우트 검토");
  const b = await create(0, 0, "오류 응답 정리");
  const c = await create(1, 1, "탐색 개선");
  const d = await create(1, 0, "색상 토큰");
  await page.reload();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();

  const sidebar = page.getByRole("navigation", { name: "핵심 보기" }).locator("xpath=..");
  const row = (key: string) => sidebar.locator(`[data-sidebar-session="${key}"]`);
  const menu = () => page.getByRole("menu");
  const labels = async () => (await menu().getByRole("menuitem").allInnerTexts()).map((t) => t.split("\n")[0].trim());
  const shot = async (name: string) => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    await page.waitForTimeout(350);
    await page.screenshot({ path: join(shots, name + ".png") });
  };
  return { root, base, post, page, projects, a, b, c, d, atlas, sidebar, row, menu, labels, shot, state };
}

const tabsOf = (pane: Locator) => pane.getByRole("tablist", { name: /세션 탭/ }).getByRole("tab");

test("사이드바 세션 행과 탭의 메뉴는 오른쪽 클릭, … 버튼, 메뉴 키에서 같은 항목을 보여 준다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page);
  const { a, b, c, row, menu, labels } = s;

  // Open one session so the split has something to sit beside.
  await row(b).getByRole("button").filter({ hasText: "오류 응답 정리" }).click();
  await expect(page.getByRole("group", { name: "세션 패널" })).toBeVisible();

  // Right-click and the row's "…" button list the same items.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await expect(menu()).toBeVisible();
  const viaContext = await labels();
  expect(viaContext).toEqual(expect.arrayContaining(["열기", "옆 분할에서 열기", "상단 고정", "이름 변경", "세션 분기", "세션 ID 복사", "보관함으로 이동", "세션 영구 삭제"]));
  await expect(menu().getByRole("menuitem", { name: /협업/ })).toBeVisible();
  await s.shot("sidebar-session-menu-dark");
  await page.keyboard.press("Escape");
  await expect(menu()).toHaveCount(0);
  await row(a).hover();
  await row(a).getByRole("button", { name: /라우트 검토 메뉴/ }).click();
  expect(await labels()).toEqual(viaContext);
  await page.keyboard.press("Escape");

  // "옆 분할에서 열기" creates the split with that session on the right.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await menu().getByRole("menuitem", { name: /옆 분할에서 열기/ }).click();
  const left = page.getByRole("group", { name: "왼쪽 세션 패널" });
  const right = page.getByRole("group", { name: "오른쪽 세션 패널" });
  await expect(right.locator(`[data-session-key="${a}"]`)).toBeVisible();
  await expect(left.locator(`[data-session-key="${b}"]`)).toBeVisible();

  // Already open: the entry becomes a move to the other pane.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await expect(menu().getByRole("menuitem", { name: "반대 패널로 이동" })).toBeVisible();
  await expect(menu().getByRole("menuitem", { name: /옆 분할에서 열기/ })).toHaveCount(0);
  await page.keyboard.press("Escape");

  // A submenu: collaboration, with the review gated on provider capability.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await menu().getByRole("menuitem", { name: /협업/ }).hover();
  await expect(page.getByRole("menuitem", { name: /같은 질문 비교/ })).toBeVisible();
  await s.shot("sidebar-session-submenu-dark");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");

  // Pin and unpin through the menu.
  await row(c).click({ button: "right", position: { x: 60, y: 10 } });
  await menu().getByRole("menuitem", { name: "상단 고정" }).click();
  await row(c).click({ button: "right", position: { x: 60, y: 10 } });
  await expect(menu().getByRole("menuitem", { name: "고정 해제" })).toBeVisible();
  await menu().getByRole("menuitem", { name: "고정 해제" }).click();

  // Tabs: a new session opens in the focused (right) pane, then the tab's menu.
  await row(c).getByRole("button").filter({ hasText: "탐색 개선" }).click();
  await expect(tabsOf(right)).toHaveCount(2);
  const tab = tabsOf(right).filter({ hasText: "탐색 개선" });
  await tab.click({ button: "right" });
  await expect(menu().getByRole("menuitem", { name: "탭 닫기", exact: true })).toBeVisible();
  expect((await labels()).slice(0, 4)).toEqual(["탭 닫기", "다른 탭 닫기", "오른쪽 탭 닫기", "이 패널의 탭 모두 닫기"]);
  await expect(menu().getByRole("menuitem", { name: /오른쪽 탭 닫기/ })).toHaveAttribute("aria-disabled", "true");
  await s.shot("tab-menu-dark");
  await page.keyboard.press("Escape");

  // The pane's "⋯" shows the active tab's menu.
  await right.getByRole("button", { name: "탭 작업" }).click();
  expect(await labels()).toEqual(expect.arrayContaining(["탭 닫기", "다른 탭 닫기", "이름 변경", "사이드바에서 보기"]));
  await page.keyboard.press("Escape");

  // Keyboard: the menu key (Shift+F10) on a focused tab opens it, and the
  // arrow keys still move between tabs.
  await tabsOf(right).first().focus();
  await page.keyboard.press("Shift+F10");
  await expect(menu()).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(tabsOf(right).first()).toBeFocused();
  await page.keyboard.press("ArrowRight");
  await expect(tabsOf(right).nth(1)).toHaveAttribute("aria-selected", "true");

  // "오른쪽 탭 닫기" closes what follows; "다른 탭 닫기" leaves only the tab it was opened on.
  await tabsOf(right).first().click({ button: "right" });
  await menu().getByRole("menuitem", { name: /^오른쪽 탭 닫기/ }).click();
  await expect(tabsOf(right)).toHaveCount(1);
  await row(c).getByRole("button").filter({ hasText: "탐색 개선" }).click();
  await expect(tabsOf(right)).toHaveCount(2);
  await tabsOf(right).first().click({ button: "right" });
  await menu().getByRole("menuitem", { name: "다른 탭 닫기", exact: true }).click();
  await expect(tabsOf(right)).toHaveCount(1);

  // "모두 닫기" closes the pane (and the split).
  await tabsOf(right).first().click({ button: "right" });
  await menu().getByRole("menuitem", { name: "모두 닫기", exact: true }).click();
  await expect(right).toHaveCount(0);
  await expect(left).toHaveCount(0);

  // The browser's own menu stays where text is edited or Shift is held.
  await row(a).getByRole("button").filter({ hasText: "라우트 검토" }).click();
  const composer = page.locator("textarea").first();
  await composer.fill("선택할 텍스트");
  await composer.click({ button: "right" });
  await expect(menu()).toHaveCount(0);
  await row(a).click({ button: "right", modifiers: ["Shift"], position: { x: 60, y: 10 } });
  await expect(menu()).toHaveCount(0);
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await expect(menu()).toBeVisible();
});

test("파일·Git·터미널·프로젝트 메뉴", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page);
  const { a, row, menu, labels } = s;
  await row(a).getByRole("button").filter({ hasText: "라우트 검토" }).click();
  const panel = page.locator("#right-sidebar");
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  await panel.getByRole("tab", { name: "파일", exact: true }).click();

  // File tree: quote into the conversation, copy paths, diff for a changed file.
  await panel.getByRole("button", { name: "src", exact: true }).click();
  const appRow = panel.locator('[data-tree-path="src/app.ts"]');
  await appRow.click({ button: "right", position: { x: 40, y: 8 } });
  expect(await labels()).toEqual(expect.arrayContaining(["열기", "대화에 인용", "Diff 보기", "상대 경로 복사", "절대 경로 복사", "이 폴더에서 터미널 열기", "이름 변경", "삭제"]));
  await s.shot("file-menu-dark");
  await menu().getByRole("menuitem", { name: "대화에 인용" }).click();
  await expect(page.locator("textarea").first()).toHaveValue(/@src\/app\.ts /);

  // An unchanged file has its diff entry disabled with a reason.
  await panel.locator('[data-tree-path="README.md"]').click({ button: "right", position: { x: 40, y: 8 } });
  await expect(menu().getByRole("menuitem", { name: /Diff 보기/ })).toHaveAttribute("aria-disabled", "true");
  await expect(menu().getByText("변경된 파일이 아닙니다")).toBeVisible();
  await page.keyboard.press("Escape");

  // Diff for the changed file lands in the Git panel.
  await appRow.click({ button: "right", position: { x: 40, y: 8 } });
  await menu().getByRole("menuitem", { name: "Diff 보기" }).click();
  await expect(panel.getByRole("tab", { name: "Git", exact: true })).toHaveAttribute("aria-selected", "true");
  await expect(panel.getByText("+export const a = 2;")).toBeVisible();

  // Git change row.
  const change = panel.getByRole("button", { name: "notes.txt", exact: true });
  await change.click({ button: "right" });
  expect(await labels()).toEqual(expect.arrayContaining(["Diff 보기", "파일 열기", "스테이징", "대화에 인용", "상대 경로 복사", "절대 경로 복사", "변경 되돌리기"]));
  await s.shot("git-menu-dark");
  await menu().getByRole("menuitem", { name: "스테이징" }).click();
  await expect(panel.getByText("스테이징됨 (1)")).toBeVisible();
  await change.click({ button: "right" });
  await expect(menu().getByRole("menuitem", { name: "스테이징 해제" })).toBeVisible();
  await expect(menu().getByRole("menuitem", { name: /변경 되돌리기/ })).toHaveAttribute("aria-disabled", "true");
  await page.keyboard.press("Escape");

  // Terminal tabs: two shells, then close one from its menu.
  await panel.getByRole("tab", { name: "터미널", exact: true }).click();
  await panel.getByRole("button", { name: "새 터미널 열기" }).click();
  await panel.getByRole("button", { name: "새 터미널", exact: true }).click();
  const closers = panel.getByRole("button", { name: /^터미널 \d+ 닫기$/ });
  await expect(closers).toHaveCount(2);
  const tab = panel.locator("[data-terminal-id]").first();
  await tab.click({ button: "right" });
  expect(await labels()).toEqual(["닫기", "다른 터미널 닫기", "다시 시작", "출력을 대화에 인용", "새 터미널", "하단에 도킹"]);
  await expect(menu().getByRole("menuitem", { name: "다시 시작" })).toHaveAttribute("aria-disabled", "true");
  await s.shot("terminal-menu-dark");
  await menu().getByRole("menuitem", { name: "다른 터미널 닫기" }).click();
  // Closing the others asks first, and names how many shells go.
  const confirm = page.getByRole("dialog");
  await expect(confirm).toContainText("터미널 1개를 닫습니다");
  await s.shot("terminal-close-others-confirm-dark");
  await confirm.getByRole("button", { name: "취소" }).click();
  await expect(closers).toHaveCount(2);
  await tab.click({ button: "right" });
  await menu().getByRole("menuitem", { name: "다른 터미널 닫기" }).click();
  await confirm.getByRole("button", { name: "1개 닫기" }).click();
  await expect(closers).toHaveCount(1);
  await panel.locator("[data-terminal-id]").first().click({ button: "right" });
  await menu().getByRole("menuitem", { name: "닫기", exact: true }).click();
  await expect(closers).toHaveCount(0);

  // Project row: files of a project other than the focused session's.
  const sidebar = s.sidebar;
  const header = sidebar.getByRole("button", { name: /Mobile Client/ }).first();
  await header.click({ button: "right" });
  expect(await labels()).toEqual([
    "새 세션", "터미널 열기", "파일 보기", "Git 변경 보기", "즐겨찾기", "모든 프로젝트 접기", "경로 복사", "프로젝트 설정", "등록 해제",
  ]);
  await s.shot("project-menu-dark");
  await menu().getByRole("menuitem", { name: "파일 보기" }).click();
  await expect(panel.getByRole("tab", { name: "파일", exact: true })).toHaveAttribute("aria-selected", "true");
  await expect(panel.getByText("Mobile Client", { exact: true }).first()).toBeVisible();
});

test("모바일에서는 … 버튼이 같은 항목을 연다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(120000);
  const s = await setup(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션" }).click();
  const moreButton = s.row(s.a).getByRole("button", { name: /라우트 검토 메뉴/ });
  await expect(moreButton).toBeVisible();
  await moreButton.click();
  const items = await s.labels();
  expect(items).toEqual(expect.arrayContaining(["열기", "상단 고정", "이름 변경", "세션 분기", "세션 ID 복사"]));
  expect(items).not.toContain("옆 분할에서 열기");
  await s.shot("mobile-session-menu-dark");
});

test("대시보드 카드와 응답 필요 행의 메뉴", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(120000);
  const s = await setup(page);
  const { menu, labels } = s;
  const card = page.getByTitle("⌘/Ctrl 클릭: 다른 패널에 열기").filter({ hasText: "오류 응답 정리" }).first();
  await expect(card).toBeVisible();
  await card.click({ button: "right" });
  expect(await labels()).toEqual(["열기", "옆 분할에서 열기", "상단 고정", "보관함으로 이동"]);
  await s.shot("dashboard-card-menu-dark");
  await menu().getByRole("menuitem", { name: "상단 고정" }).click();
  await card.click({ button: "right" });
  await expect(menu().getByRole("menuitem", { name: "고정 해제" })).toBeVisible();
  await menu().getByRole("menuitem", { name: "열기", exact: true }).click();
  await expect(page.getByRole("group", { name: "세션 패널" })).toBeVisible();
});

test("메뉴 스크린샷 (밝은 테마)", async ({ page }) => {
  test.skip(!shots || process.env.EZ_CODE_TEST_SHELL !== "1", "Set EZ_PHASE5_SHOTS to capture");
  test.setTimeout(180000);
  const s = await setup(page, "light");
  const { a, b, row, menu } = s;
  await row(b).getByRole("button").filter({ hasText: "오류 응답 정리" }).click();
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await s.shot("sidebar-session-menu-light");
  await menu().getByRole("menuitem", { name: /협업/ }).hover();
  await s.shot("sidebar-session-submenu-light");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await tabsOf(page.getByRole("group", { name: "세션 패널" })).first().click({ button: "right" });
  await s.shot("tab-menu-light");
});

// createNativeChild is shared with the pane spec; the sub-agent menus need a
// real Native child, created through the Native API of the private instance.
test("서브에이전트 행과 칩의 메뉴", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page);
  const { a, root, row, menu, labels } = s;
  const kid = await createNativeChild(root, a, "라우트 테스트 작성");
  await expect.poll(async () => (await s.state()).sessions.find((x) => x.key === kid)?.parentNative, { timeout: 30000 }).toBe(a.split("~")[1]);
  await page.reload();
  await row(a).getByRole("button", { name: "서브에이전트 1개 펼치기" }).click();
  await expect(row(kid)).toBeVisible();
  await row(kid).click({ button: "right", position: { x: 60, y: 8 } });
  expect(await labels()).toEqual(["열기", "옆 분할에서 열기", "부모 세션으로 이동", "이름 변경", "세션 분기", "세션 ID 복사", "세션 영구 삭제"]);
  await s.shot("sidebar-subagent-menu-dark");
  await menu().getByRole("menuitem", { name: "열기", exact: true }).click();
  const chip = page.getByRole("tab", { name: /라우트 테스트 작성/ });
  await expect(chip).toHaveAttribute("aria-selected", "true");
  await chip.click({ button: "right" });
  expect(await labels()).toEqual(["열기", "이름 변경", "세션 ID 복사"]);
  await s.shot("chip-menu-dark");
  await page.keyboard.press("Escape");
  await page.getByRole("tab", { name: /메인/ }).click({ button: "right" });
  expect(await labels()).toEqual(["메인 대화 열기", "세션 ID 복사"]);
});

// A dialog opened from a menu must hand the page back when it closes. Two
// copies of the Radix layer internals left body{pointer-events:none} behind and
// the whole app stopped taking clicks.
test("메뉴에서 연 대화상자를 닫아도 화면이 계속 클릭된다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page);
  const { a, b, row, menu } = s;
  const bodyPointer = () => page.evaluate(() => document.body.style.pointerEvents);
  const reacts = async () => {
    await row(b).getByRole("button").filter({ hasText: "오류 응답 정리" }).click({ timeout: 5000 });
    await expect(page.locator(`[data-session-key="${b}"]`)).toBeVisible({ timeout: 5000 });
  };

  // Right-click: delete -> cancel.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await menu().getByRole("menuitem", { name: "세션 영구 삭제" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "취소" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(await bodyPointer()).not.toBe("none");
  await reacts();

  // The same through the row's "…" button.
  await row(a).hover();
  await row(a).getByRole("button", { name: /라우트 검토 메뉴/ }).click();
  await menu().getByRole("menuitem", { name: "세션 영구 삭제" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "취소" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(await bodyPointer()).not.toBe("none");
  await row(a).getByRole("button").filter({ hasText: "라우트 검토" }).click({ timeout: 5000 });
  await expect(page.locator(`[data-session-key="${a}"]`)).toBeVisible({ timeout: 5000 });

  // Rename: open, cancel, and the page still reacts.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await menu().getByRole("menuitem", { name: "이름 변경" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(await bodyPointer()).not.toBe("none");
  await row(b).getByRole("button").filter({ hasText: "오류 응답 정리" }).click({ timeout: 5000 });
  await expect(page.locator(`[data-session-key="${b}"]`)).toBeVisible({ timeout: 5000 });
});
