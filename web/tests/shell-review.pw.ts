import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, Session, Snapshot } from "../src/state";
import { workspacePanel } from "./shell-controls";

test("다섯 프로젝트에서 실행 중인 두 Native 세션과 파일 패널을 오간다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(150000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  if (root === join(homedir(), ".local/share/ez-code-dev") || access.Public !== 0)
    throw new Error("A private loopback test instance is required");
  const base = "http://localhost:" + access.Local;
  const headers = { Origin: base };
  const dir = mkdtempSync(join(root, "test-workspaces/shell-"));
  const screenshots = process.env.EZ_SHELL_SCREENSHOTS;
  function barrier(action: "hold" | "release") {
    execFileSync("curl", ["-fsS", "-X", "POST", "--unix-socket", join(root, "daemon.sock"), "http://daemon/ipc/test-model/" + action]);
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  const projects: Project[] = [];
  const names = ["Atlas API", "Mobile Client", "Design System", "Data Pipeline", "Release Tools"];
  for (const name of names) {
    const directory = join(dir, name);
    mkdirSync(directory);
    if (!projects.length) {
      const git = (...args: string[]) => execFileSync("git", ["-C", directory, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", ...args], { env: { PATH: "/usr/bin:/bin", GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: "/dev/null" } });
      git("init", "-q", "--template=");
      const file = join(directory, "routes.ts");
      writeFileSync(file, 'export const routes = ["/projects"];\n');
      git("add", "routes.ts");
      git("commit", "-qm", "Initial routes");
      writeFileSync(file, 'export const routes = ["/projects", "/sessions"];\n');
    }
    const response = await page.request.post(base + "/api/projects", { headers, data: { directory } });
    expect(response.ok()).toBeTruthy();
    projects.push(await response.json());
  }
  const snapshot = async (): Promise<Snapshot> => (await page.request.get(base + "/api/state")).json();
  const providers = (await snapshot()).providers.sort((a,b)=>a.version.localeCompare(b.version, undefined, {numeric:true}));
  expect(providers).toHaveLength(2);
  const projectRow = page.getByRole("button", { name: names[0] + " 개요", exact: true });
  await projectRow.click({ button: "right" });
  await page.getByRole("menuitem", { name: "즐겨찾기 추가" }).click();
  await expect(projectRow.locator("[aria-label=즐겨찾기]")).toBeVisible();
  await projectRow.click({ button: "right" });
  await page.getByRole("menuitem", { name: "이름 변경" }).click();
  await expect(page.getByRole("textbox", { name: "프로젝트 이름" })).toBeFocused();
  await page.keyboard.press("Escape");
  const c = await page.request.post(base + "/api/sessions", { headers, data: { project: projects[2].id,
    workspace: projects[2].workspaces[0].id, provider: providers[1].id, model: "demo/demo", agent: "build", title: "색상 토큰 정리" } });
  expect(c.ok()).toBeTruthy();
  const keyC = (await c.json()).key;
  const row = (s: Session) => page.locator(".session-list button.session").filter({ hasText: s.title });
  const draft = page.getByRole("textbox", { name: "메시지", exact: true });
  async function start(index: number, provider: string, title: string, prompt: string) {
    await page.getByRole("button", { name: names[index] + " 새 세션", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "새 세션" });
    await dialog.getByLabel("Provider", { exact: true }).selectOption(provider);
    await dialog.getByLabel("세션 이름").fill(title);
    await dialog.getByRole("button", { name: "세션 만들기" }).click();
    await expect(page.getByRole("heading", { name: title, exact: true })).toBeVisible();
    await draft.fill(prompt);
    await draft.press("Enter");
    await expect(page.getByTestId("status-surface")).toHaveText("실행 중");
    const session = (await snapshot()).sessions.find((s) => s.title === title && s.project === projects[index].id)!;
    expect(session).toMatchObject({ provider, workspace: projects[index].workspaces[0].id });
    return session;
  }
  let sentTo = "";
  barrier("hold");
  try {
    const a = await start(0, providers[0].id, "세션 라우트 검토", "새 세션 라우트의 변경 내용을 확인해 주세요.");
    await draft.fill("라우트 테스트도 확인해 주세요.");
    sentTo = a.key;
    const b = await start(1, providers[1].id, "모바일 탐색 개선", "가로 화면에서 프로젝트 전환 동작을 점검해 주세요.");
    const other = (await snapshot()).sessions.find((s) => s.key === keyC)!;
    await row(other).click();
    for (const name of names) await expect(page.getByRole("button", { name: name + " 개요", exact: true })).toBeVisible();
    for (const s of [a,b]) await expect(row(s)).toContainText("실행 중");
    await row(a).click();
    await expect(draft).toHaveValue("라우트 테스트도 확인해 주세요.");
    await page.getByRole("button", { name: "작업 경로 도구", exact: true }).click();
    const panel = workspacePanel(page);
    await panel.getByRole("button", { name: "routes.ts", exact: true }).click();
    await expect(panel.locator(".cm-content")).toContainText("/sessions");
    await draft.fill("추가된 경로의 테스트도 확인해 주세요.");
    await row(b).click();
    await expect(panel.getByLabel("도구 작업 경로")).toHaveValue(b.workspace);
    await expect(panel.locator(".cm-content")).toHaveCount(0);
    await row(a).click();
    await expect(panel.locator(".cm-content")).toContainText("/sessions");
    await panel.getByRole("button", { name: "Git 변경", exact: true }).click();
    await panel.getByRole("button", { name: "routes.ts 스테이징 안 됨 diff" }).click();
    await expect(panel.locator(".cm-content")).toContainText('+export const routes');
    await panel.getByRole("button",{name:"변경 스테이징",exact:true}).click();
    await panel.getByRole("button",{name:"적용",exact:true}).click();
    await panel.getByRole("button",{name:"routes.ts 스테이징됨 diff"}).click();
    await expect(panel.locator(".cm-content")).toContainText("+export const routes");
    await panel.getByRole("button",{name:"스테이징 해제",exact:true}).click();
    await panel.getByRole("button",{name:"적용",exact:true}).click();
    await panel.getByRole("button",{name:"routes.ts 스테이징 안 됨 diff"}).click();
    await expect(panel.locator(".cm-content")).toContainText("+export const routes");
    const separator = page.getByRole("separator", { name: "작업 도구 너비 조절" });
    const before = (await panel.boundingBox())!.width;
    await separator.focus(); await separator.press("ArrowLeft");
    await expect.poll(async () => Math.abs((await panel.boundingBox())!.width - before)).toBeGreaterThan(1);
    await expect(draft).toHaveValue("추가된 경로의 테스트도 확인해 주세요.");
    if (screenshots) {
      mkdirSync(screenshots, { recursive: true });
      for (const [width, height] of [[1440,900],[1920,1080],[1280,720],[390,844],[844,390]]) {
        const narrow = width < 950;
        await page.setViewportSize({ width, height });
        const theme = width === 1920 || width === 390 ? "dark" : "light";
        await page.emulateMedia({ colorScheme: theme });
        const capture = (name: string) => page.screenshot({ path: join(screenshots, width + "x" + height + "-" + theme + "-" + name + ".png"), animations: "disabled" });
        if (!(await panel.isVisible())) await page.getByRole("button", { name: "작업 경로 도구", exact: true }).click();
        await expect(panel.locator(".cm-content")).toContainText("+export");
        await capture("diff");
        await panel.getByRole("button", { name: "닫기" }).click();
        await expect(draft).toBeVisible(); await capture("conversation");
        await page.getByRole("button", { name: "전체 프로젝트 개요" }).click();
        await expect(page.getByTestId("overview-surface")).not.toHaveText("연결 중");
        if (narrow) {
          const projectLabel = page.locator(".dashboard-project").filter({ hasText: names[0] }).locator("button small");
          expect(await projectLabel.evaluate((node) => node.getBoundingClientRect().height)).toBeLessThan(28);
        }
        await capture("overview");
        if (narrow) await page.getByRole("button", { name: "세션 목록 열기" }).click();
        await expect(row(a)).toBeVisible(); await capture("tree");
        await row(a).click();
      }
    }
  } finally { barrier("release"); }
  const session = (await snapshot()).sessions.find((s) => s.key === sentTo)!;
  await expect(page.getByRole("button", { name: "메시지 보내기" })).toBeEnabled({ timeout: 30000 });
  await page.setViewportSize({ width: 1440, height: 900 });
  const panel = workspacePanel(page);
  if (!(await panel.isVisible())) await page.getByRole("button", { name: "작업 경로 도구", exact: true }).click();
  const submitted: string[] = [];
  page.on("request", (req) => { if (req.method() === "POST" && req.url().endsWith("/prompt")) submitted.push(req.url()); });
  await draft.fill("한글 조합");
  await draft.dispatchEvent("keydown", { key: "Enter", isComposing: true });
  await draft.press("Shift+Enter");
  await expect(draft).toHaveValue("한글 조합\n");
  expect(submitted).toHaveLength(0);
  await draft.fill("확인할 변경 사항\n".repeat(40));
  expect(await draft.evaluate((node: HTMLTextAreaElement) => node.scrollHeight > node.clientHeight)).toBe(true);
  await draft.fill("새 라우트의 테스트를 확인해 주세요.");
  await draft.press("Enter");
  await expect.poll(() => submitted).toEqual([base + "/api/sessions/" + encodeURIComponent(sentTo) + "/prompt"]);
  await expect(panel.locator(".cm-content")).toContainText("+export");
  await panel.getByRole("button",{name:"파일",exact:true}).click();
  await panel.getByRole("button",{name:"파일 검색",exact:true}).click();
  await panel.getByLabel("작업 경로 검색어").fill("routes.ts");
  await panel.getByRole("button",{name:"검색",exact:true}).click();
  const finder=panel.locator(".workspace-finder");
  await finder.getByRole("button",{name:"routes.ts",exact:true}).click();
  await expect(panel.locator(".cm-content")).toContainText("export const routes");
  await panel.getByLabel("검색 대상").selectOption("text");
  await panel.getByLabel("작업 경로 검색어").fill("export const routes");
  await panel.getByRole("button",{name:"검색",exact:true}).click();
  await expect(finder.getByText("routes.ts · 1행",{exact:true})).toBeVisible();
  if(screenshots)await page.screenshot({path:join(screenshots,"workspace-search.png")});
  await row(session).click({ button: "right" });
  await page.getByRole("menuitem", { name: "세션 고정", exact: true }).click();
  await page.getByRole("button", { name: "고정 세션", exact: true }).click();
  await expect(page.locator(".recent button")).toContainText(session.title);
  await page.reload();
  await row(session).click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "고정 해제", exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
});
