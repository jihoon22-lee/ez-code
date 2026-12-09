import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync, mkdtempSync } from "node:fs";
import { join, resolve } from "node:path";
import { openPrivateBrowser } from "./private-browser";

const shots = process.env.EZ_EXTENSIONS_SCREENSHOTS;
const fixture = resolve("../scripts/mcp-fixture-server.py");

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(150);
    await page.screenshot({ path: join(shots, `${name}-${scheme}.png`) });
  }
  await page.emulateMedia({ colorScheme: "dark" });
}

async function openExtensions(page: Page, mobile: boolean): Promise<Locator> {
  if (mobile) {
    await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경" }).click();
    await page.getByRole("tab", { name: "확장", exact: true }).click();
  } else {
    const sidebar = page.locator("#right-sidebar");
    if (!(await sidebar.isVisible())) await page.getByRole("button", { name: "우측 컨텍스트 사이드바 전환" }).click();
    await sidebar.getByRole("tab", { name: "확장", exact: true }).click();
  }
  const panel = page.getByTestId("extensions-panel").filter({ visible: true });
  await expect(panel).toBeVisible();
  return panel;
}

test("확장 탭에서 MCP 서버와 스킬을 추가·확인·삭제하고 외부 Provider는 읽기 전용이다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_EXTENSIONS !== "1", "Run scripts/test-stack extensions");
  test.setTimeout(240000);
  await page.emulateMedia({ colorScheme: "dark" });
  const { root, base, headers, post } = await openPrivateBrowser(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const dir = mkdtempSync(join(root, "test-workspaces/extensions-ui-"));
  const project = await post("/api/projects", { directory: dir });
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  const managed = providers.find((p: { version: string; management?: string }) => p.version === "2.4.3" && p.management !== "external");
  // Start from a clean managed profile when the spec is re-run on one instance.
  await page.request.delete(`${base}/api/providers/${managed.id}/mcp/fixture`, { headers });
  await page.request.delete(`${base}/api/providers/${managed.id}/skills/release-notes`, { headers });
  const title = "확장 관리 " + project.id;
  await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: managed.id, model: "demo/demo", agent: "build", title });
  await page.getByText(title, { exact: true }).first().click();

  let panel = await openExtensions(page, false);
  await expect(panel.getByRole("combobox", { name: "Provider 선택" })).toHaveValue(managed.id);
  await expect(panel.getByText("이 Provider를 쓰는 모든 프로젝트")).toBeVisible();
  await expect(panel.getByRole("tab", { name: /플러그인/ })).not.toContainText("–");
  await shot(page, "desktop-overview-empty");

  // Add a local server with a connection test before saving.
  await panel.getByRole("button", { name: "서버 추가" }).click();
  const dialog = page.getByRole("dialog", { name: "MCP 서버 추가" });
  await dialog.getByRole("button", { name: "서버 추가" }).click();
  await expect(dialog.getByText("영문·숫자로 시작하고")).toBeVisible();
  await dialog.getByLabel("이름").fill("fixture");
  await dialog.getByLabel("실행 명령").fill(`python3 -I '${fixture}'`);
  await expect(dialog.getByLabel("실행할 인자").locator("code")).toHaveCount(3);
  await dialog.getByRole("button", { name: "추가", exact: true }).click();
  await dialog.getByLabel("1번째 이름").fill("FIXTURE_TOKEN");
  await dialog.getByLabel("1번째 값").fill("ui-secret-value");
  await dialog.getByRole("button", { name: "테스트" }).click();
  await expect(dialog.getByText("연결됨 · 도구 3개")).toBeVisible({ timeout: 20000 });
  await expect(dialog.getByText("fixture_environment")).toBeVisible();
  await shot(page, "desktop-add-dialog-tested");
  await dialog.getByRole("button", { name: "서버 추가" }).click();
  await expect(dialog).toBeHidden();

  const card = panel.getByTestId("mcp-fixture");
  await expect(card.getByText("연결됨")).toBeVisible({ timeout: 25000 });
  await card.getByRole("button", { name: /fixture/ }).first().click();
  await expect(card.getByText("FIXTURE_TOKEN")).toBeVisible();
  await expect(page.getByText("ui-secret-value")).toHaveCount(0);
  await card.getByRole("button", { name: "도구 불러오기" }).click();
  await expect(card.getByText("도구 3개")).toBeVisible({ timeout: 20000 });
  await card.getByRole("button", { name: "입력 1개" }).first().click();
  await expect(card.getByText("필수")).toBeVisible();
  await shot(page, "desktop-server-expanded-tools");

  // The switch writes the managed file and takes effect without a restart.
  await card.getByRole("switch", { name: "fixture 끄기" }).click();
  await expect(card.getByText("꺼짐")).toBeVisible({ timeout: 20000 });
  await card.getByRole("switch", { name: "fixture 켜기" }).click();
  await expect(card.getByText("연결됨")).toBeVisible({ timeout: 20000 });

  // Skills: add, view rendered Markdown, remove.
  await panel.getByRole("tab", { name: /스킬/ }).click();
  await panel.getByRole("button", { name: "스킬 추가" }).click();
  const skillDialog = page.getByRole("dialog", { name: "스킬 추가" });
  await skillDialog.getByLabel("이름").fill("release-notes");
  await skillDialog.getByLabel("설명").fill("릴리스 노트를 작성할 때 사용합니다.");
  await skillDialog.getByLabel("본문 (Markdown)").fill("# 릴리스 노트\n\n1. 변경 내역을 모읍니다.\n2. 사용자에게 보이는 변화만 씁니다.\n\n`git log` 결과를 참고하세요.");
  await shot(page, "desktop-skill-add");
  await skillDialog.getByRole("button", { name: "스킬 추가" }).click();
  await expect(skillDialog).toBeHidden();
  const skillRow = panel.getByRole("button", { name: /release-notes/ });
  await expect(skillRow).toBeVisible({ timeout: 20000 });
  await expect(skillRow).toContainText("ez-code 관리");
  await shot(page, "desktop-skills");
  await skillRow.click();
  const view = page.getByRole("dialog", { name: "release-notes" });
  await expect(view.getByRole("heading", { name: "릴리스 노트" })).toBeVisible();
  await shot(page, "desktop-skill-view");
  await view.getByRole("button", { name: "삭제" }).click();
  await page.getByRole("dialog", { name: /release-notes 스킬을 삭제할까요/ }).getByRole("button", { name: "삭제" }).click();
  await expect(skillRow).toHaveCount(0, { timeout: 20000 });
  const builtin = panel.getByRole("button", { name: /기본 제공/ }).first();
  await builtin.click();
  await expect(page.getByText("ez-code가 관리하지 않는 스킬이라 읽기 전용입니다.")).toBeVisible();
  await expect(page.getByRole("dialog").getByRole("button", { name: "삭제" })).toHaveCount(0);
  await page.keyboard.press("Escape");

  await panel.getByRole("tab", { name: /플러그인/ }).click();
  await shot(page, "desktop-plugins");

  // Mobile: the same panel inside the tools sheet.
  await page.setViewportSize({ width: 390, height: 844 });
  panel = await openExtensions(page, true);
  await panel.getByRole("tab", { name: /MCP 서버/ }).click();
  await expect(panel.getByTestId("mcp-fixture")).toBeVisible();
  await shot(page, "mobile-overview");
  await panel.getByTestId("mcp-fixture").getByRole("button", { name: /fixture/ }).first().click();
  await panel.getByTestId("mcp-fixture").getByRole("button", { name: "도구 불러오기" }).click();
  await expect(panel.getByTestId("mcp-fixture").getByText("도구 3개")).toBeVisible({ timeout: 20000 });
  await shot(page, "mobile-server-expanded-tools");
  await panel.getByRole("button", { name: "서버 추가" }).click();
  await expect(page.getByRole("dialog", { name: "MCP 서버 추가" })).toBeVisible();
  await page.getByRole("dialog").getByRole("radio", { name: /원격 URL/ }).click();
  await page.getByRole("dialog").getByLabel("서버 URL").fill("https://mcp.example.test/mcp");
  await shot(page, "mobile-add-dialog-remote");
  await page.keyboard.press("Escape");

  // Remove the server through the confirmation dialog.
  await panel.getByTestId("mcp-fixture").getByRole("button", { name: "삭제" }).click();
  await page.getByRole("dialog", { name: /fixture 서버를 삭제할까요/ }).getByRole("button", { name: "삭제" }).click();
  await expect(panel.getByTestId("mcp-fixture")).toHaveCount(0, { timeout: 20000 });

  // An externally managed provider is read-only (registered by scripts/extensions-test.py).
  if (providers.some((p: { id: string }) => p.id === "external-readonly")) {
    await panel.getByRole("combobox", { name: "Provider 선택" }).selectOption("external-readonly");
    await expect(panel.getByTestId("extensions-readonly")).toBeVisible();
    await expect(panel.getByRole("button", { name: "서버 추가" })).toHaveCount(0);
    await shot(page, "mobile-read-only");
    await page.setViewportSize({ width: 1440, height: 900 });
    panel = await openExtensions(page, false);
    await panel.getByRole("combobox", { name: "Provider 선택" }).selectOption("external-readonly");
    await expect(panel.getByTestId("extensions-readonly")).toBeVisible();
    await shot(page, "desktop-read-only");
  }
});
