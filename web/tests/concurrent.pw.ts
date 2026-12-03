import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
} from "node:fs";
import { request } from "node:http";
import { homedir } from "node:os";
import { basename, isAbsolute, join, resolve } from "node:path";
import type {
  Message,
  Project,
  Provider,
  Session,
  Snapshot,
} from "../src/state";

const liveRoot = join(homedir(), ".local/share/ez-code-dev");
const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (!instance || !isAbsolute(instance))
  throw new Error("Run make smoke to use an isolated instance");
const root = realpathSync(instance);
if (
  root === liveRoot ||
  (existsSync(liveRoot) && root === realpathSync(liveRoot))
)
  throw new Error("Run make smoke to use an isolated instance");

function readJSON<T>(file: string): T {
  return JSON.parse(readFileSync(join(root, file), "utf8"));
}

const control = resolve("../scripts/dev");
const access = readJSON<{ Local: number; Public: number }>("access.json");
if (access.Public !== 0)
  throw new Error("Expected an isolated loopback Gateway");
const base = "http://127.0.0.1:" + access.Local;

type Hello = { pid: number; epoch: string; modelRequests: number };
type NativeState = Omit<Snapshot, "providers"> & {
  providers: (Provider & { pid: number; epoch: string })[];
};

async function daemon<T>(path: string, method = "GET"): Promise<T> {
  const body = await new Promise<string>((resolve, reject) => {
    const req = request(
      {
        socketPath: join(root, "daemon.sock"),
        path,
        method,
        signal: AbortSignal.timeout(10000),
      },
      (res) => {
        let body = "";
        res.setEncoding("utf8");
        res.on("data", (chunk) => (body += chunk));
        res.on("error", reject);
        res.on("end", () => {
          const status = res.statusCode ?? 0;
          if (status >= 200 && status < 300) resolve(body);
          else reject(new Error(`${method} ${path}: HTTP ${status}`));
        });
      },
    );
    req.on("error", reject);
    req.end();
  });
  return body ? JSON.parse(body) : undefined;
}

function identity(hello: Hello, state: NativeState) {
  return {
    daemon: { pid: hello.pid, epoch: hello.epoch },
    providers: state.providers.map(({ id, pid, epoch }) => ({
      id,
      pid,
      epoch,
    })),
  };
}

function killGateway() {
  const meta = readJSON<{ pid: number; start: string }>("gateway.pid");
  const proc = `/proc/${meta.pid}`;
  const args = readFileSync(join(proc, "cmdline"), "utf8").split("\0");
  const stat = readFileSync(join(proc, "stat"), "utf8");
  expect(args.slice(0, 2)).toEqual([join(root, "build/ez-code"), "gateway"]);
  expect(stat.slice(stat.lastIndexOf(")") + 2).split(" ")[19]).toBe(meta.start);
  process.kill(meta.pid, "SIGKILL");
}

async function gatewayConnection() {
  try {
    return (await fetch(base, { signal: AbortSignal.timeout(2000) })).status;
  } catch (error) {
    if (error instanceof Error)
      return (error.cause as NodeJS.ErrnoException)?.code;
    throw error;
  }
}

function createWorkspaces() {
  const batch = mkdtempSync(join(root, "test-workspaces/concurrent-"));
  const suffix = basename(batch).slice("concurrent-".length);
  return ["저장소 A", "일반 폴더 100%", "저장소 C"].map((name, index) => {
    const directory = join(batch, `${name} ${suffix}`);
    mkdirSync(directory);
    if (index === 1) return directory;
    const env = {
      PATH: process.env.PATH,
      GIT_CONFIG_NOSYSTEM: "1",
      GIT_CONFIG_GLOBAL: "/dev/null",
    };
    execFileSync("git", ["-C", directory, "init", "-q", "--template="], {
      env,
    });
    execFileSync(
      "git",
      [
        "-C",
        directory,
        "-c",
        "user.name=Smoke Test",
        "-c",
        "user.email=test@localhost",
        "commit",
        "--allow-empty",
        "-qm",
        `Smoke fixture ${index}`,
      ],
      { env },
    );
    return directory;
  });
}

async function register(page: Page, directory: string): Promise<Project> {
  await page
    .getByRole("button", { name: "프로젝트 등록", exact: true })
    .click();
  await page.getByLabel("WSL 프로젝트 경로").fill(directory);
  const [response] = await Promise.all([
    page.waitForResponse(
      (r) =>
        new URL(r.url()).pathname === "/api/projects" &&
        r.request().method() === "POST",
    ),
    page.getByRole("button", { name: "폴더 등록", exact: true }).click(),
  ]);
  expect(response.status()).toBe(200);
  const project: Project = await response.json();
  expect(project).toMatchObject({
    name: basename(directory),
    directory,
    workspaces: [{ directory }],
  });
  await expect(
    page.getByRole("heading", { name: project.name, exact: true }),
  ).toBeVisible();
  return project;
}

const providers = ["provider-v1", "provider-v2"] as const;
type ProviderID = (typeof providers)[number];

async function createSession(
  page: Page,
  project: Project,
  provider: ProviderID,
) {
  const title = `${project.name} ${provider}`;
  await page.getByRole("button", { name: "새 세션", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(
    dialog.getByRole("combobox", { name: "프로젝트", exact: true }),
  ).toHaveValue(project.id);
  await expect(
    dialog.getByRole("combobox", { name: "작업 경로 (Workspace)" }),
  ).toHaveValue(project.workspaces[0].id);
  await dialog.getByLabel("세션 이름").fill(title);
  await dialog.getByLabel("Provider").selectOption(provider);
  await dialog.getByLabel("Agent 모드").selectOption("plan");
  await expect(dialog.getByLabel("모델")).toHaveValue("demo/demo");
  const [response] = await Promise.all([
    page.waitForResponse(
      (r) =>
        new URL(r.url()).pathname === "/api/sessions" &&
        r.request().method() === "POST",
    ),
    dialog.getByRole("button", { name: "세션 만들기" }).click(),
  ]);
  expect(response.status()).toBe(200);
  const { key }: { key: string } = await response.json();
  expect(key).toMatch(new RegExp(`^${provider}~`));
  await expect(
    page.getByRole("heading", { name: title, exact: true }),
  ).toBeVisible();
  await expect(page.getByTestId("status-surface")).toHaveText("대기");
  return {
    key,
    title,
    project: project.id,
    workspace: project.workspaces[0].id,
    provider,
  };
}

function summary(active: number, idle: number, done: number) {
  return `실행 ${active} · 대기 ${idle} · 완료 ${done} ·`;
}

test("세 프로젝트의 Native 동시 실행을 Gateway 중단 중에도 이어 간다", async ({
  page,
  context,
}) => {
  test.setTimeout(180000);
  const [initialHello, initialState] = await Promise.all([
    daemon<Hello>("/ipc"),
    daemon<NativeState>("/api/state"),
  ]);
  expect(initialState.providers.map((provider) => provider.id)).toEqual(
    providers,
  );
  for (const provider of initialState.providers) {
    expect(provider.health).toEqual({ process: true, api: true, stream: true });
    expect(provider.models).toEqual(["demo/demo"]);
  }
  const initialIdentity = identity(initialHello, initialState);
  const initialIdle = initialState.sessions.filter(
    (session) => session.status === "idle",
  ).length;
  const initialDone = initialState.sessions.filter(
    (session) => session.status === "succeeded",
  ).length;

  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(execFileSync(control, ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  const openGlobal = () =>
    page
      .getByRole("button", { name: "전체 프로젝트 개요", exact: true })
      .click();
  const globalSurface = page.getByTestId("overview-surface");
  const projectSurface = (id: string) =>
    page.locator(`[data-project="${id}"]`).getByTestId("project-surface");
  const sessionList = (tab: Page) =>
    tab.locator(".session-list button.session");
  const connected = (tab: Page) =>
    tab.getByText("Daemon 연결됨", { exact: true });

  const projects: Project[] = [];
  const sessions: Awaited<ReturnType<typeof createSession>>[] = [];
  for (const directory of createWorkspaces()) {
    const project = await register(page, directory);
    projects.push(project);
    for (const provider of providers) {
      if (provider !== providers[0])
        await page.getByRole("button", { name: "개요로 돌아가기" }).click();
      sessions.push(await createSession(page, project, provider));
    }
  }
  expect(new Set(projects.map((project) => project.id)).size).toBe(3);
  const created = await daemon<NativeState>("/api/state");
  for (const session of sessions) {
    expect(
      created.sessions.find((row) => row.key === session.key),
    ).toMatchObject({ ...session, status: "idle" });
  }
  await openGlobal();
  await expect(globalSurface).toContainText(
    summary(0, initialIdle + 6, initialDone),
  );
  for (const { id } of projects)
    await expect(projectSurface(id)).toContainText(summary(0, 2, 0));

  const firstChunk = "데모 작업을 시작했습니다.";
  const lastChunk = "로컬 모델 응답을 완료했습니다.";
  const running = await Promise.all(
    [sessions[0], sessions[3], sessions[5]].map(async (session) => {
      const tab = await context.newPage();
      tab.on("pageerror", (error) => errors.push(error.message));
      await tab.goto(base);
      await expect(connected(tab)).toBeVisible();
      await expect(tab.locator(".session-group").first()).toBeVisible();
      await sessionList(tab).getByText(session.title, { exact: true }).click();
      await expect(
        tab.getByRole("heading", { name: session.title, exact: true }),
      ).toBeVisible();
      const prompt = `동시 복구를 확인해 줘. ${session.title}`;
      await tab
        .getByRole("textbox", { name: "메시지", exact: true })
        .fill(prompt);
      const path = "/api/sessions/" + encodeURIComponent(session.key);
      const status = session.provider === "provider-v1" ? "idle" : "succeeded";
      return { tab, session, prompt, path, status };
    }),
  );

  const { modelRequests } = await daemon<Hello>("/ipc");
  const holdPath = "/ipc/test-model/hold";
  const releasePath = "/ipc/test-model/release";
  let released = false;
  let gatewayKilled = false;
  const replies = new Map<string, string>();
  await daemon(holdPath, "POST");
  try {
    await Promise.all(
      running.map(async ({ tab, path }) => {
        const [response] = await Promise.all([
          tab.waitForResponse(
            (r) =>
              decodeURIComponent(new URL(r.url()).pathname) ===
                decodeURIComponent(path + "/prompt") &&
              r.request().method() === "POST",
          ),
          tab.getByRole("button", { name: "메시지 보내기" }).click(),
        ]);
        expect(response.status()).toBe(202);
        await expect(tab.getByTestId("status-surface")).toHaveText("실행 중");
        await expect(
          tab.locator("article").filter({ hasText: firstChunk }),
        ).toBeVisible();
        await expect(tab.getByText(lastChunk, { exact: false })).toHaveCount(0);
      }),
    );

    await expect(globalSurface).toContainText(
      summary(3, initialIdle + 3, initialDone),
    );
    await expect(
      page.getByRole("heading", { name: "실행 중인 작업 · 3", exact: true }),
    ).toBeVisible();
    await page.getByText("검색 필터", { exact: true }).click();
    await page.getByLabel("세션 목록 보기").selectOption("status");
    await page.getByLabel("세션 상태 필터").selectOption("running");
    await expect(sessionList(page)).toHaveCount(3);
    for (const { session } of running) {
      const project = projects.find((item) => item.id === session.project)!;
      await expect(projectSurface(project.id)).toContainText(summary(1, 1, 0));
      await page
        .getByRole("button", {
          name: `${project.name} 프로젝트 열기`,
          exact: true,
        })
        .click();
      await expect(
        page.getByRole("heading", { name: project.name, exact: true }),
      ).toBeVisible();
      await expect(projectSurface(project.id)).toContainText(summary(1, 1, 0));
      await expect(page.getByTestId("project-surface")).toHaveCount(1);
      await expect(sessionList(page)).toHaveCount(running.length);
      await expect(
        sessionList(page).getByText(session.title, { exact: true }),
      ).toBeVisible();
      await openGlobal();
      await expect(globalSurface).toContainText(
        summary(3, initialIdle + 3, initialDone),
      );
    }
    expect((await daemon<Hello>("/ipc")).modelRequests).toBe(
      modelRequests + running.length,
    );

    killGateway();
    gatewayKilled = true;
    await expect(page.getByText("다시 연결 중", { exact: true })).toBeVisible();
    await expect.poll(gatewayConnection).toBe("ECONNREFUSED");
    const beforeRelease = await daemon<NativeState>("/api/state");
    for (const { session } of running) {
      expect(["busy", "running"]).toContain(
        beforeRelease.sessions.find((row) => row.key === session.key)?.status,
      );
    }
    await daemon(releasePath, "POST");
    released = true;

    await Promise.all(
      running.map(async ({ path, prompt, session, status }) => {
        await expect
          .poll(
            async () => {
              const detail = await daemon<{
                messages: Message[];
                session: Session;
              }>(path);
              const assistant = detail.messages.filter(
                (message) => message.role === "assistant",
              );
              const user = detail.messages.filter(
                (message) => message.role === "user",
              );
              if (assistant.length === 1)
                replies.set(session.key, assistant[0].text);
              return {
                status: detail.session.status,
                prompts: user.map((message) => message.text),
                completedReplies: assistant.map(
                  ({ text }) =>
                    text.startsWith(firstChunk) && text.endsWith(lastChunk),
                ),
              };
            },
            { timeout: 30000 },
          )
          .toMatchObject({
            status,
            prompts: [prompt],
            completedReplies: [true],
          });
      }),
    );
    expect(await gatewayConnection()).toBe("ECONNREFUSED");
    const [offlineHello, offlineState] = await Promise.all([
      daemon<Hello>("/ipc"),
      daemon<NativeState>("/api/state"),
    ]);
    expect(offlineState.revision).toBeGreaterThan(beforeRelease.revision);
    expect(identity(offlineHello, offlineState)).toEqual(initialIdentity);
    expect(offlineHello.modelRequests).toBe(modelRequests + running.length);
  } finally {
    try {
      if (!released) await daemon(releasePath, "POST");
    } finally {
      if (gatewayKilled) execFileSync(control, ["restart"], { timeout: 80000 });
    }
  }

  await expect(connected(page)).toBeVisible({ timeout: 15000 });
  await expect(globalSurface).toContainText(
    summary(0, initialIdle + 4, initialDone + 2),
  );
  await expect(sessionList(page)).toHaveCount(0);
  await expect(
    page.getByRole("heading", { name: /^실행 중인 작업/ }),
  ).toHaveCount(0);
  for (const { session, status } of running) {
    await expect(projectSurface(session.project)).toContainText(
      status === "idle" ? summary(0, 2, 0) : summary(0, 1, 1),
    );
  }
  await page.getByLabel("세션 상태 필터").selectOption("");
  for (const session of sessions) {
    await expect(
      sessionList(page).getByText(session.title, { exact: true }),
    ).toBeVisible();
  }
  await Promise.all(
    running.map(async ({ tab, session, prompt, status }) => {
      await expect(connected(tab)).toBeVisible({ timeout: 15000 });
      await expect(
        tab.getByRole("heading", { name: session.title, exact: true }),
      ).toBeVisible();
      await expect(
        tab.locator("article").getByText(prompt, { exact: true }),
      ).toHaveCount(1);
      await expect(
        tab
          .locator("article")
          .getByText(replies.get(session.key)!, { exact: true }),
      ).toHaveCount(1);
      await expect(tab.getByTestId("status-surface")).toHaveText(
        status === "idle" ? "대기" : "완료",
      );
    }),
  );
  const [finalHello, finalState] = await Promise.all([
    daemon<Hello>("/ipc"),
    daemon<NativeState>("/api/state"),
  ]);
  expect(identity(finalHello, finalState)).toEqual(initialIdentity);
  expect(finalHello.modelRequests).toBe(modelRequests + running.length);
  expect(errors).toEqual([]);
});
