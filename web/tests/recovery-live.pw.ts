import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import type { Project, Provider, QueueItem, StateSnapshot } from "../src/lib/types";
import { openPrivateBrowser } from "./private-browser";

// Recovery after restarts, in one private instance (instance-wide actions,
// so this spec runs on its own): a follow-up queued behind a held run is not
// sent after its Provider restarts until the user resumes it — on every
// registered version, one session each — and the live stream recovers from a
// Daemon outage behind a running Gateway without a reload.

const DESKTOP = { width: 1440, height: 900 };
const MOBILE = { width: 390, height: 844 };

function dev(...args: string[]) {
  execFileSync(resolve("../scripts/dev"), args, { stdio: "pipe" });
}

function controlModel(action: "hold" | "release") {
  execFileSync("python3", ["-c",
    `from instance import daemon_request; assert daemon_request("/ipc/test-model/${action}", method="POST")[0] < 300`],
  { cwd: resolve("../scripts") });
}

// Every Provider the instance registered, whatever the preset.
function registeredCount(root: string): number {
  return (JSON.parse(readFileSync(join(root, "providers.json"), "utf8")) as unknown[]).length;
}

async function healthyProviders(page: Page, base: string, count: number): Promise<Provider[]> {
  let providers: Provider[] = [];
  await expect.poll(async () => {
    const res = await page.request.get(base + "/api/state").catch(() => null);
    if (!res?.ok()) return false;
    providers = ((await res.json()) as StateSnapshot).providers;
    return count >= 2 && providers.length === count && providers.every((p) => p.lifecycle === "running" && p.health?.api && p.health?.stream);
  }, { timeout: 90000, intervals: [500] }).toBe(true);
  return [...providers].sort((a, b) => a.version.localeCompare(b.version, undefined, { numeric: true }));
}

test("재시작 뒤 대기열은 사용자 확인 후에만 보내고 실시간 연결은 새로고침 없이 복구된다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_RECOVERY !== "1", "Run scripts/test-stack recovery");
  test.setTimeout(600000);
  const shots = process.env.EZ_PHASE3_SHOTS;
  if (shots) mkdirSync(shots, { recursive: true });
  // Screenshots come from the newest version only (one set of file names).
  let shooting = false;
  const shot = async (name: string) => {
    if (shots && shooting) await page.screenshot({ path: join(shots, name) });
  };

  await page.setViewportSize(DESKTOP);
  const { root, base, headers, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/recovery-"));
  const project: Project = await post("/api/projects", { directory: dir, trust: true });
  const registered = registeredCount(root);
  const providers = await healthyProviders(page, base, registered);

  // 1. On each version: queue a follow-up behind a held run, then restart
  // its Provider.
  const queueAcrossRestart = async (provider: Provider) => {
    const title = "재시작 복구 검증 " + provider.version;
    const session = await post("/api/sessions", {
      project: project.id, workspace: project.workspaces[0].id, provider: provider.id, agent: "build", model: "demo/demo", title,
    });
    const queueURL = base + "/api/sessions/" + encodeURIComponent(session.key) + "/queue";
    const queued = async (): Promise<QueueItem[]> => (await page.request.get(queueURL)).json();

    await page.getByText(title, { exact: true }).first().click();
    const pane = page.locator(`[data-session-key="${session.key}"]`);
    const composer = pane.locator("textarea");
    const queue = pane.getByLabel("대기 중인 후속 요청");

    controlModel("hold");
    try {
      await composer.fill("첫 실행 작업");
      await composer.press("Enter");
      await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeVisible({ timeout: 30000 });
      await composer.fill("재시작 뒤 후속 요청");
      await composer.press("Enter");
      await expect(queue.locator('[data-queue-phase="waiting"]')).toContainText("대기 중");
      await shot("desktop-queue-waiting.png");

      const restart = async (confirmation?: string) => {
        const current: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
        const epoch = current.providers.find((p) => p.id === provider.id)!.epoch;
        return page.request.post(base + "/api/providers/" + encodeURIComponent(provider.id) + "/restart", {
          headers, data: { epoch, confirmation },
        });
      };
      let res = await restart();
      if (res.status() === 409) res = await restart((await res.json()).confirmation);
      expect(res.status()).toBe(200);
    } finally {
      controlModel("release");
    }
    await healthyProviders(page, base, registered);

    const stopped = queue.locator('[data-queue-phase="stopped"]');
    await expect(stopped).toContainText("중단됨", { timeout: 30000 });
    await expect(stopped).toContainText("Provider가 다시 시작되어 자동 전송을 멈췄습니다.");
    await expect(stopped.getByRole("button", { name: /다시 보내기/ })).toBeVisible();
    await expect(stopped.getByRole("button", { name: /편집/ })).toBeVisible();
    await expect(stopped.getByRole("button", { name: /삭제/ })).toBeVisible();
    await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeHidden({ timeout: 30000 });
    // Idle and healthy, yet nothing is sent without the user.
    await page.waitForTimeout(4000);
    const stuck = await queued();
    expect(stuck.map((q) => [q.text, q.state])).toEqual([["재시작 뒤 후속 요청", "waiting"]]);
    await expect(pane.locator("[data-conversation-history] [data-message-id]").filter({ hasText: "재시작 뒤 후속 요청" })).toHaveCount(0);
    await shot("desktop-queue-stopped.png");
    await page.setViewportSize(MOBILE);
    await expect(stopped.getByRole("button", { name: /다시 보내기/ })).toBeVisible();
    await shot("mobile-queue-stopped.png");
    await page.setViewportSize(DESKTOP);

    // 편집 takes the text back into the composer (and out of the queue).
    await stopped.getByRole("button", { name: /편집/ }).click();
    await expect(composer).toHaveValue("재시작 뒤 후속 요청");
    await expect.poll(async () => (await queued()).length).toBe(0);
    // Queue it again while a run holds, restart again, then resume it.
    controlModel("hold");
    try {
      await composer.fill("두 번째 실행 작업");
      await composer.press("Enter");
      await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeVisible({ timeout: 30000 });
      await composer.fill("재시작 뒤 후속 요청");
      await composer.press("Enter");
      await expect(queue.locator('[data-queue-phase="waiting"]')).toBeVisible();
      const current: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
      const epoch = current.providers.find((p) => p.id === provider.id)!.epoch;
      const url = base + "/api/providers/" + encodeURIComponent(provider.id) + "/restart";
      let res = await page.request.post(url, { headers, data: { epoch } });
      if (res.status() === 409) res = await page.request.post(url, { headers, data: { epoch, confirmation: (await res.json()).confirmation } });
      expect(res.status()).toBe(200);
    } finally {
      controlModel("release");
    }
    await healthyProviders(page, base, registered);
    await expect(stopped.getByRole("button", { name: /다시 보내기/ })).toBeVisible({ timeout: 30000 });
    await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeHidden({ timeout: 30000 });
    // A row queued now is bound, but the Daemon only drains the first row: it
    // says it waits on the stopped one (and the queue is not polled).
    const live: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
    const added = await page.request.post(queueURL, { headers, data: {
      id: randomBytes(16).toString("hex"), project: project.id, workspace: project.workspaces[0].id,
      epoch: live.providers.find((p) => p.id === provider.id)!.epoch, generation: (live as StateSnapshot & { epoch?: string }).epoch ?? live.generation, action: "add", text: "뒤에 기다리는 요청",
    } });
    expect(added.ok(), await added.text()).toBeTruthy();
    // Added behind the UI's back: reload so the pane reads the queue again.
    await page.reload();
    await expect(pane).toBeVisible();
    const held = queue.locator("[data-queue-held]");
    await expect(held).toContainText("앞 항목이 중단되어 기다리고 있습니다", { timeout: 15000 });
    // The reloaded page's own reads (mount, first state, stream resync) can
    // still be on their way on a busy machine, so the check is that the reads
    // stop: polling (every 2.5 s) would never leave six quiet seconds.
    let lastQueueRead = Date.now();
    const countQueue = (req: { url(): string }) => { if (new URL(req.url()).pathname.endsWith("/queue")) lastQueueRead = Date.now(); };
    page.on("request", countQueue);
    await expect.poll(() => Date.now() - lastQueueRead, { timeout: 30000, intervals: [500] }).toBeGreaterThanOrEqual(6000);
    page.off("request", countQueue);
    expect((await queued()).map((q) => q.text)).toEqual(["재시작 뒤 후속 요청", "뒤에 기다리는 요청"]);
    await shot("desktop-queue-held.png");
    await page.setViewportSize(MOBILE);
    await expect(held).toBeVisible();
    await shot("mobile-queue-held.png");
    await page.setViewportSize(DESKTOP);
    await stopped.getByRole("button", { name: /다시 보내기/ }).click();
    await expect.poll(async () => (await queued()).length, { timeout: 90000 }).toBe(0);
    await expect(queue).toBeHidden({ timeout: 15000 });
    await expect(pane.locator("[data-conversation-history] [data-message-id]").filter({ hasText: "재시작 뒤 후속 요청" }).first()).toBeVisible({ timeout: 30000 });
    await expect(pane.locator("[data-conversation-history] [data-message-id]").filter({ hasText: "뒤에 기다리는 요청" }).first()).toBeVisible({ timeout: 60000 });
    await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeHidden({ timeout: 60000 });
    return pane;
  };
  const panes = [];
  for (const provider of providers) {
    shooting = provider === providers.at(-1);
    panes.push(await queueAcrossRestart(provider));
  }
  const pane = panes.at(-1)!;
  const indicator = page.locator("[data-stream-status]");

  // 2. Only the Gateway is replaced (scripts/dev restart) while a turn
  // streams and a terminal is open: the Daemon and Providers keep their
  // processes and epochs, the turn goes on, and the page reconnects and shows
  // the rest of the stream without a reload.
  const daemonPid = () => JSON.parse(readFileSync(join(root, "daemon.pid"), "utf8")).pid as number;
  const identity = async () => {
    const state = await (await page.request.get(base + "/api/state")).json() as StateSnapshot & { epoch?: string };
    return { daemon: daemonPid(), epoch: state.epoch ?? state.generation, providers: state.providers.map((p) => [p.id, (p as Provider & { pid?: number }).pid, p.epoch]) };
  };
  const terminals = "/api/workspaces/" + project.workspaces[0].id + "/terminals";
  const term: { id: string; epoch: string } = await post(terminals, { cols: 80, rows: 24 });
  const type = async (text: string) => {
    const res = await page.request.post(base + terminals + "/" + term.id + "/input", { headers, data: { epoch: term.epoch, data: Buffer.from(text).toString("base64") } });
    expect(res.ok(), await res.text()).toBeTruthy();
  };
  await type("echo $$ > gateway-only-shell\n");
  await expect.poll(() => { try { return readFileSync(join(dir, "gateway-only-shell"), "utf8").trim(); } catch { return ""; } }).not.toBe("");
  const shell = readFileSync(join(dir, "gateway-only-shell"), "utf8").trim();
  const composer = pane.locator("textarea");
  const reply = pane.locator("[data-conversation-history] [data-message-id]");
  controlModel("hold");
  try {
    await composer.fill("Gateway만 다시 시작");
    await composer.press("Enter");
    await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeVisible({ timeout: 30000 });
    await expect(reply.filter({ hasText: "데모 작업을 시작했습니다." }).last()).toBeVisible({ timeout: 30000 });
    const before = await identity();
    await page.evaluate(() => { (window as unknown as { gatewayOnly?: boolean }).gatewayOnly = true; });
    const gatewayPid = JSON.parse(readFileSync(join(root, "gateway.pid"), "utf8")).pid;
    dev("restart");
    expect(JSON.parse(readFileSync(join(root, "gateway.pid"), "utf8")).pid).not.toBe(gatewayPid);
    expect(await identity()).toEqual(before);
    await expect(indicator).toHaveAttribute("data-stream-status", "open", { timeout: 45000 });
    await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeVisible();
  } finally {
    controlModel("release");
  }
  await expect(reply.filter({ hasText: "로컬 모델 응답을 완료했습니다." }).last()).toBeVisible({ timeout: 60000 });
  await expect(pane.getByRole("button", { name: "중단", exact: true })).toBeHidden({ timeout: 30000 });
  expect(await page.evaluate(() => (window as unknown as { gatewayOnly?: boolean }).gatewayOnly)).toBe(true);
  // The same shell takes input through the new Gateway.
  await type("echo $$ > gateway-only-after\n");
  await expect.poll(() => { try { return readFileSync(join(dir, "gateway-only-after"), "utf8").trim(); } catch { return ""; } }).toBe(shell);
  expect((await page.request.delete(base + terminals + "/" + term.id, { headers })).ok()).toBeTruthy();

  // 3. Daemon outage behind the running Gateway.
  await expect(indicator).toHaveAttribute("data-stream-status", "open");
  const streams: string[] = [];
  const probes: number[] = [];
  page.on("request", (req) => {
    const path = new URL(req.url()).pathname;
    if (path === "/api/events") streams.push(req.url());
    if (path === "/api/state" && req.resourceType() === "fetch") probes.push(Date.now());
  });
  dev("stop-daemon");
  try {
    const banner = page.getByRole("status").filter({ hasText: "Daemon 연결이 끊겼습니다." });
    await expect(banner).toBeVisible({ timeout: 20000 });
    await expect(indicator).toHaveAttribute("data-stream-status", "reconnecting");
    // Backing off: during the outage only probes go out (no stream), and
    // they are spaced 0.5–1 s, 1–2 s, 2–4 s …, not a tight loop.
    const from = probes.length;
    const streamsFrom = streams.length;
    await page.waitForTimeout(6000);
    const during = probes.slice(from);
    expect(during.length).toBeGreaterThanOrEqual(1);
    expect(during.length).toBeLessThanOrEqual(4);
    for (let i = 1; i < during.length; i++) expect(during[i] - during[i - 1]).toBeGreaterThanOrEqual(400);
    expect(streams.length).toBe(streamsFrom);
    await shot("desktop-reconnecting.png");
    await page.setViewportSize(MOBILE);
    await expect(banner).toBeVisible();
    await shot("mobile-reconnecting.png");
    await page.setViewportSize(DESKTOP);
  } finally {
    dev("start");
  }
  const providersAfter = await healthyProviders(page, base, registered);
  await expect(indicator).toHaveAttribute("data-stream-status", "open", { timeout: 45000 });
  await expect(page.getByRole("status").filter({ hasText: "Daemon 연결이 끊겼습니다." })).toHaveCount(0);

  // Stream-delivered change, no reload: a session created through the API
  // appears in the sidebar.
  const recovered = "복구 후 생성한 세션";
  await post("/api/sessions", {
    project: project.id, workspace: project.workspaces[0].id, provider: providersAfter[0].id, agent: "build", model: "demo/demo", title: recovered,
  });
  await expect(page.getByText(recovered, { exact: true }).first()).toBeVisible({ timeout: 15000 });
  // One stream: no further /api/events requests once recovered.
  const settled = streams.length;
  await page.waitForTimeout(5000);
  expect(streams.length).toBe(settled);
  // The resumed pane still works on the new Daemon.
  await expect(pane.locator("[data-conversation-history] [data-message-id]").filter({ hasText: "재시작 뒤 후속 요청" }).first()).toBeVisible();
});
