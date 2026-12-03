import { workspacePanel } from "./shell-controls";
import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, Snapshot } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (
  !instance ||
  realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")
)
  throw new Error("Run make smoke to use an isolated instance");
const root = realpathSync(instance);
const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
if (access.Public)
  throw new Error("Workspace tests require a local-only instance");
const base = "http://localhost:" + access.Local;
const headers = { Origin: base };
const filename = "same %.js";
const file = "nested/" + filename;
const mainMarker = "main-worktree-only";
const otherMarker = "linked-worktree-only";

function git(directory: string, ...args: string[]) {
  return execFileSync("/usr/bin/git", ["-C", directory, ...args], {
    env: {
      PATH: "/usr/bin:/bin",
      HOME: root,
      GIT_CONFIG_NOSYSTEM: "1",
      GIT_CONFIG_GLOBAL: "/dev/null",
      LANG: "C.UTF-8",
    },
    encoding: "utf8",
  }).trim();
}

function fixtures() {
  const directory = mkdtempSync(join(root, "test-workspaces", "tools-"));
  const main = mkdtempSync(join(directory, "main-"));
  const other = join(directory, "linked");
  mkdirSync(join(main, "nested"), { recursive: true });
  const outside = join(directory, "outside.txt");
  writeFileSync(outside, "outside of registered workspace");
  git(main, "init", "-b", "fixture-main");
  git(main, "config", "user.email", "fixture@example.invalid");
  git(main, "config", "user.name", "Fixture");
  writeFileSync(join(main, file), 'const workspace = "initial";\n');
  git(main, "add", "--", file);
  git(main, "commit", "-m", "fixture baseline");
  git(main, "worktree", "add", "-b", "fixture-linked", other);
  writeFileSync(join(main, file), 'const workspace = "staged-base";\n');
  git(main, "add", "--", file);
  writeFileSync(join(main, file), `const workspace = "${mainMarker}";\n`);
  writeFileSync(join(other, file), `const workspace = "${otherMarker}";\n`);
  writeFileSync(join(main, "binary.dat"), Buffer.from([0, 1, 2, 3]));
  writeFileSync(join(main, "large.txt"), Buffer.alloc((1 << 20) + 1, 65));
  symlinkSync(outside, join(main, "symlink.txt"));
  return { main, other };
}

test("프로젝트와 세션의 파일 및 Git 도구가 작업 경로별로 읽고 GitHub 오류와 분리된다", async ({
  page,
}) => {
  const { main, other } = fixtures();
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(
    execFileSync(resolve("../scripts/dev"), ["pair"], {
      encoding: "utf8",
    }).trim(),
  );
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();

  async function register(directory: string): Promise<Project> {
    const response = await page.request.post(base + "/api/projects", {
      headers,
      data: { directory },
    });
    expect(response.status()).toBe(200);
    return response.json();
  }
  const created = await register(main);
  const project = await register(other);
  expect(project.id).toBe(created.id);
  const mainWorkspace = project.workspaces.find(
    (workspace) => workspace.directory === main,
  )!;
  const linkedWorkspace = project.workspaces.find(
    (workspace) => workspace.directory === other,
  )!;
  expect(mainWorkspace.id).not.toBe(linkedWorkspace.id);

  const remoteRequests: { kind: string; body: Record<string, unknown> }[] = [];
  await page.route("**/github/{pulls,issues}", (route) => {
    const request = route.request();
    const kind = request.url().split("/").at(-1)!;
    const body = request.postDataJSON();
    remoteRequests.push({ kind, body });
    if (body.useGitHubLogin)
      return route.fulfill({
        status: 502,
        body: "GitHub CLI 로그인을 확인하세요.",
      });
    const item = {
      number: 14,
      title: kind === "pulls" ? "공개 PR" : "공개 이슈",
      state: "open",
      author: "fixture",
      updated: "2025-02-03T12:30:00Z",
      url:
        "https://github.com/example/repo/" +
        (kind === "pulls" ? "pull" : "issues") +
        "/14",
    };
    return route.fulfill({
      json: {
        repository: "example/repo",
        ...(body.number
          ? { item: { ...item, body: "<script>fixture</script>" } }
          : { items: [item] }),
      },
    });
  });
  await page
    .getByRole("button", { name: project.name + " 프로젝트 열기" })
    .click();
  await page
    .getByRole("button", { name: "작업 경로 도구", exact: true })
    .click();
  const dialog = workspacePanel(page);
  const picker = dialog.getByLabel("도구 작업 경로");
  await picker.selectOption(mainWorkspace.id);
  await expect(dialog.getByText("심볼릭 링크")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "symlink.txt" })).toHaveCount(
    0,
  );
  await dialog.getByRole("button", { name: "binary.dat" }).click();
  await expect(
    dialog.getByText("바이너리 파일은 미리 볼 수 없습니다."),
  ).toBeVisible();
  await dialog.getByRole("button", { name: "large.txt" }).click();
  await expect(
    dialog.getByText("미리보기 크기 제한을 초과한 파일입니다."),
  ).toBeVisible();
  await dialog.getByRole("button", { name: "nested", exact: true }).click();
  await dialog.getByRole("button", { name: filename, exact: true }).click();

  const code = dialog.locator(".cm-content");
  await expect(code).toContainText(mainMarker);
  await expect(code).toHaveAttribute("contenteditable", "false");
  await expect(code).toHaveAttribute("aria-readonly", "true");
  await picker.selectOption(linkedWorkspace.id);
  await expect(dialog.getByText("파일을 선택하세요.")).toBeVisible();
  await dialog.getByRole("button", { name: "nested", exact: true }).click();
  await dialog.getByRole("button", { name: filename, exact: true }).click();
  await expect(code).toContainText(otherMarker);
  await expect(code).not.toContainText(mainMarker);

  let arrived!: () => void;
  let release!: () => void;
  const waiting = new Promise<void>((resolve) => {
    arrived = resolve;
  });
  const delayed = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(
    "**/api/workspaces/" + encodeURIComponent(mainWorkspace.id) + "/file?*",
    async (route) => {
      if (new URL(route.request().url()).searchParams.get("path") !== file)
        return route.continue();
      const response = await route.fetch();
      arrived();
      await delayed;
      await route.fulfill({ response }).catch(() => {
        // The old-workspace request may already have been aborted by the browser.
      });
    },
    { times: 1 },
  );
  await picker.selectOption(mainWorkspace.id);
  await waiting;
  await picker.selectOption(linkedWorkspace.id);
  await expect(code).toContainText(otherMarker);
  release();
  await expect(code).not.toContainText(mainMarker);

  await picker.selectOption(mainWorkspace.id);
  await dialog.getByRole("button", { name: "Git 변경", exact: true }).click();
  await expect(dialog.getByText("fixture-main", { exact: true })).toBeVisible();
  await dialog
    .getByRole("button", { name: file + " 스테이징됨 diff", exact: true })
    .click();
  await expect(code).toContainText("staged-base");
  await dialog
    .getByRole("button", { name: file + " 스테이징 안 됨 diff", exact: true })
    .click();
  await expect(code).toContainText("+" + `const workspace = "${mainMarker}";`);
  await picker.selectOption(linkedWorkspace.id);
  await dialog.getByRole("button", { name: "Git 변경", exact: true }).click();
  await dialog.getByRole("button", { name: file + " 스테이징 안 됨 diff", exact: true }).click();
  await expect(
    dialog.getByText("fixture-linked", { exact: true }),
  ).toBeVisible();
  await expect(code).toContainText("+" + `const workspace = "${otherMarker}";`);
  await expect(code).not.toContainText(mainMarker);

  await page.setViewportSize({ width: 390, height: 844 });
  await dialog.getByRole("button", { name: "GitHub PR" }).click();
  await expect(dialog.getByRole("button", { name: /공개 PR/ })).toBeVisible();
  expect(remoteRequests[0]).toEqual({
    kind: "pulls",
    body: { useGitHubLogin: false, page: 1, state: "open" },
  });
  await dialog
    .getByRole("checkbox", { name: "호스트의 GitHub CLI 로그인 사용" })
    .check();
  await expect(dialog.getByRole("alert")).toContainText(
    "GitHub CLI 로그인을 확인하세요.",
  );
  expect(remoteRequests[1].body.useGitHubLogin).toBe(true);

  await dialog.getByRole("button", { name: "Git 변경", exact: true }).click();
  await expect(code).toContainText(otherMarker);
  await dialog.getByRole("button", { name: "파일", exact: true }).click();
  await expect(code).toContainText(otherMarker);
  await dialog.getByRole("button", { name: "GitHub 이슈" }).click();
  await dialog.getByRole("button", { name: /공개 이슈/ }).click();
  await expect(
    dialog.getByRole("link", { name: "GitHub에서 열기" }),
  ).toHaveAttribute("href", "https://github.com/example/repo/issues/14");
  await expect(
    dialog.getByText("<script>fixture</script>", { exact: true }),
  ).toBeVisible();
  await expect(dialog.locator(".workspace-remote-body script")).toHaveCount(0);
  expect(remoteRequests.slice(2)).toEqual([
    { kind: "issues", body: { useGitHubLogin: false, page: 1, state: "open" } },
    { kind: "issues", body: { useGitHubLogin: false, number: 14 } },
  ]);

  await dialog.getByRole("button", { name: "닫기", exact: true }).click();
  await page.setViewportSize({ width: 1350, height: 900 });
  const status = await page.request.get(base + "/api/state");
  const { providers }: Snapshot = await status.json();
  const provider = providers.find(
    (entry) => entry.health.api && entry.models?.length && entry.agents?.length,
  )!;
  const create = await page.request.post(base + "/api/sessions", {
    headers,
    data: {
      project: project.id,
      workspace: linkedWorkspace.id,
      provider: provider.id,
      model: provider.models![0],
      agent: provider.agents![0],
      title: "작업 경로 도구 세션",
    },
  });
  expect(create.ok()).toBeTruthy();
  await page
    .locator("aside")
    .locator("button.session").filter({ hasText: "작업 경로 도구 세션" })
    .click();
  await page
    .getByRole("button", { name: "작업 경로 도구", exact: true })
    .click();
  await expect(picker).toHaveValue(linkedWorkspace.id);
  await expect(
    dialog.getByText(project.name + " · 작업 경로 도구 세션", { exact: true }),
  ).toBeVisible();
  await dialog.getByRole("button", { name: "닫기", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "작업 경로 도구 세션", exact: true }),
  ).toBeVisible();
  expect(readFileSync(join(main, file), "utf8")).toContain(mainMarker);
  expect(readFileSync(join(other, file), "utf8")).toContain(otherMarker);
});
