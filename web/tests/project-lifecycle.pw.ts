import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { basename, join, resolve } from "node:path";
import type { Session, Snapshot } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (
  !instance ||
  realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")
)
  throw new Error("Run make smoke to use an isolated instance");
const root = realpathSync(instance);
const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
if (access.Public)
  throw new Error("Project lifecycle tests require a local-only instance");
const base = "http://localhost:" + access.Local;
const control = resolve("../scripts/dev");

async function snapshot(page: Page): Promise<Snapshot> {
  const response = await page.request.get(base + "/api/state");
  expect(response.ok()).toBeTruthy();
  return response.json();
}

function git(directory: string, ...args: string[]) {
  return execFileSync("git", ["-C", directory, ...args], {
    encoding: "utf8",
    env: {
      PATH: process.env.PATH,
      GIT_CONFIG_GLOBAL: "/dev/null",
      GIT_CONFIG_NOSYSTEM: "1",
    },
  }).trim();
}

function modelBarrier(action: "hold" | "release") {
  execFileSync("curl", [
    "-fsS",
    "--max-time",
    "5",
    "--unix-socket",
    join(root, "daemon.sock"),
    "-X",
    "POST",
    `http://daemon/ipc/test-model/${action}`,
  ]);
}

async function registerFolder(
  page: Page,
  directory: string,
  projectName: string,
) {
  await page
    .getByRole("button", { name: "프로젝트 등록", exact: true })
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("WSL 프로젝트 경로").fill(directory);
  await dialog.getByRole("button", { name: "폴더 등록" }).click();
  await expect(dialog).toBeHidden();
  await expect(
    page.getByRole("heading", { name: projectName, exact: true }),
  ).toBeVisible();
}

async function openSession(
  page: Page,
  title: string,
  provider: string,
  directory: string,
) {
  await page.getByRole("button", { name: "새 세션", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog
    .getByLabel("작업 경로 (Workspace)")
    .selectOption({ label: directory });
  await dialog.getByLabel("세션 이름").fill(title);
  await dialog.getByLabel("Provider").selectOption(provider);
  await dialog.getByRole("button", { name: "세션 만들기" }).click();
  await expect(
    page.getByRole("heading", { name: title, exact: true }),
  ).toBeVisible();
}

async function send(page: Page, text: string) {
  await page.getByRole("textbox", { name: "메시지", exact: true }).fill(text);
  await page.getByRole("button", { name: "메시지 보내기" }).click();
}

test("등록 해제는 실행 중인 작업을 보호하고 두 작업 경로의 파일과 대화를 보존한다", async ({
  page,
}) => {
  test.setTimeout(90000);
  await page.setViewportSize({ width: 1360, height: 860 });
  const fixture = mkdtempSync(join(root, "test-workspaces", "lifecycle-"));
  const projectName = `작업트리 ${basename(fixture)}`;
  const main = join(fixture, projectName);
  const linked = join(fixture, "연결된 작업 경로 100%");
  mkdirSync(main);
  writeFileSync(join(main, "marker.txt"), "keep tracked files\n");
  git(main, "init", "-q");
  git(main, "add", "marker.txt");
  git(
    main,
    "-c",
    "user.name=Test",
    "-c",
    "user.email=test@localhost",
    "commit",
    "-qm",
    "marker",
  );
  git(main, "worktree", "add", "-q", "--detach", linked);
  const commit = git(main, "rev-parse", "HEAD");

  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(execFileSync(control, ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  const allProjects = page.getByRole("button", {
    name: "전체 프로젝트 개요",
    exact: true,
  });
  const projectHeading = page.getByRole("heading", {
    name: projectName,
    exact: true,
  });
  const globalHeading = page.getByRole("heading", {
    name: "전체 프로젝트",
    exact: true,
  });
  const projectCard = page.getByRole("button", {
    name: `${projectName} 프로젝트 열기`,
    exact: true,
  });
  await expect(globalHeading).toBeVisible();
  await registerFolder(page, main, projectName);
  await registerFolder(page, linked, projectName);
  await expect(projectCard).toHaveText(/작업 경로 2/);

  const first = {
    title: `${projectName} V1`,
    prompt: "기본 경로의 대화를 보존합니다.",
  };
  const second = {
    title: `${projectName} V2`,
    prompt: "연결된 경로의 대화를 보존합니다.",
  };
  const completed = page
    .locator("article")
    .filter({ hasText: "로컬 모델 응답을 완료했습니다." });
  await openSession(page, first.title, "provider-v1", main);
  await send(page, first.prompt);
  await expect(completed).toBeVisible({ timeout: 20000 });
  await page
    .getByRole("button", { name: "개요로 돌아가기", exact: true })
    .click();
  await expect(projectHeading).toBeVisible();

  await openSession(page, second.title, "provider-v2", linked);
  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog", { name: "명령 팔레트" });
  await palette.getByRole("combobox").fill("새 세션");
  await palette.getByRole("option").filter({ hasText: "새 세션 만들기" }).click();
  const followUp = page.getByRole("dialog", { name: "새 세션" });
  await expect(followUp.locator("select").nth(1).locator("option:checked")).toHaveText(linked);
  await page.keyboard.press("Escape");
  const activeHeading = page.getByRole("heading", {
    name: second.title,
    exact: true,
  });
  const before = await snapshot(page);
  const project = before.projects.find((item) => item.name === projectName)!;
  const sessions = [first, second].map(({ title }) =>
    before.sessions.find((row) => row.title === title)!,
  );
  expect(sessions.map((row) => row.workspace)).toEqual(
    [main, linked].map(
      (directory) =>
        project.workspaces.find((path) => path.directory === directory)!.id,
    ),
  );

  modelBarrier("hold");
  try {
    await send(page, second.prompt);
    await expect(page.getByTestId("status-surface")).toHaveText("실행 중");
    await expect(
      page.locator("article").filter({ hasText: "데모 작업을 시작했습니다." }),
    ).toBeVisible();
    await allProjects.click();
    await expect(globalHeading).toBeVisible();
    const activeTask = page
      .locator(".task-list")
      .locator("button.session").filter({ hasText: second.title });
    await activeTask.click();
    await expect(activeHeading).toBeVisible();
    await page.reload();
    await expect(activeHeading).toBeVisible();

    await allProjects.click();
    await expect(globalHeading).toBeVisible();
    await projectCard.click();
    await expect(projectHeading).toBeVisible();
    await page
      .getByRole("button", { name: "프로젝트 등록 해제", exact: true })
      .click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toContainText(second.title);
    await expect(
      dialog.getByRole("button", { name: "등록 해제 확인" }),
    ).toBeDisabled();
    const response = await page.request.delete(
      base + "/api/projects/" + project.id,
      {
        headers: { Origin: base },
      },
    );
    expect(response.status()).toBe(409);
    await dialog.getByText("닫기", { exact: true }).click();
    await activeTask.click();
    await expect(activeHeading).toBeVisible();
  } finally {
    modelBarrier("release");
  }

  await expect(completed).toBeVisible({ timeout: 20000 });
  await page
    .getByRole("button", { name: "개요로 돌아가기", exact: true })
    .click();
  await expect(projectHeading).toBeVisible();
  await page
    .getByRole("button", { name: "프로젝트 등록 해제", exact: true })
    .click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("button", { name: "등록 해제 확인" }).click();
  await expect(globalHeading).toBeVisible();
  await expect(projectCard).toHaveCount(0);
  expect(
    (await snapshot(page)).sessions.some((row) => row.project === project.id),
  ).toBe(false);
  for (const session of sessions) {
    const response = await page.request.get(
      base + "/api/sessions/" + encodeURIComponent(session.key),
    );
    expect(response.status()).toBe(404);
  }
  for (const directory of [main, linked]) {
    expect(readFileSync(join(directory, "marker.txt"), "utf8")).toBe(
      "keep tracked files\n",
    );
    expect(git(directory, "rev-parse", "HEAD")).toBe(commit);
  }

  await registerFolder(page, main, projectName);
  await registerFolder(page, linked, projectName);
  for (const [index, item] of [first, second].entries()) {
    const listed = page
      .locator(".session-list")
      .locator("button.session").filter({ hasText: item.title });
    await expect(listed).toBeVisible({ timeout: 15000 });
    await listed.click();
    await expect(
      page.locator("article").filter({ hasText: item.prompt }),
    ).toBeVisible();
    await expect(completed).toBeVisible();
    expect(
      (await snapshot(page)).sessions.find((row) => row.title === item.title)
        ?.key,
    ).toBe(sessions[index].key);
  }
});

test("개요와 등록 해제는 승인·질문 대기 및 확인 불가 상태를 표시한다", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1360, height: 860 });
  const project = {
    id: "attention-fixture",
    name: "요청 확인 프로젝트",
    directory: join(root, "test-workspaces", "attention-fixture"),
    workspaces: [
      {
        id: "workspace",
        directory: join(root, "test-workspaces", "attention-fixture"),
        host: "host-fixture",
      },
    ],
  };
  const provider = {
    id: "provider-fixture",
    epoch: "provider-fixture-1",
    lifecycle: "running" as const,
    name: "검증 Provider",
    version: "1.19.6",
    health: { api: true, stream: true, process: true },
    agents: ["build"],
    models: ["demo/demo"],
  };
  const state: Snapshot = {
    epoch: "fixture",
    revision: 1,
    cloneRoot: join(root, "projects"),
    projects: [project],
    providers: [provider],
    sessions: [],
  };
  const session = (
    native: string,
    title: string,
    permissions: number,
    questions: number,
    known = true,
  ): Session => ({
    key: `${provider.id}~${native}`,
    native,
    title,
    project: project.id,
    provider: provider.id,
    workspace: project.workspaces[0].id,
    status: "idle",
    agent: "build",
    updated: 1,
    attention: { known, permissions, questions },
  });
  state.sessions = [
    session("permission", "권한 대기 세션", 1, 0),
    session("question", "질문 대기 세션", 0, 1),
  ];
  // The finite SSE fixture reconnects between snapshots; its browser remains paired.
  await page.route("**/auth/session", (route) =>
    route.fulfill({ json: { current: "fixture-browser" } }),
  );
  await page.route("**/api/state", (route) => route.fulfill({ json: state }));
  await page.route("**/api/events?multiplex=1*", (route) =>
    route.fulfill({
      contentType: "text/event-stream",
      body: `event: snapshot\ndata: ${JSON.stringify(state)}\n\n`,
    }),
  );
  const unavailable = "검증 Provider의 작업 상태를 확인한 후 다시 시도하세요.";
  await page.route(`**/api/projects/${project.id}`, (route) =>
    route.fulfill({ status: 409, body: unavailable }),
  );

  await page.goto(base);
  await expect(
    page.getByRole("heading", { name: "응답 필요 · 2" }),
  ).toBeVisible();
  const tasks = page.locator(".task-list");
  await expect(
    tasks.getByRole("button", { name: /권한 대기 세션/ }),
  ).toContainText("승인 1");
  await expect(
    tasks.getByRole("button", { name: /질문 대기 세션/ }),
  ).toContainText("질문 1");
  const projectCard = page.getByRole("button", {
    name: `${project.name} 프로젝트 열기`,
    exact: true,
  });
  const unregister = page.getByRole("button", {
    name: "프로젝트 등록 해제",
    exact: true,
  });
  const dialog = page.getByRole("dialog");
  const confirm = dialog.getByRole("button", { name: "등록 해제 확인" });
  await projectCard.click();
  await unregister.click();
  await expect(
    dialog.getByRole("listitem").filter({ hasText: "권한 대기 세션" }),
  ).toContainText("승인 1");
  await expect(
    dialog.getByRole("listitem").filter({ hasText: "질문 대기 세션" }),
  ).toContainText("질문 1");
  await expect(confirm).toBeDisabled();

  state.sessions = [session("unknown", "상태 확인 대기 세션", 0, 0, false)];
  await page.reload();
  await expect(
    page.getByRole("heading", { name: project.name, exact: true }),
  ).toBeVisible();
  await unregister.click();
  await confirm.click();
  await expect(dialog.getByRole("alert")).toHaveText(unavailable);
  await expect(dialog).toBeVisible();
  await dialog.getByText("닫기", { exact: true }).click();
  await expect(projectCard).toBeVisible();
});
