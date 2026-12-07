import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";

test("v0.4.0 3-pane cockpit handles multi-project dual-V2 sessions, files, Git, and mobile views", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(150000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  if (root === join(homedir(), ".local/share/ez-code-dev") || access.Public !== 0) {
    throw new Error("A private loopback test instance is required");
  }
  const base = "http://localhost:" + access.Local;
  const headers = { Origin: base };
  const dir = mkdtempSync(join(root, "test-workspaces/shell-"));
  const screenshots = process.env.EZ_SHELL_SCREENSHOTS;

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(base);
  await page.locator("#pair-code").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();

  const projects: Project[] = [];
  const names = ["Atlas API", "Mobile Client", "Design System"];
  for (const name of names) {
    const directory = join(dir, name);
    mkdirSync(directory);
    if (!projects.length) {
      const git = (...args: string[]) =>
        execFileSync(
          "git",
          ["-C", directory, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", ...args],
          { env: { PATH: "/usr/bin:/bin", GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: "/dev/null" } },
        );
      git("init", "-q", "-b", "main", "--template=");
      writeFileSync(join(directory, "routes.ts"), 'export const routes = ["/projects"];\n');
      git("add", "routes.ts");
      git("commit", "-qm", "Initial routes");
      writeFileSync(join(directory, "routes.ts"), 'export const routes = ["/projects", "/sessions"];\n');
    }
    const response = await page.request.post(base + "/api/projects", { headers, data: { directory } });
    expect(response.ok()).toBeTruthy();
    projects.push(await response.json());
  }

  const snapshot = async (): Promise<StateSnapshot> => (await page.request.get(base + "/api/state")).json();
  const providers = (await snapshot()).providers.sort((a, b) =>
    a.version.localeCompare(b.version, undefined, { numeric: true }),
  );
  expect(providers).toHaveLength(2);

  if (screenshots) {
    mkdirSync(screenshots, { recursive: true });
    await page.screenshot({ path: join(screenshots, "desktop-overview.png") });
  }

  // Create two sessions across both OpenCode V2 providers
  const createSess = async (projectIdx: number, providerIdx: number, title: string) => {
    const res = await page.request.post(base + "/api/sessions", {
      headers,
      data: {
        project: projects[projectIdx].id,
        workspace: projects[projectIdx].workspaces[0].id,
        provider: providers[providerIdx].id,
        model: "demo/demo",
        agent: "build",
        title,
      },
    });
    expect(res.ok()).toBeTruthy();
    return (await res.json()) as { key: string };
  };

  const s1 = await createSess(0, 0, "세션 라우트 검토");
  const s2 = await createSess(1, 1, "모바일 탐색 개선");

  await page.getByText("세션 라우트 검토").first().click();
  await expect(page.locator(`[data-session-key="${s1.key}"]`)).toBeVisible();

  // Open Git diff in Right Sidebar (v0.6.0 starts collapsed on desktop until toggled)
  const rightPane = page.locator('[id="right-sidebar"]');
  if (!(await rightPane.isVisible())) {
    await page.getByRole("button", { name: "우측 컨텍스트 사이드바 전환" }).click();
  }
  await rightPane.getByRole("tab", { name: "Git", exact: true }).click();
  await expect(rightPane.getByText("routes.ts")).toBeVisible();

  if (screenshots) {
    await page.screenshot({ path: join(screenshots, "desktop-session-git.png") });
  }

  // Open second session and verify tab bar appears
  await page.getByText("모바일 탐색 개선").first().click();
  await expect(page.locator(`[data-session-key="${s2.key}"]`)).toBeVisible();

  // Verify mobile viewport slide-over drawer and tools sheet
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("button", { name: "세션 목록 열기" }).click();
  await expect(page.getByText("프로젝트 · 세션")).toBeVisible();
  if (screenshots) {
    await page.screenshot({ path: join(screenshots, "mobile-drawer.png") });
  }
  await page.getByRole("button", { name: "사이드바 닫기" }).click();
});
