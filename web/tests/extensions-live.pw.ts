import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync, mkdtempSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { openTool } from "./session-page";

const shots = process.env.EZ_EXTENSIONS_SCREENSHOTS;
const fixture = resolve("../scripts/mcp-fixture-server.py");

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  // Toasts from earlier steps of the spec would cover the state being shown.
  const close = page.getByRole("button", { name: "알림 닫기" });
  // A DOM click fires no pointerdown, so an open dialog does not treat it as an outside click.
  while ((await close.count()) > 0) await close.first().evaluate((el) => (el as HTMLElement).click());
  await expect(close).toHaveCount(0);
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
    await openTool(page.getByRole("dialog", { name: "작업 경로 도구" }), "확장");
  } else {
    const sidebar = page.locator("#right-sidebar");
    if (!(await sidebar.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
    await openTool(sidebar, "확장");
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
  // With the answer about its own OpenCode config: the externally managed
  // Provider below reads project config and is asked about this workspace.
  const project = await post("/api/projects", { directory: dir, trust: true });
  const { providers } = await (await page.request.get(base + "/api/state")).json();
  const managed = providers.find((p: { version: string; management?: string }) => p.version === "2.4.3" && p.management !== "external");
  const providerUrl = `${base}/api/providers/${encodeURIComponent(managed.id)}`;
  // Changes wait for Native to connect a server or rediscover skills.
  // A modal temporarily hides the list from role selectors, so also verify
  // the write before checking that the row was added or removed.
  async function save(dialog: Locator, label: string, path: string, method: "PUT" | "DELETE" = "PUT") {
    const [response] = await Promise.all([
      page.waitForResponse((r) => r.request().method() === method && r.url() === providerUrl + path, { timeout: 20000 }),
      dialog.getByRole("button", { name: label }).click(),
    ]);
    expect(response.ok()).toBe(true);
    await expect(dialog).toBeHidden();
  }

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
  await save(dialog, "서버 추가", "/mcp/fixture");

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

  const managedFile = join(root, "profiles", managed.id, "config/opencode/opencode.json");
  const storedServer = (name: string) => JSON.parse(readFileSync(managedFile, "utf8")).mcp.servers[name];

  // Editing keeps a stored environment value when its field is left empty.
  await card.getByRole("button", { name: "편집" }).click();
  const editDialog = page.getByRole("dialog", { name: "fixture 편집" });
  await expect(editDialog.getByLabel("1번째 값")).toHaveAttribute("placeholder", "저장된 값 유지");
  // Changing the command asks for the stored value again, like a new URL host.
  await editDialog.getByLabel("실행 명령").fill(`python3 -I '${fixture}' --edited`);
  await editDialog.getByRole("button", { name: "변경 저장" }).click();
  await expect(editDialog.getByText("실행 명령이 바뀌어 저장된 값을 다시 입력하세요.")).toBeVisible();
  expect(storedServer("fixture").command).not.toContain("--edited");
  await editDialog.getByLabel("실행 명령").fill(`python3 -I '${fixture}'`);
  await editDialog.getByRole("button", { name: "추가", exact: true }).click();
  await editDialog.getByLabel("2번째 이름").fill("FIXTURE_MODE");
  await editDialog.getByLabel("2번째 값").fill("edited");
  await save(editDialog, "변경 저장", "/mcp/fixture");
  expect(storedServer("fixture").environment).toEqual({ FIXTURE_TOKEN: "ui-secret-value", FIXTURE_MODE: "edited" });
  // The card was remounted for the new definition: the old tool list is gone.
  await expect(card.getByText("연결됨")).toBeVisible({ timeout: 25000 });
  await card.getByRole("button", { name: /fixture/ }).first().click();
  await expect(card.getByRole("button", { name: "도구 불러오기" })).toBeVisible();
  await expect(card.getByText("도구 3개")).toHaveCount(0);

  // A remote server whose URL carries a key: the edit form shows it masked and
  // saving keeps the stored key; the connection test and tool list fail cleanly.
  const keyedUrl = "http://127.0.0.1:9/mcp?api_key=ui-url-secret&region=eu";
  await page.request.delete(`${base}/api/providers/${managed.id}/mcp/keyed`, { headers });
  const created = await page.request.put(`${base}/api/providers/${managed.id}/mcp/keyed`, { headers, data: { type: "remote", url: keyedUrl, headers: { Authorization: "Bearer ui-header-secret" }, create: true } });
  expect(created.ok()).toBe(true);
  await panel.getByRole("button", { name: "확장 목록 새로고침" }).click();
  const keyed = panel.getByTestId("mcp-keyed");
  await expect(keyed).toBeVisible({ timeout: 20000 });
  await keyed.getByRole("button", { name: /keyed/ }).first().click();
  await keyed.getByRole("button", { name: "편집" }).click();
  const keyedDialog = page.getByRole("dialog", { name: "keyed 편집" });
  await expect(keyedDialog.getByLabel("서버 URL")).toHaveValue(/api_key=•••/);
  await expect(keyedDialog.getByText("•••는 저장된 값입니다")).toBeVisible();
  await expect(page.getByText("ui-url-secret")).toHaveCount(0);
  await keyedDialog.getByRole("button", { name: "테스트" }).click();
  const testFailure = keyedDialog.locator("section[aria-live] p.text-danger");
  await expect(testFailure).toBeVisible({ timeout: 20000 });
  await expect(testFailure).not.toContainText("ui-url-secret");
  await expect(testFailure).not.toContainText("ui-header-secret");
  await shot(page, "desktop-edit-remote-masked");
  // Moving the server elsewhere asks for the stored values again.
  await keyedDialog.getByLabel("서버 URL").fill("http://127.0.0.2:9/mcp?api_key=•••");
  await expect(keyedDialog.getByText(/서버 주소가 바뀌어/).first()).toBeVisible();
  await expect(keyedDialog.getByRole("button", { name: "변경 저장" })).toBeDisabled();
  await keyedDialog.getByLabel("서버 URL").fill("http://127.0.0.1:9/mcp?api_key=•••&region=eu");
  await save(keyedDialog, "변경 저장", "/mcp/keyed");
  expect(storedServer("keyed").url).toBe(keyedUrl);
  expect(storedServer("keyed").headers.Authorization).toBe("Bearer ui-header-secret");
  await keyed.getByRole("button", { name: "도구 불러오기" }).click();
  await expect(keyed.getByRole("alert")).toBeVisible({ timeout: 20000 });
  await expect(keyed.getByRole("alert")).not.toContainText("ui-url-secret");
  await shot(page, "desktop-tool-list-error");
  await page.request.delete(`${base}/api/providers/${managed.id}/mcp/keyed`, { headers });
  await panel.getByRole("button", { name: "확장 목록 새로고침" }).click();
  await expect(keyed).toHaveCount(0, { timeout: 20000 });

  // Deferred apply → confirmation with token → failed apply → restart. The
  // Daemon responses are stubbed; the live suite covers the real decisions.
  const deferred = "응답을 기다리는 세션이 있어 적용을 미뤘습니다.";
  await page.route(`${providerUrl}/mcp/fixture`, (route) =>
    route.request().method() === "PATCH" ? route.fulfill({ json: { apply: { state: "pending", message: deferred } } }) : route.fallback(),
  );
  const applyBodies: { confirmation?: string; epoch?: string }[] = [];
  await page.route(`${providerUrl}/extensions/apply`, (route) => {
    const body = route.request().postDataJSON();
    applyBodies.push(body);
    if (!body.confirmation) {
      return route.fulfill({
        status: 409,
        json: {
          message: "영향을 받는 세션을 확인하세요.",
          confirmation: "stub-token",
          affected: [{ project: project.id, title: "배포 스크립트 검토", key: "stub", reason: "승인 대기" }],
        },
      });
    }
    return route.fulfill({ json: { apply: { state: "failed", message: "OpenCode가 다시 불러오기에 실패했습니다." } } });
  });
  const restartBodies: { confirmation?: string }[] = [];
  await page.route(`${providerUrl}/restart`, (route) => {
    restartBodies.push(route.request().postDataJSON());
    return route.fulfill({ json: {} });
  });
  await card.getByRole("switch", { name: "fixture 끄기" }).click();
  const banner = panel.getByTestId("extensions-apply-pending");
  await expect(banner).toContainText(deferred);
  await shot(page, "desktop-apply-pending");
  await banner.getByRole("button", { name: "지금 적용" }).click();
  const confirm = page.getByRole("dialog", { name: "지금 적용할까요?" });
  await expect(confirm.getByText("배포 스크립트 검토")).toBeVisible();
  await expect(confirm.getByText("승인 대기")).toBeVisible();
  await shot(page, "desktop-apply-confirm");
  await confirm.getByRole("button", { name: "취소하고 적용" }).click();
  await expect(banner.getByRole("button", { name: /Provider 다시 시작/ })).toBeVisible();
  expect(applyBodies.map((b) => b.confirmation)).toEqual(["", "stub-token"]);
  await shot(page, "desktop-apply-failed");
  await banner.getByRole("button", { name: /Provider 다시 시작/ }).click();
  await expect(banner).toBeHidden();
  expect(restartBodies).toHaveLength(1);
  await page.unrouteAll();

  // Skills: add, view rendered Markdown, remove.
  await panel.getByRole("tab", { name: /스킬/ }).click();
  await panel.getByRole("button", { name: "스킬 추가" }).click();
  const skillDialog = page.getByRole("dialog", { name: "스킬 추가" });
  await skillDialog.getByLabel("이름").fill("release-notes");
  await skillDialog.getByLabel("설명").fill("릴리스 노트를 작성할 때 사용합니다.");
  await skillDialog.getByLabel("본문 (Markdown)").fill("# 릴리스 노트\n\n1. 변경 내역을 모읍니다.\n2. 사용자에게 보이는 변화만 씁니다.\n\n`git log` 결과를 참고하세요.");
  await shot(page, "desktop-skill-add");
  await save(skillDialog, "스킬 추가", "/skills/release-notes");
  const skillRow = panel.getByRole("button", { name: /release-notes/ });
  await expect(skillRow).toBeVisible({ timeout: 20000 });
  await expect(skillRow).toContainText("ez-code 관리");
  await shot(page, "desktop-skills");
  await skillRow.click();
  const view = page.getByRole("dialog", { name: "release-notes" });
  await expect(view.getByRole("heading", { name: "릴리스 노트" })).toBeVisible();
  await shot(page, "desktop-skill-view");
  await view.getByRole("button", { name: "삭제" }).click();
  await save(page.getByRole("dialog", { name: /release-notes 스킬을 삭제할까요/ }), "삭제", "/skills/release-notes", "DELETE");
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
  await page.route(`${providerUrl}/mcp/fixture`, (route) =>
    route.request().method() === "PATCH"
      ? route.fulfill({ json: { apply: { state: "failed", message: "OpenCode가 다시 불러오기에 실패했습니다." } } })
      : route.fallback(),
  );
  await page.route(`${providerUrl}/restart`, (route) => route.fulfill({ json: {} }));
  await panel.getByTestId("mcp-fixture").getByRole("switch", { name: "fixture 끄기" }).click();
  const mobileBanner = panel.getByTestId("extensions-apply-pending");
  await expect(mobileBanner.getByRole("button", { name: /Provider 다시 시작/ })).toBeVisible();
  await shot(page, "mobile-apply-failed");
  await mobileBanner.getByRole("button", { name: /Provider 다시 시작/ }).click();
  await expect(mobileBanner).toBeHidden();
  await page.unrouteAll();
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

  // An externally managed provider is read-only. scripts/extensions-test.py
  // registers and starts it with its own config file; it must be here.
  expect(providers.map((p: { id: string }) => p.id)).toContain("external-readonly");
  const readOnly = async (shotName: string) => {
    await panel.getByRole("combobox", { name: "Provider 선택" }).selectOption("external-readonly");
    await expect(panel.getByTestId("extensions-readonly")).toBeVisible();
    const mine = panel.getByTestId("mcp-mine");
    await expect(mine).toBeVisible({ timeout: 20000 });
    await expect(mine).toContainText("설정 파일");
    await expect(panel.getByRole("button", { name: "서버 추가" })).toHaveCount(0);
    await expect(mine.getByRole("switch")).toHaveCount(0);
    await mine.getByRole("button", { name: /mine/ }).first().click();
    await expect(mine.getByRole("button", { name: "편집" })).toHaveCount(0);
    await expect(mine.getByRole("button", { name: "삭제" })).toHaveCount(0);
    await shot(page, shotName);
    await panel.getByRole("tab", { name: /스킬/ }).click();
    await expect(panel.getByRole("button", { name: "스킬 추가" })).toHaveCount(0);
    await panel.getByRole("tab", { name: /MCP 서버/ }).click();
  };
  await readOnly("mobile-read-only");
  await page.setViewportSize({ width: 1440, height: 900 });
  panel = await openExtensions(page, false);
  await readOnly("desktop-read-only");
});
