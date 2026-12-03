import { devices, expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { basename, isAbsolute, join, resolve } from "node:path";
import type { Message, Provider, Session, Snapshot } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
const live = join(homedir(), ".local/share/ez-code-dev");
if (!instance || !isAbsolute(instance))
  throw new Error("Run make smoke to use an isolated instance");
const root = realpathSync(instance);
if (root === live || (existsSync(live) && root === realpathSync(live)))
  throw new Error("Run make smoke to use an isolated instance");
const access = readJSON<{ Local: number; Public: number }>("access.json");
if (access.Public !== 0)
  throw new Error("Provider tests require an isolated loopback Gateway");
const base = `http://127.0.0.1:${access.Local}`;
const control = resolve("../scripts/dev");

const v1 = "provider-v1";
const v2 = "provider-v2";
type ProviderID = typeof v1 | typeof v2;
type Action = "start" | "restart" | "stop";
type ProviderState = Provider & { pid: number };
type NativeState = Omit<Snapshot, "providers"> & {
  providers: ProviderState[];
};
type Hello = { pid: number; epoch: string; modelRequests: number };

const actionLabel = { start: "시작", restart: "재시작", stop: "종료" };
const firstChunk = "데모 작업을 시작했습니다.";
const lastChunk = "로컬 모델 응답을 완료했습니다.";
const offlineHealth = { api: false, stream: false, process: false };

function readJSON<T>(file: string): T {
  return JSON.parse(readFileSync(join(root, file), "utf8"));
}

function daemon(path: string, method = "GET") {
  return execFileSync(
    "curl",
    [
      "-fsS",
      "--max-time",
      "5",
      "--unix-socket",
      join(root, "daemon.sock"),
      "-X",
      method,
      `http://daemon${path}`,
    ],
    { encoding: "utf8" },
  );
}

function hello(): Hello {
  return JSON.parse(daemon("/ipc"));
}

function barrier(action: "hold" | "release") {
  daemon(`/ipc/test-model/${action}`, "POST");
}

async function snapshot(page: Page): Promise<NativeState> {
  const response = await page.request.get(`${base}/api/state`);
  expect(response.ok()).toBeTruthy();
  return response.json();
}

async function provider(page: Page, id: ProviderID) {
  const row = (await snapshot(page)).providers.find((item) => item.id === id);
  expect(row, `Missing ${id} from the registry`).toBeDefined();
  return row!;
}

function identity({ pid, epoch }: ProviderState | Hello) {
  return { pid, epoch };
}

function providerCard(page: Page, id: ProviderID) {
  return page.locator(`section[data-provider="${id}"]`);
}

async function waitForProvider(page: Page, id: ProviderID, running: boolean) {
  await expect
    .poll(() => provider(page, id), { timeout: 25000 })
    .toMatchObject({
      lifecycle: running ? "running" : "stopped",
      health: running
        ? { api: true, stream: true, process: true }
        : offlineHealth,
    });
  const row = await provider(page, id);
  expect(row.epoch).toBeTruthy();
  if (running) expect(row.pid).toBeGreaterThan(0);
  else expect(row.pid).toBe(0);
  return row;
}

function pathFor(id: ProviderID, action: Action) {
  return `/api/providers/${id}/${action}`;
}

async function clickAction(
  page: Page,
  id: ProviderID,
  action: Action,
  confirm = false,
) {
  const label = actionLabel[action] + (confirm ? " 확인" : "");
  const container = confirm ? page.getByRole("dialog") : providerCard(page, id);
  const [response] = await Promise.all([
    page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === pathFor(id, action) &&
        response.request().method() === "POST",
    ),
    container.getByRole("button", { name: label, exact: true }).click(),
  ]);
  return response;
}

async function openSettings(page: Page) {
  await page.getByRole("button", { name: "설정", exact: true }).click();
  await page.getByRole("button", { name: "Provider", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Provider", exact: true }),
  ).toBeVisible();
}

async function createSession(page: Page, id: ProviderID, title: string) {
  await page.getByRole("button", { name: "새 세션", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("세션 이름").fill(title);
  await dialog
    .getByRole("combobox", { name: "Provider", exact: true })
    .selectOption(id);
  await dialog
    .getByRole("combobox", { name: "Agent 모드", exact: true })
    .selectOption("plan");
  await dialog.getByRole("button", { name: "세션 만들기" }).click();
  await expect(
    page.getByRole("heading", { name: title, exact: true }),
  ).toBeVisible();
  const session = (await snapshot(page)).sessions.find(
    (row) => row.title === title,
  );
  expect(session, `Missing newly created session ${title}`).toBeDefined();
  return session!;
}

async function openSession(page: Page, session: Session) {
  await page
    .getByRole("button", { name: "전체 프로젝트 개요", exact: true })
    .click();
  await page
    .locator(".session-list button.session")
    .getByText(session.title, { exact: true })
    .click();
  await expect(
    page.getByRole("heading", { name: session.title, exact: true }),
  ).toBeVisible();
}

function history(page: Page, text: string) {
  return page.locator("article").filter({ hasText: text });
}

async function send(page: Page, text: string) {
  await page.getByRole("textbox", { name: "메시지", exact: true }).fill(text);
  await page.getByRole("button", { name: "메시지 보내기" }).click();
  await expect(history(page, text)).toHaveCount(1);
}

test("PC와 모바일에서 Provider를 제어하고 마지막 종료 뒤에도 세션을 복원한다", async ({
  browser,
  context,
  page,
}) => {
  test.setTimeout(180000);
  await page.setViewportSize({ width: 1360, height: 860 });
  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(execFileSync(control, ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(
    page.getByRole("heading", { name: "전체 프로젝트", exact: true }),
  ).toBeVisible();

  const initial = hello();
  const peer = await waitForProvider(page, v1, true);
  await waitForProvider(page, v2, true);
  const directory = mkdtempSync(join(root, "test-workspaces/수명주기-"));
  const projectName = basename(directory);
  await page
    .getByRole("button", { name: "프로젝트 등록", exact: true })
    .click();
  await page.getByLabel("WSL 프로젝트 경로").fill(directory);
  await page.getByRole("button", { name: "폴더 등록", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: projectName, exact: true }),
  ).toBeVisible();
  const first = await createSession(page, v1, `${projectName} V1`);
  await page
    .getByRole("button", { name: "개요로 돌아가기", exact: true })
    .click();
  const second = await createSession(page, v2, `${projectName} V2`);

  const firstChat = await context.newPage();
  const secondChat = await context.newPage();
  await Promise.all([firstChat.goto(base), secondChat.goto(base)]);
  await Promise.all([
    openSession(firstChat, first),
    openSession(secondChat, second),
  ]);
  const cachedPrompt = "종료 후에도 남을 V2 대화를 작성해 줘.";
  await send(secondChat, cachedPrompt);
  await expect(history(secondChat, lastChunk)).toHaveCount(1, {
    timeout: 20000,
  });
  await expect(secondChat.getByTestId("status-surface")).toHaveText("완료");

  const mobileContext = await browser.newContext({
    ...devices["Pixel 7"],
    storageState: await context.storageState(),
  });
  const mobile = await mobileContext.newPage();
  await mobile.goto(base);
  let held = false;
  let daemonStopped = false;
  try {
    await test.step("모바일에서 V2를 제어하는 동안 V1 응답을 유지한다", async () => {
      await openSettings(mobile);
      const original = await waitForProvider(page, v2, true);
      const prompt = "다른 Provider를 재시작하는 동안 답을 이어 가 줘.";
      const requests = hello().modelRequests;
      barrier("hold");
      held = true;
      await send(firstChat, prompt);
      await expect(firstChat.getByTestId("status-surface")).toHaveText(
        "실행 중",
      );
      const partial = history(firstChat, firstChunk);
      // Markdown may hydrate between these checks. Compare visible content and the
      // Daemon's exact held message separately from the renderer's HTML whitespace.
      const assistantMessages = async () => {
        const response = await firstChat.request.get(
          base + "/api/sessions/" + encodeURIComponent(first.key),
        );
        expect(response.ok()).toBeTruthy();
        const { messages }: { messages: Message[] } = await response.json();
        return messages.filter((message) => message.role === "assistant");
      };
      await expect(partial.locator("p")).toHaveText(firstChunk);
      const heldMessages = await assistantMessages();
      expect(heldMessages).toEqual([{
        id: expect.any(String), role: "assistant", text: firstChunk + " ",
      }]);

      expect((await clickAction(mobile, v2, "stop")).ok()).toBeTruthy();
      await expect(
        providerCard(mobile, v2).getByTestId("provider-status"),
      ).toHaveText("정지");
      const stopped = await waitForProvider(page, v2, false);
      expect(stopped.epoch).not.toBe(original.epoch);
      expect(existsSync(`/proc/${original.pid}`)).toBe(false);
      expect(identity(await provider(page, v1))).toEqual(identity(peer));

      expect((await clickAction(mobile, v2, "start")).ok()).toBeTruthy();
      await expect(
        providerCard(mobile, v2).getByTestId("provider-status"),
      ).toHaveText("실행 중", { timeout: 25000 });
      const started = await waitForProvider(page, v2, true);
      expect(started.pid).not.toBe(original.pid);
      expect(started.epoch).not.toBe(stopped.epoch);

      const restart = await clickAction(mobile, v2, "restart");
      expect(restart.ok()).toBeTruthy();
      await expect(
        providerCard(mobile, v2).getByTestId("provider-status"),
      ).toHaveText("실행 중", { timeout: 25000 });
      const restarted = await waitForProvider(page, v2, true);
      expect(restarted.pid).not.toBe(started.pid);
      expect(restarted.epoch).not.toBe(started.epoch);
      expect(existsSync(`/proc/${started.pid}`)).toBe(false);
      expect(restart.request().postDataJSON()).toEqual({
        epoch: started.epoch,
      });
      const duplicate = await mobile.request.post(
        `${base}${pathFor(v2, "restart")}`,
        {
          headers: { Origin: base },
          data: restart.request().postDataJSON(),
        },
      );
      expect(duplicate.status()).toBe(409);
      const staleStop = await mobile.request.post(
        `${base}${pathFor(v2, "stop")}`,
        {
          headers: { Origin: base },
          data: { epoch: original.epoch },
        },
      );
      expect(staleStop.status()).toBe(409);
      expect(identity(await provider(page, v2))).toEqual(identity(restarted));

      expect(identity(await provider(page, v1))).toEqual(identity(peer));
      expect(identity(hello())).toEqual(identity(initial));
      expect(hello().modelRequests).toBe(requests + 1);
      await expect(firstChat.getByTestId("status-surface")).toHaveText(
        "실행 중",
      );
      await expect(partial.locator("p")).toHaveText(firstChunk);
      expect(await assistantMessages()).toEqual(heldMessages);
      await expect(history(firstChat, lastChunk)).toHaveCount(0);
      barrier("release");
      held = false;
      await expect(history(firstChat, lastChunk)).toHaveCount(1, {
        timeout: 20000,
      });
      await expect(firstChat.getByTestId("status-surface")).toHaveText("대기");
      await expect(history(firstChat, prompt)).toHaveCount(1);
      expect(hello().modelRequests).toBe(requests + 1);
    });

    await test.step("PC에서 진행 중인 작업을 확인하고 취소한 뒤 종료한다", async () => {
      await openSettings(page);
      const running = await waitForProvider(page, v2, true);
      await expect(history(secondChat, cachedPrompt)).toHaveCount(1);
      await expect(history(secondChat, lastChunk)).toHaveCount(1);
      const requests = hello().modelRequests;
      const prompt = "현재 작업은 종료 확인 전까지 진행해 줘.";
      barrier("hold");
      held = true;
      await send(secondChat, prompt);
      await expect(secondChat.getByTestId("status-surface")).toHaveText(
        "실행 중",
      );
      await expect(history(secondChat, firstChunk)).toHaveCount(2);
      const challenge = await clickAction(page, v2, "stop");
      expect(challenge.status()).toBe(409);
      expect(await challenge.json()).toMatchObject({
        confirmation: expect.any(String),
        affected: [
          {
            project: projectName,
            title: second.title,
            key: second.key,
            reason: expect.any(String),
          },
        ],
      });
      const dialog = page.getByRole("dialog", {
        name: `${running.name} 종료 확인`,
      });
      await expect(dialog).toContainText(projectName);
      await expect(dialog).toContainText(second.title);
      await dialog.getByRole("button", { name: "취소", exact: true }).click();
      await expect(dialog).toBeHidden();
      expect(identity(await provider(page, v2))).toEqual(identity(running));
      expect(hello().modelRequests).toBe(requests + 1);
      await expect(secondChat.getByTestId("status-surface")).toHaveText(
        "실행 중",
      );
      await expect(history(secondChat, lastChunk)).toHaveCount(1);

      expect((await clickAction(page, v2, "stop")).status()).toBe(409);
      await expect(dialog).toBeVisible();
      expect((await clickAction(page, v2, "stop", true)).ok()).toBeTruthy();
      await expect(dialog).toBeHidden();
      await waitForProvider(page, v2, false);
      expect(existsSync(`/proc/${running.pid}`)).toBe(false);
      await expect(secondChat.getByTestId("status-surface")).toHaveText(
        "오프라인",
      );
      expect(identity(await provider(page, v1))).toEqual(identity(peer));
      barrier("release");
      held = false;
      expect(hello().modelRequests).toBe(requests + 1);
    });

    await test.step("두 Provider의 정지와 캐시를 새로고침 및 Daemon 재기동 뒤 확인한다", async () => {
      expect((await clickAction(page, v1, "stop")).ok()).toBeTruthy();
      const stopped = await Promise.all([
        waitForProvider(page, v1, false),
        waitForProvider(page, v2, false),
      ]);
      expect(existsSync(`/proc/${peer.pid}`)).toBe(false);
      for (const row of stopped) expect(row.lastSeen).toBeGreaterThan(0);
      const cached = (await snapshot(page)).sessions.filter(
        (row) => row.key === first.key || row.key === second.key,
      );
      expect(cached).toHaveLength(2);
      await page.reload();
      await expect(
        page.getByText("Daemon 연결됨", { exact: true }),
      ).toBeVisible();
      await openSettings(page);
      for (const row of stopped) {
        const card = providerCard(page, row.id as ProviderID);
        await expect(card.getByTestId("provider-status")).toHaveText("정지");
        await expect(
          card.getByRole("button", { name: "시작", exact: true }),
        ).toBeEnabled();
      }

      execFileSync(control, ["stop-daemon"], { timeout: 15000 });
      daemonStopped = true;
      execFileSync(control, ["start"], { timeout: 80000 });
      daemonStopped = false;
      expect(hello().epoch).not.toBe(initial.epoch);
      const restored = await snapshot(page);
      expect(restored.providers).toHaveLength(2);
      for (const row of restored.providers) {
        expect(row.lifecycle).toBe("stopped");
        expect(row.pid).toBe(0);
        expect(row.health).toEqual(offlineHealth);
        expect(row.lastSeen).toBe(
          stopped.find((prior) => prior.id === row.id)?.lastSeen,
        );
      }
      for (const session of cached) {
        expect(
          restored.sessions.find((row) => row.key === session.key),
        ).toMatchObject({
          title: session.title,
          updated: session.updated,
        });
      }
      await page.reload();
      await expect(
        page.getByText("Daemon 연결됨", { exact: true }),
      ).toBeVisible();
      await openSession(page, second);
      await expect(page.getByTestId("status-surface")).toHaveText("오프라인");
      const metadata = page.locator(".chat-meta");
      await expect(metadata).toContainText("마지막 관측");
      await expect(metadata.locator("time")).toHaveAttribute(
        "datetime",
        new Date(stopped.find((row) => row.id === v2)!.lastSeen!).toISOString(),
      );
      await expect(
        page.getByRole("textbox", { name: "메시지", exact: true }),
      ).toBeDisabled();

      await page
        .getByRole("button", { name: "전체 프로젝트 개요", exact: true })
        .click();
      await page.getByRole("button", { name: "새 세션", exact: true }).click();
      const create = page.getByRole("dialog", { name: "새 세션" });
      await expect(
        create.getByRole("button", { name: "세션 만들기" }),
      ).toBeDisabled();
      await create
        .getByRole("button", { name: "Provider 설정 열기", exact: true })
        .click();
      await expect(
        providerCard(page, v1).getByTestId("provider-status"),
      ).toHaveText("정지");
      await expect(
        providerCard(page, v2).getByTestId("provider-status"),
      ).toHaveText("정지");
    });

    await test.step("웹에서 V1만 다시 시작하고 보존된 세션에서 새 응답을 받는다", async () => {
      const requests = hello().modelRequests;
      expect((await clickAction(page, v1, "start")).ok()).toBeTruthy();
      await waitForProvider(page, v1, true);
      await waitForProvider(page, v2, false);
      await page
        .getByRole("button", { name: "전체 프로젝트 개요", exact: true })
        .click();
      await page.getByRole("button", { name: "새 세션", exact: true }).click();
      const providerOptions = page
        .getByRole("dialog", { name: "새 세션" })
        .getByRole("combobox", { name: "Provider", exact: true });
      await expect(
        providerOptions.locator('option:not([value=""])'),
      ).toHaveCount(1);
      await expect(
        providerOptions.locator('option:not([value=""])'),
      ).toHaveAttribute("value", v1);
      await page.keyboard.press("Escape");
      await openSession(page, first);
      await expect(history(page, lastChunk)).toHaveCount(1);
      await expect(page.getByTestId("status-surface")).toHaveText("대기");
      await send(page, "웹 시작 후 기존 세션에서 새 응답을 보내 줘.");
      await expect(history(page, lastChunk)).toHaveCount(2, { timeout: 20000 });
      await expect(page.getByTestId("status-surface")).toHaveText("대기");
      expect(hello().modelRequests).toBe(requests + 1);
    });
  } finally {
    if (daemonStopped) execFileSync(control, ["start"], { timeout: 80000 });
    if (held) barrier("release");
    for (const id of [v1, v2] as const) {
      const row = await provider(page, id);
      if (row.lifecycle === "stopped" || row.lifecycle === "failed") {
        const response = await page.request.post(
          `${base}${pathFor(id, "start")}`,
          {
            headers: { Origin: base },
            data: { epoch: row.epoch },
          },
        );
        expect(response.ok()).toBeTruthy();
      }
      await waitForProvider(page, id, true);
    }
    await mobileContext.close();
  }
});

test("API와 이벤트 상태를 구분하고 모델 설정·마지막 관측·빈 카탈로그를 안내한다", async ({ page }) => {
  const { installBrowserOnlyFixture } = await import("./performance-fixture");
  await installBrowserOnlyFixture(page);
  const configured = {
    id: "dev", name: "로컬 개발 모델", version: "2.4.3", epoch: "epoch",
    lifecycle: "running", models: ["local/coder"], agents: ["build"],
    health: { process: true, api: true, stream: false }, demoProfile: false,
    configDirectory: "/fixture/profiles/dev/config", configRegistry: "/fixture/providers.json",
    nativeConfigFile: "models/custom.json",
  };
  const project = { id: "sample", name: "샘플", directory: "/fixture/sample", workspaces: [
    { id: "work", host: "local", directory: "/fixture/sample" },
  ] };
  await page.route("**/api/state", route => route.fulfill({ json: {
    epoch: "generation", revision: 1, cloneRoot: "/fixture", providers: [configured], projects: [project], sessions: [],
  } }));
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(base);
  const overviewCard = page.locator(".provider-grid .card");
  await expect(overviewCard).toContainText("API 연결됨 · 이벤트 재연결 중");
  await expect(overviewCard.getByRole("button", { name: "세션 생성" })).toBeEnabled();
  await openSettings(page);
  const panel = providerCard(page, "dev");
  const details = panel.locator(".provider-model-setup");
  await details.locator("summary").click();
  await expect(panel).toContainText("API 연결됨 · 이벤트 재연결 중");
  await expect(details).toContainText("사용자 지정 프로필 · models/custom.json");
  await expect(details).toContainText("사용 가능한 모델 · local/coder");
  await expect(details).toContainText("/fixture/profiles/dev/config");
  await expect(details).toContainText("/fixture/providers.json");

  configured.health.api = false;
  await page.reload();
  await openSettings(page);
  await details.locator("summary").click();
  await expect(details).toContainText("마지막으로 확인한 모델 · local/coder");
  await expect(details).not.toContainText("사용 가능한 모델 · local/coder");

  configured.health.api = true;
  configured.models = [];
  await page.reload();
  await overviewCard.getByRole("button", { name: "세션 생성" }).click();
  const dialog = page.getByRole("dialog", { name: "새 세션" });
  await expect(dialog.getByRole("button", { name: "세션 만들기" })).toBeDisabled();
  await dialog.getByRole("button", { name: "Provider 설정 열기" }).click();
  await details.locator("summary").click();
  await expect(details).toContainText("사용 가능한 모델이 없습니다.");
  await expect(details).toContainText("사용자 지정 프로필");
});
