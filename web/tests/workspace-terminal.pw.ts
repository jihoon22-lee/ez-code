import { workspacePanel } from "./shell-controls";
import { devices, expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  existsSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (
  !instance ||
  realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")
)
  throw new Error("Run terminal smoke in an isolated instance");
const root = realpathSync(instance);
const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
if (access.Public)
  throw new Error("Terminal tests require a local-only instance");
const base = "http://localhost:" + access.Local;
const control = resolve("../scripts/dev");
const headers = { Origin: base };
const dialogName = "작업 경로 도구";

function git(path: string, ...args: string[]) {
  return execFileSync("/usr/bin/git", ["-C", path, ...args], {
    env: {
      PATH: "/usr/bin:/bin",
      HOME: root,
      GIT_CONFIG_NOSYSTEM: "1",
      GIT_CONFIG_GLOBAL: "/dev/null",
      LANG: "C.UTF-8",
    },
  });
}

async function enterTools(page: Page, project: Project) {
  const tools = workspacePanel(page);
  await page
    .getByRole("button", { name: "전체 프로젝트 개요", exact: true })
    .click();
  await page
    .getByRole("button", { name: project.name + " 프로젝트 열기", exact: true })
    .click();
  await page
    .getByRole("button", { name: "작업 경로 도구", exact: true })
    .click();
  await tools.getByRole("button", { name: "터미널", exact: true }).click();
  return tools;
}

async function send(page: Page, command: string) {
  const tools = workspacePanel(page);
  await tools.getByLabel("터미널 명령", { exact: true }).fill(command);
  await tools.getByRole("button", { name: "보내기", exact: true }).click();
}

function output(page: Page) {
  return page
    .getByRole("region", { name: "터미널 출력", exact: true })
    .locator(".xterm-rows");
}

const octal = (text: string) =>
  [...text]
    .map((char) => "\\" + char.charCodeAt(0).toString(8).padStart(3, "0"))
    .join("");

test("두 작업 경로의 PTY를 분리하고 재연결 뒤 출력을 복원하며 실패한 입력을 다시 보내지 않는다", async ({
  page,
  browser,
}) => {
  test.setTimeout(100_000);
  const fixture = mkdtempSync(join(root, "test-workspaces", "terminal-"));
  const main = mkdtempSync(join(fixture, "main-"));
  const linked = join(fixture, "linked");
  git(main, "init", "-b", "fixture-main");
  git(main, "config", "user.email", "fixture@example.invalid");
  git(main, "config", "user.name", "Fixture");
  writeFileSync(join(main, "terminal-fixture.txt"), "terminal fixture\n");
  git(main, "add", "terminal-fixture.txt");
  git(main, "commit", "-m", "fixture");
  git(main, "worktree", "add", "-b", "fixture-linked", linked);
  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(execFileSync(control, ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기", exact: true }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();

  async function register(directory: string) {
    const response = await page.request.post(base + "/api/projects", {
      headers,
      data: { directory },
    });
    expect(response.status()).toBe(200);
    return (await response.json()) as Project;
  }
  const first = await register(main);
  const project = await register(linked);
  expect(project.id).toBe(first.id);
  const leftID = project.workspaces.find((work) => work.directory === main)!.id;
  const rightID = project.workspaces.find(
    (work) => work.directory === linked,
  )!.id;
  const tools = await enterTools(page, project);
  const workspace = tools.getByLabel("도구 작업 경로");
  const terminal = tools.getByLabel("터미널 선택", { exact: true });
  await workspace.selectOption(leftID);
  await tools.getByRole("button", { name: "터미널", exact: true }).click();
  await tools.getByRole("button", { name: "새 터미널", exact: true }).click();
  await expect(tools.getByLabel("터미널 명령")).toBeEnabled();
  const leftTerminal = await terminal.inputValue();
  const leftMarker = "LEFT-TERMINAL-OUTPUT";
  await send(page, "pwd; printf '" + octal(leftMarker) + "\\n'");
  await expect(output(page)).toContainText(leftMarker);
  await expect(output(page)).toContainText(main);

  await workspace.selectOption(rightID);
  await tools.getByRole("button", { name: "터미널", exact: true }).click();
  await tools.getByRole("button", { name: "새 터미널", exact: true }).click();
  await expect(tools.getByLabel("터미널 명령")).toBeEnabled();
  const rightTerminal = await terminal.inputValue();
  expect(rightTerminal).not.toBe(leftTerminal);
  const rightMarker = "RIGHT-TERMINAL-OUTPUT";
  await send(page, "pwd; printf '" + octal(rightMarker) + "\\n'");
  await expect(output(page)).toContainText(rightMarker);
  await expect(output(page)).toContainText(linked);
  await expect(output(page)).not.toContainText(leftMarker);

  const rightInput =
    "/api/workspaces/" +
    encodeURIComponent(rightID) +
    "/terminals/" +
    encodeURIComponent(rightTerminal) +
    "/input";
  let calls = 0;
  page.on("request", (request) => {
    if (new URL(request.url()).pathname === rightInput) calls++;
  });
  await page.route(
    base + rightInput,
    async (route) => {
      const applied = await route.fetch();
      expect(applied.status()).toBe(204);
      await route.abort("connectionreset");
    },
    { times: 1 },
  );
  const once = "INPUT-DELIVERED-ONCE";
  await send(page, "printf '" + octal(once) + "\\n'");
  await expect(tools.getByRole("alert")).toContainText(
    "입력 전달 여부를 확인할 수 없습니다.",
  );
  await expect(tools.getByLabel("터미널 명령")).toHaveValue("");
  await expect(
    tools.getByRole("button", { name: "보내기", exact: true }),
  ).toBeDisabled();
  await expect(output(page)).toContainText(once);
  await tools.getByRole("button", { name: "입력 다시 활성화" }).click();
  expect(calls).toBe(1);

  const outage = "OUTPUT-DURING-GATEWAY-OUTAGE";
  const scheduled = page.waitForResponse((response) =>
    new URL(response.url()).pathname === rightInput && response.status() === 204,
  );
  await send(
    page,
    "(sleep 4; printf '" + octal(outage) + "\\n'; : > .pty-outage-proof) &",
  );
  await scheduled;
  await expect(tools.getByLabel("터미널 명령")).toHaveValue("");
  execFileSync(control, ["stop"], { timeout: 20000 });
  try {
    await expect
      .poll(() => existsSync(join(linked, ".pty-outage-proof")), {
        timeout: 12000,
      })
      .toBe(true);
  } finally {
    execFileSync(control, ["restart"], { timeout: 40000 });
  }

  const mobile = await browser.newContext({
    ...devices["Pixel 7"],
    storageState: await page.context().storageState(),
  });
  try {
    const tab = await mobile.newPage();
    await tab.goto(base);
    const mobileTools = await enterTools(tab, project);
    const mobileWorkspace = mobileTools.getByLabel("도구 작업 경로");
    const mobileTerminal = mobileTools.getByLabel("터미널 선택", {
      exact: true,
    });
    await mobileWorkspace.selectOption(rightID);
    await expect(mobileTerminal).toHaveValue(rightTerminal);
    await expect(output(tab)).toContainText(outage);
    await expect(output(tab)).not.toContainText(leftMarker);
    const resize = tab.waitForResponse(
      (response) =>
        response.url().endsWith("/terminals/" + rightTerminal + "/resize") &&
        response.ok(),
    );
    await tab.setViewportSize({ width: 480, height: 760 });
    const size = (await resize).request().postDataJSON();
    expect(size.cols).toBeGreaterThan(1);
    expect(size.rows).toBeGreaterThan(0);

    await mobileTools
      .getByRole("button", { name: "터미널 종료", exact: true })
      .click();
    await mobileTools
      .getByRole("button", { name: "종료 확인", exact: true })
      .click();
    await expect(
      mobileTools.getByRole("status").filter({ hasText: "종료됨" }),
    ).toBeVisible();
    await mobileWorkspace.selectOption(leftID);
    await expect(mobileTerminal).toHaveValue(leftTerminal);
    await expect(output(tab)).toContainText(leftMarker);
    await expect(output(tab)).not.toContainText(rightMarker);
    await mobileTools
      .getByRole("button", { name: "터미널 종료", exact: true })
      .click();
    await mobileTools
      .getByRole("button", { name: "종료 확인", exact: true })
      .click();
    await expect(
      mobileTools.getByRole("status").filter({ hasText: "종료됨" }),
    ).toBeVisible();
  } finally {
    await mobile.close();
  }
});
