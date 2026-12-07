import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";

test("두 OpenCode V2 세션의 대화 전송, 큐 및 우측 도구 컨텍스트를 검증한다", async ({ page }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  test.setTimeout(120000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const { Local, Public } = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  if (root === join(homedir(), ".local/share/ez-code-dev") || Public !== 0) {
    throw Error("Private instance required");
  }
  const base = "http://localhost:" + Local;
  const headers = { Origin: base };
  const shots = process.env.EZ_EXPERIENCE_SHOTS;

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(base);
  await page.locator("#pair-code").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();

  const dir = mkdtempSync(join(root, "test-workspaces/conversation-"));
  const registered = await page.request.post(base + "/api/projects", { headers, data: { directory: dir } });
  expect(registered.ok()).toBeTruthy();
  const project: Project = await registered.json();
  const state: StateSnapshot = await (await page.request.get(base + "/api/state")).json();

  for (const p of state.providers) {
    const title = "대화 검토 " + p.version;
    const created = await page.request.post(base + "/api/sessions", {
      headers,
      data: {
        project: project.id,
        workspace: project.workspaces[0].id,
        provider: p.id,
        agent: "build",
        model: "demo/demo",
        title,
      },
    });
    expect(created.ok()).toBeTruthy();
    const { key } = (await created.json()) as { key: string };

    await page.getByText(title).first().click();
    const pane = page.locator(`[data-session-key="${key}"]`);
    await expect(pane).toBeVisible();

    const composer = pane.locator('textarea[placeholder*="메시지"]');
    const controlModel = (action: "hold" | "release") => execFileSync("python3", ["-c",
      `from instance import daemon_request; assert daemon_request("/ipc/test-model/${action}", method="POST")[0] < 300`],
      { cwd: resolve("../scripts") });
    controlModel("hold");
    try {
      await composer.fill("첫 번째 작업");
      await pane.getByRole("button", { name: "메시지 전송" }).click();
      await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeVisible();
      await composer.fill("대기열 후속 작업");
      await pane.getByRole("button", { name: "메시지 전송" }).click();
      await expect(pane.getByText("대기 중인 후속 요청 (1)")).toBeVisible();
      const reconnected = page.waitForRequest(req => {
        const url = new URL(req.url());
        return url.pathname === "/api/events" && url.searchParams.getAll("session").includes(key);
      });
      execFileSync("python3", ["-c", "from instance import kill_gateway; kill_gateway()"], { cwd: resolve("../scripts") });
      execFileSync(resolve("../scripts/dev"), ["start"]);
      await reconnected;
    } finally {
      controlModel("release");
    }
    const route = base + "/api/sessions/" + encodeURIComponent(key) + "/messages";
    await expect.poll(async () => {
      const { messages } = await (await page.request.get(route)).json();
      return messages.map((m: { role: string; text: string }) => m.role === "user" ? m.text : m.role);
    }, { timeout: 25000 }).toEqual(["첫 번째 작업", "assistant", "대기열 후속 작업", "assistant"]);
    await expect(pane.getByRole("button", { name: "대기열 항목 삭제" })).toHaveCount(0);
  }

  if (shots) {
    mkdirSync(shots, { recursive: true });
    await page.screenshot({ path: join(shots, "desktop-experience.png") });
  }
});
