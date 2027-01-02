import { expect, test, type Locator, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { clickShortcutLabel } from "../src/lib/shortcuts";
import { dockTerm, PANE_TERMS } from "../src/lib/pane-terms";
import { CONVERSATION_TERMS } from "../src/lib/menus/conversation-menus";
import { SESSION_CONTROL_TERMS } from "../src/lib/session-control-features";
import type { Project, StateSnapshot } from "../src/lib/types";
import { createNativeChild } from "./native-children";
import { openPrivateBrowser } from "./private-browser";
import { menuEntry, openSessionMenu, sessionMenu, subMenu } from "./session-page";
import { mainViews } from "./sidebar-page";

// Context menus: right-click, long-press, the visible "…" buttons and the
// keyboard menu key open one shared item list per target.

const shots = process.env.EZ_PHASE5_SHOTS;
// Screenshots are taken in both themes; plain runs use the dark one only.
const schemes: ("dark" | "light")[] = shots ? ["dark", "light"] : ["dark"];

// Projects a test registered; they are unregistered afterwards so the sidebar
// of the shared instance only lists the current test's rows.
const registered: { base: string; id: string }[] = [];
test.afterEach(async ({ page }) => {
  for (const p of registered.splice(0)) {
    // A running terminal keeps its project registered, and the Daemon caps live terminals.
    const state = (await (await page.request.get(`${p.base}/api/state`)).json()) as StateSnapshot;
    for (const workspace of state.projects.find((x) => x.id === p.id)?.workspaces ?? []) await closeTerminals(page, p.base, workspace.id);
    // A run that just ended (or a terminal still closing) can hold the unregistration back for a moment.
    await expect
      .poll(async () => (await page.request.delete(`${p.base}/api/projects/${p.id}`, { headers: { Origin: p.base } })).status(), { timeout: 20000 })
      .toBeLessThan(300);
  }
});

// The Daemon accepts 10 pairings per minute from one host; this spec pairs a
// browser per test, so it spaces them out instead of tripping that limit.
const pairedAt: number[] = [];
async function pairSlot() {
  for (;;) {
    const now = Date.now();
    while (pairedAt.length && now - pairedAt[0] > 60_000) pairedAt.shift();
    if (pairedAt.length < 6) break;
    await new Promise((r) => setTimeout(r, 60_000 - (now - pairedAt[0]) + 100));
  }
  pairedAt.push(Date.now());
}

async function setup(page: Page, scheme: "dark" | "light" = "dark", viewport: { width: number; height: number } = { width: 1440, height: 900 }) {
  await page.emulateMedia({ colorScheme: scheme });
  await pairSlot();
  const { root, base, post } = await openPrivateBrowser(page);
  await page.setViewportSize(viewport);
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
  const projects: Project[] = [await post("/api/projects", { directory: atlas, trust: true }), await post("/api/projects", { directory: plain, trust: true })];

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

  // A new session's request state is unknown for a moment; the menus (rightly) hold
  // rename, branch, archive and delete back until it is known.
  await expect
    .poll(async () => (await state()).sessions.filter((x) => [a, b, c, d].includes(x.key)).every((x) => x.attention.known), { timeout: 30000 })
    .toBe(true);
  const sidebar = mainViews(page).locator("xpath=..");
  const row = (key: string) => sidebar.locator(`[data-sidebar-session="${key}"]`);
  const menu = () => page.getByRole("menu");
  const labels = async () => (await menu().getByRole("menuitem").allInnerTexts()).map((t) => t.split("\n")[0].trim());
  const shot = async (name: string) => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    await page.waitForTimeout(350);
    await page.screenshot({ path: join(shots, `${name}-${scheme}.png`) });
  };
  return { root, base, post, page, projects, a, b, c, d, atlas, sidebar, row, menu, labels, shot, state };
}

const tabsOf = (pane: Locator) => pane.getByRole("tablist", { name: /세션 탭/ }).getByRole("tab");

for (const scheme of schemes)
  test(`사이드바 세션 행과 탭의 메뉴는 오른쪽 클릭, … 버튼, 메뉴 키에서 같은 항목을 보여 준다${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page, scheme);
  const { a, b, c, row, menu, labels } = s;

  // Open one session so the split has something to sit beside.
  await row(b).getByRole("button").filter({ hasText: "오류 응답 정리" }).click();
  await expect(page.getByRole("group", { name: "세션 패널" })).toBeVisible();

  // Right-click and the row's "…" button list the same items.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await expect(menu()).toBeVisible();
  const viaContext = await labels();
  expect(viaContext).toEqual(expect.arrayContaining(["열기", PANE_TERMS.openBeside, "상단 고정", "이름 변경", "세션 분기", "세션 ID 복사", "보관함으로 이동", "세션 영구 삭제"]));
  await expect(menu().getByRole("menuitem", { name: /협업/ })).toBeVisible();
  await s.shot("sidebar-session-menu");
  await page.keyboard.press("Escape");
  await expect(menu()).toHaveCount(0);
  await row(a).hover();
  await row(a).getByRole("button", { name: /라우트 검토 메뉴/ }).click();
  expect(await labels()).toEqual(viaContext);
  await page.keyboard.press("Escape");

  // PANE_TERMS.openBeside creates the split with that session on the right.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await menu().getByRole("menuitem", { name: /옆 분할에서 열기/ }).click();
  const left = page.getByRole("group", { name: "왼쪽 세션 패널" });
  const right = page.getByRole("group", { name: "오른쪽 세션 패널" });
  await expect(right.locator(`[data-session-key="${a}"]`)).toBeVisible();
  await expect(left.locator(`[data-session-key="${b}"]`)).toBeVisible();

  // Already open: the entry becomes a move to the other pane.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await expect(menu().getByRole("menuitem", { name: PANE_TERMS.moveToOtherPane })).toBeVisible();
  await expect(menu().getByRole("menuitem", { name: /옆 분할에서 열기/ })).toHaveCount(0);
  await page.keyboard.press("Escape");

  // A submenu: collaboration, with the review gated on provider capability.
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await menu().getByRole("menuitem", { name: /협업/ }).hover();
  await expect(page.getByRole("menuitem", { name: /같은 질문 비교/ })).toBeVisible();
  await s.shot("sidebar-session-submenu");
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
  expect((await labels()).slice(0, 4)).toEqual(["탭 닫기", "다른 탭 닫기", "오른쪽 탭 닫기", PANE_TERMS.closePaneTabs]);
  await expect(menu().getByRole("menuitem", { name: /오른쪽 탭 닫기/ })).toHaveAttribute("aria-disabled", "true");
  await s.shot("tab-menu");
  await page.keyboard.press("Escape");

  // The "⋯" of the line below has the same entries; those of the tab are behind one.
  await openSessionMenu(right);
  expect(await labels()).toEqual(expect.arrayContaining(["탭", "이름 변경", "사이드바에서 보기"]));
  await subMenu(right, "탭").click();
  await expect(menuEntry(right, "탭 닫기")).toBeVisible();
  await s.shot("tab-dropdown-menu");
  await page.keyboard.press("Escape");
  await expect(menu()).toHaveCount(0);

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
  await menu().getByRole("menuitem", { name: PANE_TERMS.closePaneTabs, exact: true }).click();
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

for (const scheme of schemes)
  test(`파일·Git·터미널·프로젝트 메뉴${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page, scheme);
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
  await s.shot("file-menu");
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
  await expect(panel.getByRole("tab", { name: "변경", exact: true })).toHaveAttribute("aria-selected", "true");
  await expect(panel.getByText("+export const a = 2;")).toBeVisible();

  // Git change row.
  const change = panel.getByRole("button", { name: "notes.txt", exact: true });
  await change.click({ button: "right" });
  expect(await labels()).toEqual(expect.arrayContaining(["Diff 보기", "파일 열기", "스테이징", "대화에 인용", "상대 경로 복사", "절대 경로 복사", "변경 되돌리기"]));
  await s.shot("git-menu");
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
  expect(await labels()).toEqual(["닫기", "다른 터미널 닫기", "다시 시작", "출력을 대화에 인용", "새 터미널", PANE_TERMS.dockBottom]);
  await expect(menu().getByRole("menuitem", { name: "다시 시작" })).toHaveAttribute("aria-disabled", "true");
  await s.shot("terminal-menu");
  await menu().getByRole("menuitem", { name: "다른 터미널 닫기" }).click();
  // Closing the others asks first, and names how many shells go.
  const confirm = page.getByRole("dialog");
  await expect(confirm).toContainText("터미널 2에서 실행 중인 명령(서버, 빌드 등)이 끝납니다");
  await s.shot("terminal-close-others-confirm");
  await confirm.getByRole("button", { name: "취소" }).click();
  await expect(closers).toHaveCount(2);
  await tab.click({ button: "right" });
  await menu().getByRole("menuitem", { name: "다른 터미널 닫기" }).click();
  await confirm.getByRole("button", { name: "1개 닫기" }).click();
  await expect(closers).toHaveCount(1);
  await panel.locator("[data-terminal-id]").first().click({ button: "right" });
  await menu().getByRole("menuitem", { name: "닫기", exact: true }).click();
  // The last shell is still running: closing it asks first.
  await expect(confirm).toContainText("터미널 1에서 실행 중인 명령(서버, 빌드 등)이 끝납니다.");
  await confirm.getByRole("button", { name: "터미널 닫기", exact: true }).click();
  await expect(closers).toHaveCount(0);

  // Project row: files of a project other than the focused session's.
  const sidebar = s.sidebar;
  await sidebar.getByRole("button", { name: /^Mobile Client/ }).first().click({ button: "right" });
  expect(await labels()).toEqual([
    "새 세션", "터미널 열기", "파일 보기", "Git 변경 보기", "Worktree 목록", "즐겨찾기", "모든 프로젝트 접기", "경로 복사", "프로젝트 설정", "등록 해제",
  ]);
  await s.shot("project-menu");
  await menu().getByRole("menuitem", { name: "파일 보기" }).click();
  await expect(panel.getByRole("tab", { name: "파일", exact: true })).toHaveAttribute("aria-selected", "true");
  await expect(panel.getByText("Mobile Client", { exact: true }).first()).toBeVisible();
});

for (const scheme of schemes)
  test(`대시보드 카드와 응답 필요 행의 메뉴${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(120000);
  const s = await setup(page, scheme);
  const { menu, labels } = s;
  const card = page.getByTitle(`${clickShortcutLabel()}: ${PANE_TERMS.openBeside}`).filter({ hasText: "오류 응답 정리" }).first();
  await expect(card).toBeVisible();
  // It is the menu of the row in the sidebar, and also leads there.
  await s.row(s.b).click({ button: "right", position: { x: 60, y: 10 } });
  const inList = await labels();
  await page.keyboard.press("Escape");
  await expect(menu()).toHaveCount(0);
  await card.click({ button: "right" });
  const onCard = await labels();
  expect(onCard.filter((label) => label !== "사이드바에서 보기")).toEqual(inList);
  expect(onCard).toContain("사이드바에서 보기");
  await s.shot("dashboard-card-menu");
  await menu().getByRole("menuitem", { name: "상단 고정" }).click();
  await card.click({ button: "right" });
  await expect(menu().getByRole("menuitem", { name: "고정 해제" })).toBeVisible();
  await menu().getByRole("menuitem", { name: "열기", exact: true }).click();
  await expect(page.getByRole("group", { name: "세션 패널" })).toBeVisible();
});

// createNativeChild is shared with the pane spec; the sub-agent menus need a
// real Native child, created through the Native API of the private instance.
for (const scheme of schemes)
  test(`서브에이전트 행과 칩의 메뉴${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page, scheme);
  const { a, root, row, menu, labels } = s;
  const kid = await createNativeChild(root, a, "라우트 테스트 작성");
  await expect.poll(async () => (await s.state()).sessions.find((x) => x.key === kid)?.parentNative, { timeout: 30000 }).toBe(a.split("~")[1]);
  await page.reload();
  await row(a).getByRole("button", { name: "서브에이전트 1개 펼치기" }).click();
  await expect(row(kid)).toBeVisible();
  await row(kid).click({ button: "right", position: { x: 60, y: 8 } });
  expect(await labels()).toEqual(["열기", PANE_TERMS.openBeside, "부모 세션으로 이동", "이름 변경", "세션 분기", "협업", CONVERSATION_TERMS.group, SESSION_CONTROL_TERMS.compact, "사용량", "세션 ID 복사", "세션 영구 삭제"]);
  await s.shot("sidebar-subagent-menu");
  // The sub-agent's group exports the sub-agent's own conversation.
  await menu().getByRole("menuitem", { name: CONVERSATION_TERMS.group }).hover();
  const [kidFile] = await Promise.all([page.waitForEvent("download"), page.getByRole("menuitem", { name: CONVERSATION_TERMS.saveMarkdown }).click()]);
  const kidMarkdown = readFileSync((await kidFile.path())!, "utf8");
  expect(kidMarkdown.startsWith("# 라우트 테스트 작성\n")).toBe(true);
  expect(kidMarkdown).toContain("- 상위 세션: 라우트 검토");
  await row(kid).click({ button: "right", position: { x: 60, y: 8 } });
  await menu().getByRole("menuitem", { name: "열기", exact: true }).click();
  const chip = page.getByRole("tab", { name: /라우트 테스트 작성/ });
  await expect(chip).toHaveAttribute("aria-selected", "true");
  await chip.click({ button: "right" });
  expect(await labels()).toEqual(["열기", "이름 변경", CONVERSATION_TERMS.group, "세션 ID 복사"]);
  await s.shot("chip-menu");
  await page.keyboard.press("Escape");
  await page.getByRole("tab", { name: /메인/ }).click({ button: "right" });
  expect(await labels()).toEqual(["메인 대화 열기", CONVERSATION_TERMS.group, "세션 ID 복사"]);
});

// Conversations: a transcript turn has the same menu on right-click as on its
// "…"; the sidebar, tab and dashboard menus copy or save a whole conversation,
// also of a session that is not open.
for (const scheme of schemes)
  test(`대화 턴과 세션 메뉴의 대화 복사·내보내기${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  const s = await setup(page, scheme);
  const { a, base, row, menu, labels } = s;
  const sent = await page.request.post(`${base}/api/sessions/${encodeURIComponent(a)}/prompt`, { headers: { Origin: base }, data: { text: "README를 정리해 줘" } });
  expect(sent.ok()).toBeTruthy();
  // The fixture model answers; wait until the Daemon's export has the finished answer.
  const exported = async () => {
    const res = await page.request.get(`${base}/api/sessions/${encodeURIComponent(a)}/export?format=json`);
    if (!res.ok()) return "";
    const doc = (await res.json()) as { messages: { role: string; text: string; finish?: string }[] };
    const last = doc.messages[doc.messages.length - 1];
    return last?.role === "assistant" && last.finish ? last.text : "";
  };
  await expect.poll(exported, { timeout: 60000 }).toContain("데모 작업을 시작했습니다");
  await expect.poll(async () => (await s.state()).sessions.find((x) => x.key === a)?.status, { timeout: 30000 }).not.toMatch(/running|busy|retry/);

  // Not open in any pane: the sidebar's group saves the Daemon's export.
  await expect(page.locator(`[data-session-key="${a}"]`)).toHaveCount(0);
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  await menu().getByRole("menuitem", { name: CONVERSATION_TERMS.group }).hover();
  await expect(page.getByRole("menuitem", { name: CONVERSATION_TERMS.copyWhole })).toBeVisible();
  await s.shot("conversation-sidebar-submenu");
  const [fromSidebar] = await Promise.all([page.waitForEvent("download"), page.getByRole("menuitem", { name: CONVERSATION_TERMS.saveMarkdown }).click()]);
  const sidebarFile = readFileSync((await fromSidebar.path())!, "utf8");
  expect(sidebarFile.startsWith("# 라우트 검토\n")).toBe(true);
  expect(sidebarFile).toContain("README를 정리해 줘");

  // Open it: the menu of the line below the tabs saves the same file (apart from the export time).
  await row(a).getByRole("button").filter({ hasText: "라우트 검토" }).click();
  const pane = page.locator(`[data-session-key="${a}"]`);
  const answer = pane.locator("article").last();
  await expect(answer).toContainText("데모 작업을 시작했습니다");
  const [fromTitle] = await Promise.all([page.waitForEvent("download"), sessionMenu(pane, CONVERSATION_TERMS.group, CONVERSATION_TERMS.saveMarkdown)]);
  const withoutTime = (text: string) => text.replace(/^- 내보낸 시각: .*$/m, "");
  expect(withoutTime(readFileSync((await fromTitle.path())!, "utf8"))).toBe(withoutTime(sidebarFile));

  // The two saves of the same session leave one toast, not a pile; it is closed for the frames below.
  const toasts = page.getByRole("button", { name: "알림 닫기" });
  await expect(toasts).toHaveCount(1);
  for (const close of await toasts.all()) await close.click().catch(() => {});

  // A turn: right-click lists what its "…" lists, and 복사 puts Markdown on the clipboard.
  // The turn that owns the menu is marked.
  await answer.locator(":scope > div").first().click({ button: "right", position: { x: 140, y: 8 } });
  await expect(menu()).toBeVisible();
  await expect(answer).toHaveAttribute("data-state", "open");
  const viaContext = await labels();
  expect(viaContext).toEqual([
    CONVERSATION_TERMS.copyMarkdown,
    CONVERSATION_TERMS.copyText,
    CONVERSATION_TERMS.copyWithQuestion,
    CONVERSATION_TERMS.copyFromHere,
    `${CONVERSATION_TERMS.selectMode}…`,
    CONVERSATION_TERMS.retry,
  ]);
  await expect(menu().getByRole("menuitemcheckbox", { name: CONVERSATION_TERMS.performance })).toBeVisible();
  await s.shot("conversation-turn-context-menu");
  await page.evaluate(() => navigator.clipboard.writeText(""));
  await menu().getByRole("menuitem", { name: CONVERSATION_TERMS.copyMarkdown }).click();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain("데모 작업을 시작했습니다");
  await answer.getByRole("button", { name: "응답 메뉴" }).click();
  expect(await labels()).toEqual(viaContext);
  await page.keyboard.press("Escape");

  // Selected text inside the turn keeps the browser's menu (its own Copy and Search).
  const prose = answer.locator(".prose-ez").first();
  await prose.evaluate((el) => {
    const range = document.createRange();
    range.selectNodeContents(el);
    window.getSelection()!.removeAllRanges();
    window.getSelection()!.addRange(range);
  });
  await prose.click({ button: "right", position: { x: 20, y: 8 } });
  await expect(menu()).toHaveCount(0);
  await page.evaluate(() => window.getSelection()!.removeAllRanges());
  // Shift + right-click on the turn keeps it as well.
  await answer.click({ button: "right", modifiers: ["Shift"], position: { x: 140, y: 8 } });
  await expect(menu()).toHaveCount(0);

  // The tab's menu has the same group. While an export runs, it is disabled with the reason.
  const slowExport = (url: URL) => url.pathname.endsWith("/export") && url.searchParams.get("format") === "markdown";
  await page.route(slowExport, async (route) => {
    await new Promise((r) => setTimeout(r, 4000));
    await route.continue();
  });
  const tab = page.getByRole("tab", { name: /라우트 검토/ });
  for (const close of await toasts.all()) await close.click();
  await tab.click({ button: "right" });
  await menu().getByRole("menuitem", { name: CONVERSATION_TERMS.group }).hover();
  await s.shot("conversation-tab-submenu");
  await page.getByRole("menuitem", { name: CONVERSATION_TERMS.copyWhole }).click();
  await expect(page.getByText("대화 전체를 불러오는 중…").first()).toBeVisible();
  await row(a).click({ button: "right", position: { x: 60, y: 10 } });
  const group = menu().getByRole("menuitem", { name: new RegExp(CONVERSATION_TERMS.group) });
  await expect(group).toHaveAttribute("data-disabled", "");
  await expect(group).toContainText(CONVERSATION_TERMS.busy);
  await s.shot("conversation-disabled-reason");
  await page.keyboard.press("Escape");
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText()), { timeout: 20000 }).toContain("# 라우트 검토");
  await page.unroute(slowExport);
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

// Keyboard origin. Firefox reports the menu key / Shift+F10 as a contextmenu
// event with button 2 and the shift flag, which looks like Shift+right-click.
// Only Chromium is installed here, so that browser's event shape is replayed.
test("메뉴 키는 브라우저가 달라도 우리 메뉴를, Shift+오른쪽 클릭은 브라우저 메뉴를 연다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(120000);
  const s = await setup(page);
  const { a, row, menu } = s;
  const target = row(a).getByRole("button").filter({ hasText: "라우트 검토" });
  const fireContextMenu = (init: MouseEventInit) =>
    target.evaluate((el, i) => el.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, ...i })), init);

  // Firefox: Shift+F10 arrives as button 2 with shift held, right after the key.
  await target.focus();
  await page.evaluate(() => document.dispatchEvent(new KeyboardEvent("keydown", { key: "F10", shiftKey: true, bubbles: true, cancelable: true })));
  await fireContextMenu({ button: 2, shiftKey: true });
  await expect(menu()).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(menu()).toHaveCount(0);

  // The same event without a menu key just before it is Shift + right-click: native menu, none of ours.
  await page.waitForTimeout(600);
  await fireContextMenu({ button: 2, shiftKey: true });
  await expect(menu()).toHaveCount(0);

  // The ContextMenu key itself.
  await target.focus();
  await page.keyboard.press("ContextMenu");
  await expect(menu()).toBeVisible();
  await page.keyboard.press("Escape");
});

// Keyboard-opened menus on the other list targets, with the focus ring visible.
for (const scheme of schemes)
  test(`Shift+F10은 세션 행, 파일 행, Git 변경 행에서 같은 메뉴를 연다${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page, scheme);
  const { a, row, menu } = s;
  const sessionButton = row(a).getByRole("button").filter({ hasText: "라우트 검토" });
  await sessionButton.focus();
  await page.keyboard.press("Shift+F10");
  await expect(menu().getByRole("menuitem", { name: "세션 영구 삭제" })).toBeVisible();
  await s.shot("keyboard-session-menu");
  await page.keyboard.press("Escape");
  await expect(sessionButton).toBeFocused();

  await sessionButton.click();
  const panel = page.locator("#right-sidebar");
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  await panel.getByRole("tab", { name: "파일", exact: true }).click();
  const fileButton = panel.locator('[data-tree-path="README.md"] button').first();
  await fileButton.focus();
  await page.keyboard.press("Shift+F10");
  await expect(menu().getByRole("menuitem", { name: "상대 경로 복사" })).toBeVisible();
  await s.shot("keyboard-file-menu");
  await page.keyboard.press("Escape");

  await panel.getByRole("tab", { name: "변경", exact: true }).click();
  const changeButton = panel.getByRole("button", { name: "notes.txt", exact: true });
  await changeButton.focus();
  await page.keyboard.press("Shift+F10");
  await expect(menu().getByRole("menuitem", { name: "변경 되돌리기" })).toBeVisible();
  await s.shot("keyboard-git-menu");
  await page.keyboard.press("Escape");
});

test.describe("touch", () => {
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 390, height: 844 } });

  const cdpTouch = async (page: Page) => {
    const cdp = await page.context().newCDPSession(page);
    const point = async (loc: Locator) => {
      await loc.scrollIntoViewIfNeeded();
      const box = (await loc.boundingBox())!;
      return { x: Math.round(box.x + Math.min(box.width / 2, 60)), y: Math.round(box.y + box.height / 2) };
    };
    return {
      point,
      press: (p: { x: number; y: number }) => cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [p] }),
      move: (p: { x: number; y: number }) => cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [p] }),
      release: () => cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] }),
    };
  };
  const openSessionsTab = (page: Page) =>
    page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션" }).click();

  for (const scheme of schemes)
  test(`터치 기기에서는 메뉴 행이 크고, 하위 메뉴가 그 자리에서 펼쳐지고, 끝 항목까지 스크롤된다${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
    test.setTimeout(180000);
    const s = await setup(page, scheme, { width: 390, height: 844 });
    expect(await page.evaluate(() => matchMedia("(pointer: coarse)").matches)).toBe(true);
    await openSessionsTab(page);
    await s.row(s.a).getByRole("button", { name: /라우트 검토 메뉴/ }).tap();
    await expect(s.menu()).toBeVisible();

    // Rows are touch-sized (the fine-pointer density is about 29px).
    const open = s.menu().getByRole("menuitem", { name: "열기", exact: true });
    expect((await open.boundingBox())!.height).toBeGreaterThanOrEqual(34);
    // As opened, before anything is scrolled: the menu is inside the screen and its title is whole.
    const box = (await s.menu().boundingBox())!;
    expect(box.y).toBeGreaterThanOrEqual(0);
    expect(box.y + box.height).toBeLessThanOrEqual(844);
    expect(box.x + box.width).toBeLessThanOrEqual(390);
    const title = s.menu().getByText("라우트 검토", { exact: true }).first();
    await expect(title).toBeInViewport({ ratio: 1 });
    await s.shot("mobile-touch-session-menu");
    // The collaboration entries unfold below their name: no submenu to cover its parent.
    const compare = s.menu().getByRole("menuitem", { name: /같은 질문 비교/ });
    await expect(compare).toHaveCount(0);
    const collab = s.menu().getByRole("menuitem", { name: /^협업/ });
    await collab.tap();
    await expect(compare).toBeVisible();
    expect((await compare.boundingBox())!.y).toBeGreaterThan((await collab.boundingBox())!.y);
    await collab.tap();
    await expect(compare).toHaveCount(0);
    // The destructive entry is reachable by scrolling the menu.
    const del = s.menu().getByRole("menuitem", { name: "세션 영구 삭제" });
    await del.scrollIntoViewIfNeeded();
    await expect(del).toBeInViewport();
    await page.keyboard.press("Escape");

    // The project menu is the tallest: the last entry is reachable too.
    const projectMore = s.sidebar.getByRole("button", { name: "Atlas API 메뉴" }).first();
    await projectMore.tap();
    const unregister = s.menu().getByRole("menuitem", { name: /등록 해제/ });
    await s.shot("mobile-touch-project-menu");
    await unregister.scrollIntoViewIfNeeded();
    await expect(unregister).toBeInViewport();
    await page.keyboard.press("Escape");
  });

  test("길게 누르면 메뉴가 열리고 세션은 열리지 않으며, 스크롤이나 입력창에서는 열리지 않는다", async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
    test.setTimeout(180000);
    const s = await setup(page, "dark", { width: 390, height: 844 });
    const touch = await cdpTouch(page);
    await openSessionsTab(page);
    const rowButton = s.row(s.a).getByRole("button").filter({ hasText: "라우트 검토" });

    // A finger that moves is a scroll, not a long-press.
    const p = await touch.point(rowButton);
    await touch.press(p);
    await touch.move({ x: p.x, y: p.y - 60 });
    await page.waitForTimeout(900);
    await touch.release();
    await expect(s.menu()).toHaveCount(0);

    // A long-press opens the menu and does not open the session.
    const q = await touch.point(rowButton);
    await touch.press(q);
    await page.waitForTimeout(900);
    await touch.release();
    await expect(s.menu().getByRole("menuitem", { name: "세션 영구 삭제" })).toBeVisible();
    await expect(page.locator(`[data-session-key="${s.a}"]`)).toHaveCount(0);
    await s.shot("mobile-touch-longpress-menu");
    await page.keyboard.press("Escape");
    await expect(s.menu()).toHaveCount(0);

    // Open the session; a long-press on its name above the conversation opens the tab's menu.
    await rowButton.tap();
    await expect(page.locator(`[data-session-key="${s.a}"]`)).toBeVisible();
    await openSessionsTab(page);
    await s.row(s.b).getByRole("button").filter({ hasText: "오류 응답 정리" }).tap();
    const t = await touch.point(page.locator(`[data-tab-key="${s.b}"] [data-open-session]`));
    await touch.press(t);
    await page.waitForTimeout(900);
    await touch.release();
    await expect(s.menu().getByRole("menuitem", { name: "탭 닫기", exact: true })).toBeVisible();
    await page.keyboard.press("Escape");

    // A long-press in the composer keeps the browser's own handling.
    const composer = page.locator("textarea").first();
    await composer.fill("붙여넣을 위치");
    const c = await touch.point(composer);
    await touch.press(c);
    await page.waitForTimeout(900);
    await touch.release();
    await expect(s.menu()).toHaveCount(0);
  });

  test.describe("tablet", () => {
    test.use({ viewport: { width: 820, height: 1180 } });
    test("터치 태블릿에서는 사이드바 행의 … 버튼이 늘 보인다", async ({ page }) => {
      test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
      test.setTimeout(120000);
      const s = await setup(page, "dark", { width: 820, height: 1180 });
      const more = s.row(s.a).getByRole("button", { name: /라우트 검토 메뉴/ });
      await expect(more).toBeVisible();
      expect(await more.evaluate((el) => getComputedStyle(el).opacity)).toBe("1");
      await more.tap();
      await expect(s.menu()).toBeVisible();
      await s.shot("tablet-touch-session-menu");
    });
  });
});

// "이 폴더에서 터미널 열기" starts a NEW shell in the folder through the Daemon;
// no path is ever typed. A hostile directory name is only data.
test("이 폴더에서 터미널 열기는 새 터미널을 그 폴더에서 시작한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const s = await setup(page);
  const { a, row, menu, atlas } = s;
  const hostile = "a b;$(id) 'q'";
  mkdirSync(join(atlas, "src", hostile));
  writeFileSync(join(atlas, "src", hostile, "x.txt"), "x\n");
  await row(a).getByRole("button").filter({ hasText: "라우트 검토" }).click();
  const panel = page.locator("#right-sidebar");
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  await panel.getByRole("tab", { name: "파일", exact: true }).click();
  await panel.getByRole("button", { name: "src", exact: true }).click();

  // The terminal a request opened is the active tab that was not there before it.
  // Until it is active, the previous terminal is still the one on screen: a list
  // reload can show the new tab a moment before the creation's answer selects it.
  const tabIds = () => panel.locator("[data-terminal-id]").evaluateAll((tabs) => tabs.map((tab) => tab.getAttribute("data-terminal-id")!));
  const opened = (before: string[]) =>
    expect(panel.locator(`[data-terminal-id][data-active="true"]${before.map((id) => `:not([data-terminal-id="${id}"])`).join("")}`)).toHaveCount(1);
  const where = async (expected: string) => {
    const terminal = panel.locator(".xterm:visible");
    await expect(terminal).toBeVisible();
    await terminal.click();
    await page.keyboard.type('echo "[$(basename "$PWD")][$(basename "$(dirname "$PWD")")]"');
    await page.keyboard.press("Enter");
    await expect(panel.locator(".xterm:visible .xterm-rows")).toContainText(expected, { timeout: 15000 });
  };

  // A folder row: the shell starts in that folder.
  const first = await tabIds();
  await panel.locator(`[data-tree-path="${`src/${hostile}`}"]`).click({ button: "right", position: { x: 40, y: 8 } });
  await menu().getByRole("menuitem", { name: "이 폴더에서 터미널 열기" }).click();
  await expect(panel.getByRole("tab", { name: "터미널", exact: true })).toHaveAttribute("aria-selected", "true");
  await opened(first);
  await where(`[${hostile}][src]`);
  await expectTerminalGridMatchesFont(panel);
  // The tab names the folder.
  await expect(panel.locator("[data-terminal-id]").first()).toContainText(hostile);
  await s.shot("terminal-in-folder");

  // A file row: its parent folder, in yet another new terminal.
  await panel.getByRole("tab", { name: "파일", exact: true }).click();
  // The panel reloads its list as it is shown again. That answer is taken before
  // the Daemon creates the terminal and delivered only after the creation's own
  // reload: a late, older list must not take the new terminal away.
  const second = await tabIds();
  const list = "**/api/workspaces/*/terminals";
  let staleTaken!: () => void;
  const taken = new Promise<void>((done) => (staleTaken = done));
  let releaseStale!: () => void;
  const released = new Promise<void>((done) => (releaseStale = done));
  let held = false;
  await page.route(list, async (route) => {
    if (route.request().method() === "POST") {
      await taken;
      return route.continue();
    }
    if (held) return route.continue();
    held = true;
    const response = await route.fetch();
    staleTaken();
    await released;
    await route.fulfill({ response });
  });
  await panel.locator('[data-tree-path="src/app.ts"]').click({ button: "right", position: { x: 40, y: 8 } });
  await menu().getByRole("menuitem", { name: "이 폴더에서 터미널 열기" }).click();
  await opened(second);
  const staleDelivered = page.waitForEvent("requestfinished", (request) => request.method() === "GET" && request.url().endsWith("/terminals"));
  releaseStale();
  await staleDelivered;
  await page.unroute(list);
  await expect(panel.locator("[data-terminal-id]")).toHaveCount(2);
  await opened(second);
  await where("[src][Atlas API]");
});

// The Daemon caps live terminals (4 per workspace, 16 in all); a test that opens
// many closes them so the shared instance keeps room for the next one.
async function closeTerminals(page: Page, base: string, workspace: string) {
  const headers = { Origin: base };
  const list = await page.request.get(`${base}/api/workspaces/${encodeURIComponent(workspace)}/terminals`, { headers });
  if (!list.ok()) return;
  const { epoch, items } = (await list.json()) as { epoch: string; items: { id: string }[] };
  for (const item of items) {
    await page.request.delete(`${base}/api/workspaces/${encodeURIComponent(workspace)}/terminals/${item.id}?epoch=${encodeURIComponent(epoch)}`, { headers });
  }
}

// xterm sizes every glyph slot from a measurement taken when it opens. Measured
// before the bundled font arrived, it left each letter in a slot wider than the
// font's own advance ("j i h o o n"). The rendered rows must carry no
// letter-spacing, and ASCII text must advance by the font's width per cell and
// Korean (double-width) by twice that, within a pixel.
async function expectTerminalGridMatchesFont(scope: Locator) {
  const terminal = scope.locator(".xterm:visible");
  const rows = terminal.locator(".xterm-rows");
  await expect(rows).toBeVisible();
  // Neither marker occurs in the echoed command, even if it wraps. Only
  // ASCII goes through keyboard.type, so the host IME cannot affect it.
  const ascii = "EZGRID1234";
  const hangul = "한글너비";
  const octal = Array.from(Buffer.from(hangul), (byte) => `\\${byte.toString(8).padStart(3, "0")}`).join("");
  await terminal.click();
  await scope.page().keyboard.type(`printf '\\nEZ%s1234\\n${octal}\\n' GRID`);
  await scope.page().keyboard.press("Enter");
  await expect(rows).toContainText(ascii, { timeout: 15000 });
  await expect(rows).toContainText(hangul, { timeout: 15000 });
  const m = await rows.evaluate((el, { ascii, hangul }) => {
    const style = getComputedStyle(el);
    const probe = document.createElement("span");
    probe.style.cssText = `position:absolute;visibility:hidden;white-space:pre;font:${style.fontSize} ${style.fontFamily}`;
    probe.textContent = "W".repeat(40);
    document.body.appendChild(probe);
    const advance = probe.getBoundingClientRect().width / 40;
    probe.remove();
    // Fonts can split a row into separate glyph spans. Measure the two
    // exact output lines across all their cells, never a shell prompt.
    function widths(line: string) {
      return Array.from(el.children).flatMap((row) => {
        if (row.textContent?.trimEnd() !== line) return [];
        const spans = Array.from(row.querySelectorAll(":scope > span")).filter((s) => s.textContent?.trim());
        if (!spans.length) return [];
        const left = spans[0].getBoundingClientRect().left;
        const right = spans[spans.length - 1].getBoundingClientRect().right;
        return [(right - left) / Array.from(line).length];
      });
    }
    return { letterSpacing: style.letterSpacing, advance, pitch: widths(ascii), wide: widths(hangul) };
  }, { ascii, hangul });
  await test.info().attach("terminal-grid", { body: JSON.stringify(m), contentType: "application/json" });
  expect(["normal", "0px"]).toContain(m.letterSpacing);
  expect(m.advance).toBeGreaterThan(0);
  expect(m.pitch.length).toBeGreaterThan(0);
  expect(m.wide.length).toBeGreaterThan(0);
  for (const p of m.pitch) expect(Math.abs(p - m.advance)).toBeLessThanOrEqual(1);
  // Double-width cells span two columns of the same grid.
  for (const w of m.wide) expect(Math.abs(w - 2 * m.advance)).toBeLessThanOrEqual(2);
}

function controlModel(action: "hold" | "release") {
  execFileSync("python3", ["-c", `from instance import daemon_request; assert daemon_request("/ipc/test-model/${action}", method="POST")[0] < 300`], {
    cwd: resolve("../scripts"),
  });
}

// "+ 새 터미널" is not part of the scrolling strip: with many tabs and long folder
// names it stays whole at the end, in the right sidebar and in the bottom dock.
for (const scheme of schemes)
  test(`터미널 탭이 많고 폴더 이름이 길어도 새 터미널 버튼은 온전히 보인다${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
    test.setTimeout(180000);
    const s = await setup(page, scheme);
    const { a, row, atlas } = s;
    const longName = "아주-긴-폴더-이름-".repeat(6) + "끝";
    mkdirSync(join(atlas, "src", longName));
    const workspace = s.projects[0].workspaces[0].id;
    try {
      // The Daemon allows four terminals per workspace.
      for (const cwd of ["", `src/${longName}`, "src", `src/${longName}`]) {
        await s.post(`/api/workspaces/${encodeURIComponent(workspace)}/terminals`, { cols: 80, rows: 24, ...(cwd ? { cwd } : {}) });
      }
      await row(a).getByRole("button").filter({ hasText: "라우트 검토" }).click();
      const panel = page.locator("#right-sidebar");
      if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
      await panel.getByRole("tab", { name: "터미널", exact: true }).click();
      await expect(panel.locator("[data-terminal-id]")).toHaveCount(4);
      const create = panel.getByRole("button", { name: "새 터미널", exact: true });
      await expect(create).toBeInViewport({ ratio: 1 });
      await expect(create).toHaveText(/새 터미널/);
      // The long folder is cut in the tab and whole in its tooltip.
      const longTab = panel.locator(`[data-terminal-id][title*="${longName}"]`).first();
      await expect(longTab).toBeVisible();
      expect((await longTab.boundingBox())!.width).toBeLessThan(220);
      // Check both single- and double-width cells in the selected terminal.
      await longTab.locator("button").first().click();
      await expectTerminalGridMatchesFont(panel);
      // More tabs than fit: the strip shows a fade where it goes on...
      await expect(panel.locator("[data-terminal-id]").first().locator("xpath=ancestor::*[contains(@class,'ez-tab-scroller')][1]")).toHaveAttribute("data-fade-end", "true");
      await s.shot("terminal-strip-sidebar");
      // ...and a terminal opened last is scrolled into view, whatever the width.
      await panel.getByRole("button", { name: "터미널 1 닫기" }).click();
      // A running shell asks before it is closed.
      await page.getByRole("dialog").getByRole("button", { name: "터미널 닫기", exact: true }).click();
      await expect(panel.locator("[data-terminal-id]")).toHaveCount(3);
      // The Daemon counts the closing shell until it is gone: try again until the new one opens.
      await expect(async () => {
        if ((await panel.locator("[data-terminal-id]").count()) < 4) await panel.getByRole("button", { name: "새 터미널", exact: true }).click();
        await expect(panel.locator("[data-terminal-id]")).toHaveCount(4, { timeout: 3000 });
      }).toPass({ timeout: 30000 });
      await expect(panel.locator('[data-terminal-id][data-active="true"]')).toBeInViewport({ ratio: 0.9 });
      // A refused attempt above leaves a toast; the dock shot waits until it is gone.
      await expect(page.getByText("터미널 생성 실패")).toHaveCount(0, { timeout: 15000 });
      await panel.getByRole("button", { name: dockTerm(false) }).click();
      const dock = page.locator("[data-terminal-id]").first().locator("xpath=ancestor::*[contains(@class,'@container/term')][1]");
      await expect(dock.locator("[data-terminal-id]")).toHaveCount(4);
      await expect(dock.getByRole("button", { name: "새 터미널", exact: true })).toBeInViewport({ ratio: 1 });
      await expectTerminalGridMatchesFont(dock);
      await s.shot("terminal-strip-dock");
    } finally {
      await closeTerminals(page, s.base, workspace);
    }
  });

// Evidence the first review asked for: what holds a 등록 해제 back, a menu of an
// untitled session, and a very long header.
for (const scheme of schemes)
  test(`등록 해제가 막힌 이유, 제목 없는 세션과 긴 제목의 메뉴 머리글${scheme === "light" ? " (밝은 테마)" : ""}`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
    test.setTimeout(180000);
    const s = await setup(page, scheme);
    const { a, row, menu, sidebar } = s;
    const longTitle = "아주 긴 제목의 세션입니다 ".repeat(5).trim(); // the Daemon caps a title at 240 bytes
    const longKey = (await s.post("/api/sessions", {
      project: s.projects[1].id,
      workspace: s.projects[1].workspaces[0].id,
      provider: (await s.state()).providers[0].id,
      model: "demo/demo",
      agent: "build",
      title: longTitle,
    })).key;
    await page.reload();
    await expect(row(longKey)).toBeVisible();
    await expect.poll(async () => (await s.state()).sessions.find((x) => x.key === longKey)?.attention.known, { timeout: 30000 }).toBe(true);
    await row(longKey).click({ button: "right", position: { x: 60, y: 8 } });
    const header = menu().locator("[role=presentation], [role=group], div").filter({ hasText: longTitle.slice(0, 20) }).first();
    await expect(header).toBeVisible();
    await s.shot("menu-long-header");
    await page.keyboard.press("Escape");

    // A session the Daemon has not titled yet: the Daemon names it "새 세션", and the menu always has a name.
    const untitledKey = (await s.post("/api/sessions", {
      project: s.projects[1].id,
      workspace: s.projects[1].workspaces[0].id,
      provider: (await s.state()).providers[0].id,
      model: "demo/demo",
      agent: "build",
    })).key;
    await page.reload();
    await expect.poll(async () => (await s.state()).sessions.find((x) => x.key === untitledKey)?.attention.known, { timeout: 30000 }).toBe(true);
    await row(untitledKey).click({ button: "right", position: { x: 60, y: 8 } });
    await expect(menu()).toHaveAttribute("aria-label", /.+/);
    await s.shot("menu-untitled-session");
    await page.keyboard.press("Escape");

    // While a session runs, 등록 해제 says so and frees itself when the run is over.
    const dialog = page.getByRole("dialog", { name: "프로젝트 등록 해제" });
    const takeOff = dialog.getByRole("button", { name: "등록 해제", exact: true });
    controlModel("hold");
    try {
      const sent = await page.request.post(s.base + `/api/sessions/${encodeURIComponent(a)}/prompt`, { headers: { Origin: s.base }, data: { text: "오래 걸리는 요청" } });
      expect(sent.ok()).toBeTruthy();
      await expect.poll(async () => (await s.state()).sessions.find((x) => x.key === a)?.status, { timeout: 30000 }).toBe("running");
      // The session's own entries say what they cannot do. The sidebar learns of the run from the event stream a moment
      // after the Daemon does.
      await expect(async () => {
        if (await menu().count()) await page.keyboard.press("Escape");
        await row(a).click({ button: "right", position: { x: 60, y: 8 } });
        await expect(menu().getByRole("menuitem", { name: "세션 분기" })).toContainText("분기할 수 없습니다", { timeout: 1500 });
      }).toPass({ timeout: 20000 });
      await page.keyboard.press("Escape");
      await sidebar.getByRole("button", { name: /Atlas API/ }).last().click({ button: "right" });
      await menu().getByRole("menuitem", { name: "등록 해제" }).click();
      await expect(dialog.getByRole("listitem").filter({ hasText: "라우트 검토" })).toContainText("실행 중", { timeout: 20000 });
      await expect(takeOff).toBeDisabled();
      await s.shot("project-unregister-blocked");
    } finally {
      controlModel("release");
      // The project can only be unregistered once its run has ended.
      await expect.poll(async () => (await s.state()).sessions.find((x) => x.key === a)?.status, { timeout: 30000 }).not.toBe("running");
    }
    await expect(takeOff).toBeEnabled({ timeout: 20000 });
    await dialog.getByRole("button", { name: "취소", exact: true }).click();
    await expect(dialog).toHaveCount(0);
  });

test("Git 패널이 다른 작업 경로를 보였다 돌아와도 진행 중인 Push와 커밋을 진행 중으로 보이고, 끝나면 상태를 다시 읽는다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(120000);
  const s = await setup(page);
  // The commit form shows once something is staged.
  const staged = await page.request.post(`${s.base}/api/workspaces/${encodeURIComponent(s.projects[0].workspaces[0].id)}/diff`, {
    headers: { Origin: s.base },
    data: { path: "notes.txt", action: "stage" },
  });
  expect(staged.ok()).toBeTruthy();
  // The push and the commit reach no remote and change nothing: the page
  // holds them until it is told to answer.
  const held: (() => Promise<void>)[] = [];
  await page.route(/\/git\/(remote|commit)$/, (route) => {
    held.push(() => route.fulfill({ status: 200, contentType: "application/json", body: "{}" }));
  });
  const panel = page.locator("#right-sidebar");
  const openGit = async (key: string, title: string) => {
    await s.row(key).getByRole("button").filter({ hasText: title }).click();
    if (!(await panel.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
    await panel.getByRole("tab", { name: "변경", exact: true }).click();
  };
  const push = panel.getByRole("button", { name: "원격으로 푸시", exact: true });
  const commit = panel.getByRole("button", { name: "커밋", exact: true });
  const message = panel.getByPlaceholder("커밋 메시지 입력…");

  await openGit(s.a, "라우트 검토");
  await push.click();
  await expect(push).toBeDisabled();
  await message.fill("보류 중인 커밋");
  await commit.click();
  await expect(commit).toBeDisabled();
  await expect.poll(() => held.length).toBe(2);

  // Another Project's workspace (a plain folder): its own panel, nothing running there.
  await openGit(s.c, "탐색 개선");
  await expect(push).toBeEnabled();

  // Back: both still run.
  await openGit(s.a, "라우트 검토");
  await expect(push).toBeDisabled();
  await expect(commit).toBeDisabled();
  await expect(message).toHaveValue("보류 중인 커밋");

  const reads = page.waitForRequest((r) => r.method() === "GET" && /\/api\/workspaces\/[^/]+\/git$/.test(r.url()));
  for (const answer of held.splice(0)) await answer();
  await reads;
  await expect(push).toBeEnabled();
  await expect(message).toHaveValue("");
  await expect(page.getByText("푸시했습니다", { exact: true })).toBeVisible();
  await expect(page.getByText("커밋했습니다", { exact: true })).toBeVisible();
  await page.unroute(/\/git\/(remote|commit)$/);
});
