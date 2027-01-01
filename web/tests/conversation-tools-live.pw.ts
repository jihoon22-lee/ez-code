import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { openPrivateBrowser } from "./private-browser";

/**
 * What the page reported about its event stream: a frame it could not read
 * (it then reads the whole state again) or a listener that failed. Every
 * frame of a real Daemon is readable, so a run ends with none.
 */
function streamComplaints(page: Page): string[] {
  const seen: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" && message.text().includes("event stream")) seen.push(message.text());
  });
  return seen;
}

test("두 OpenCode V2 세션의 대화 전송, 큐 및 우측 도구 컨텍스트를 검증한다", async ({ page }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  test.setTimeout(120000);
  const complaints = streamComplaints(page);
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
  const registered = await page.request.post(base + "/api/projects", { headers, data: { directory: dir, trust: true } });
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
      await pane.getByRole("button", { name: "메시지 보내기" }).click();
      await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeVisible();
      await composer.fill("대기열 후속 작업");
      await pane.getByRole("button", { name: "메시지 보내기" }).click();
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
  expect(complaints).toEqual([]);
});

// While the event stream is down, changes in the workspace are not reported.
// Once it is back, everything that shows the workspace's Git status reads it
// again by itself: the Git tool and the conversation's change bar.
test("스트림이 끊긴 동안 바뀐 Git 상태가 재연결 뒤 Git 도구와 변경 표시줄에 보인다", async ({ page }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  test.setTimeout(120000);
  const complaints = streamComplaints(page);
  const { base, root } = await openPrivateBrowser(page);
  const headers = { Origin: base };
  await page.setViewportSize({ width: 1440, height: 900 });

  const dir = mkdtempSync(join(root, "test-workspaces/git-reconnect-"));
  execFileSync("git", ["init", "--quiet", dir]);
  writeFileSync(join(dir, "before.txt"), "before\n");
  const registered = await page.request.post(base + "/api/projects", { headers, data: { directory: dir, trust: true } });
  expect(registered.ok()).toBeTruthy();
  const project: Project = await registered.json();
  const state: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
  const title = "재연결 뒤 Git 상태";
  const created = await page.request.post(base + "/api/sessions", {
    headers,
    data: { project: project.id, workspace: project.workspaces[0].id, provider: state.providers[0].id, agent: "build", model: "demo/demo", title },
  });
  expect(created.ok()).toBeTruthy();
  const { key } = (await created.json()) as { key: string };
  await page.reload();
  await page.getByText(title).first().click();
  const pane = page.locator(`[data-session-key="${key}"]`);
  await expect(pane).toBeVisible();

  const tools = page.locator('[id="right-sidebar"]');
  if (!(await tools.isVisible())) await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  await tools.getByRole("tab", { name: "변경", exact: true }).click();
  await expect(tools.getByText("before.txt", { exact: true }).first()).toBeVisible({ timeout: 30_000 });
  await expect(pane.locator("[data-change-chip]")).toHaveText("변경 1");

  const reconnected = page.waitForRequest((req) => {
    const url = new URL(req.url());
    return url.pathname === "/api/events" && url.searchParams.getAll("session").includes(key);
  });
  execFileSync("python3", ["-c", "from instance import kill_gateway; kill_gateway()"], { cwd: resolve("../scripts") });
  // Nothing can tell the browser about this file: the stream is gone.
  writeFileSync(join(dir, "while-away.txt"), "written while the stream was down\n");
  // Long enough for the Daemon's own notice of the change to have gone out to nobody.
  await page.waitForTimeout(1500);
  execFileSync(resolve("../scripts/dev"), ["start"]);
  await reconnected;

  // No refresh button is pressed.
  await expect(tools.getByText("while-away.txt", { exact: true }).first()).toBeVisible({ timeout: 30_000 });
  await expect(pane.locator("[data-change-chip]")).toHaveText("변경 2", { timeout: 30_000 });
  expect(complaints).toEqual([]);
});

// A plain prompt is sent only while the page shows the session idle. When the
// Daemon answers that the session runs, the page was behind, and the text
// goes where it would have gone had the page known: to the queue. The
// refusal is put in the Daemon's place here (its own tests cover when it is
// sent, and that the Gateway passes the header on); everything after it is
// the real Daemon.
test("실행 중이라 거절된 일반 프롬프트는 대기열로 가서 한 번만 실행된다", async ({ page }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  test.setTimeout(120000);
  const { base, root } = await openPrivateBrowser(page);
  const headers = { Origin: base };
  await page.setViewportSize({ width: 1440, height: 900 });

  const dir = mkdtempSync(join(root, "test-workspaces/refused-"));
  const registered = await page.request.post(base + "/api/projects", { headers, data: { directory: dir, trust: true } });
  expect(registered.ok()).toBeTruthy();
  const project: Project = await registered.json();
  const state: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
  const sessionFor = async (title: string) => {
    const created = await page.request.post(base + "/api/sessions", {
      headers,
      data: { project: project.id, workspace: project.workspaces[0].id, provider: state.providers[0].id, agent: "build", model: "demo/demo", title },
    });
    expect(created.ok()).toBeTruthy();
    return ((await created.json()) as { key: string }).key;
  };
  const userTexts = async (key: string) => {
    const { messages } = await (await page.request.get(base + "/api/sessions/" + encodeURIComponent(key) + "/messages")).json();
    return messages.map((m: { role: string; text: string }) => (m.role === "user" ? m.text : m.role));
  };
  /**
   * Answers the session's next plain prompt as the Daemon does for a running
   * session; `code` is the Ez-Error header. `before` runs while the request
   * is out.
   */
  const refuseNextPrompt = async (key: string, code: string | null, before?: () => Promise<void>) => {
    const sentence = "세션이 실행 중입니다. 대기열에 넣거나 ‘지금 전달’로 보내세요.";
    let refused = 0;
    await page.route("**/api/sessions/" + encodeURIComponent(key) + "/prompt", async (route) => {
      if (refused++ > 0) return route.continue();
      await before?.();
      await route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", headers: code ? { "Ez-Error": code } : {}, body: sentence + "\n" });
    });
    return () => refused;
  };

  // With the code: queued by itself, run once.
  const named = await sessionFor("거절 뒤 대기열");
  await page.reload();
  await page.getByText("거절 뒤 대기열").first().click();
  let pane = page.locator(`[data-session-key="${named}"]`);
  let composer = pane.locator('textarea[placeholder*="메시지"]');
  const refusals = await refuseNextPrompt(named, "session-running");
  await composer.fill("거절된 뒤 대기열로 갈 요청");
  await pane.getByRole("button", { name: "메시지 보내기" }).click();
  await expect(page.getByText("대기열에 추가했습니다")).toBeVisible();
  await expect(page.getByText("세션이 실행 중이어서 끝난 뒤에 보냅니다.")).toBeVisible();
  await expect(composer).toHaveValue("");
  await expect.poll(() => userTexts(named), { timeout: 25000 }).toEqual(["거절된 뒤 대기열로 갈 요청", "assistant"]);
  expect(refusals()).toBe(1);
  // The refused bubble is not left behind as a failed message beside the delivered one.
  await expect(pane.getByText("거절된 뒤 대기열로 갈 요청", { exact: true })).toHaveCount(1);
  await expect(pane.locator('[data-pending="failed"]')).toHaveCount(0);

  // The same sentence from a Daemon that names nothing: shown, and the text stays with the user.
  const unnamed = await sessionFor("코드 없는 거절");
  await page.reload();
  await page.getByText("코드 없는 거절").first().click();
  pane = page.locator(`[data-session-key="${unnamed}"]`);
  composer = pane.locator('textarea[placeholder*="메시지"]');
  await refuseNextPrompt(unnamed, null);
  await composer.fill("입력창에 남을 요청");
  await pane.getByRole("button", { name: "메시지 보내기" }).click();
  await expect(page.getByText("전송 실패", { exact: true })).toBeVisible();
  await expect(page.getByText("세션이 실행 중입니다. 대기열에 넣거나 ‘지금 전달’로 보내세요.", { exact: true }).first()).toBeVisible();
  await expect(page.getByText("대기열에 추가했습니다")).toHaveCount(0);
  await expect(composer).toHaveValue("입력창에 남을 요청");
  expect(await userTexts(unnamed)).toEqual([]);

  // With the code, but the user went on typing while the request was out:
  // what is in the composer is not what was refused, so it stays there.
  const typing = await sessionFor("거절 중에 쓴 글");
  await page.reload();
  await page.getByText("거절 중에 쓴 글").first().click();
  pane = page.locator(`[data-session-key="${typing}"]`);
  composer = pane.locator('textarea[placeholder*="메시지"]');
  const typed = composer;
  await refuseNextPrompt(typing, "session-running", async () => {
    await expect(typed).toHaveValue("");
    await typed.fill("그 사이에 새로 쓴 글");
  });
  await composer.fill("거절될 요청");
  await pane.getByRole("button", { name: "메시지 보내기" }).click();
  await expect(page.getByText("세션이 실행 중입니다. 대기열에 넣거나 ‘지금 전달’로 보내세요.", { exact: true }).first()).toBeVisible();
  await expect(composer).toHaveValue("그 사이에 새로 쓴 글");
  await expect(page.getByText("대기열에 추가했습니다")).toHaveCount(0);
  expect(await userTexts(typing)).toEqual([]);
});
