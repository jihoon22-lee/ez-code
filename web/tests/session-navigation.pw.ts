import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { basename, join, resolve } from "node:path";
import type { Project, Session } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (
  !instance ||
  realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")
) {
  throw new Error("Use make smoke with a disposable instance");
}
const root = realpathSync(instance);
const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
if (access.Public !== 0)
  throw new Error("An isolated loopback Gateway is required");
const base = "http://localhost:" + access.Local;

function barrier(action: "hold" | "release") {
  execFileSync("curl", [
    "-fsS",
    "--max-time",
    "5",
    "--unix-socket",
    join(root, "daemon.sock"),
    "-X",
    "POST",
    "http://daemon/ipc/test-model/" + action,
  ]);
}
async function fixture(
  page: Page,
  provider: string,
  name: string,
  title: string,
) {
  const directory = mkdtempSync(join(root, "test-workspaces", name));
  const created = await page.request.post(base + "/api/projects", {
    headers: { Origin: base },
    data: { directory },
  });
  expect(created.ok()).toBeTruthy();
  const project: Project = await created.json();
  const session = await page.request.post(base + "/api/sessions", {
    headers: { Origin: base },
    data: {
      project: project.id,
      workspace: project.workspaces[0].id,
      provider,
      model: "demo/demo",
      agent: "build",
      title,
    },
  });
  expect(session.ok()).toBeTruthy();
  return {
    key: (await session.json()).key as string,
    project: basename(directory),
    provider,
  };
}
async function paletteOpen(page: Page, key: string, title: string) {
  await page.keyboard.press("Control+k");
  const dialog = page.getByRole("dialog", { name: "명령 팔레트" });
  await dialog.getByRole("combobox").fill(key);
  await dialog.getByRole("option").filter({ hasText: title }).first().click();
  await expect(dialog).toBeHidden();
}

test("서로 다른 프로젝트의 같은 이름 세션을 분할해 독립적으로 실행하고 복원한다", async ({
  page,
}) => {
  test.setTimeout(100_000);
  await page.setViewportSize({ width: 1500, height: 900 });
  await page.addInitScript(() => {
    const streams = new Set<EventSource>();
    const Original = EventSource;
    class TrackingSource extends Original {
      constructor(url: string | URL, options?: EventSourceInit) {
        super(url, options);
        streams.add(this);
      }
      close() {
        streams.delete(this);
        super.close();
      }
    }
    window.EventSource = TrackingSource;
    Object.assign(window, {
      detailKeys: () => {
        const channels = Array.from(
          streams,
          (stream) => new URL(stream.url).searchParams,
        );
        if (channels.length !== 1 || channels[0].get("multiplex") !== "1")
          return ["unexpected subscription count: " + channels.length];
        return channels[0].getAll("session").filter(Boolean).sort();
      },
    });
  });
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(
    execFileSync(resolve("../scripts/dev"), ["pair"], {
      encoding: "utf8",
    }).trim(),
  );
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(
    page.getByRole("heading", { name: "전체 프로젝트", exact: true }),
  ).toBeVisible();
  const title = "같은 이름의 분할 대화";
  const a = await fixture(page, "provider-v1", "탭-A-", title);
  const b = await fixture(page, "provider-v2", "탭-B-", title);
  const pane = (key: string) => page.locator(`[data-session-key="${key}"]`);
  const subscriptions = () =>
    page.evaluate(() =>
      (window as unknown as { detailKeys: () => string[] }).detailKeys(),
    );
  const statuses = async () => {
    const response = await page.request.get(base + "/api/state");
    const { sessions } = (await response.json()) as { sessions: Session[] };
    return Object.fromEntries(sessions.map((s) => [s.key, s.status]));
  };
  await paletteOpen(page, a.key, title);
  await pane(a.key)
    .getByRole("textbox", { name: "메시지", exact: true })
    .fill("첫 번째 초안");
  await paletteOpen(page, b.key, title);
  await pane(b.key)
    .getByRole("textbox", { name: "메시지", exact: true })
    .fill("두 번째 초안");
  const tabs = page.getByRole("tablist", { name: "열린 세션" });
  await expect(tabs.getByRole("button")).toHaveCount(0);
  await tabs.getByRole("tab", { name: new RegExp(a.project) }).click();
  await expect(page.locator(".session-list .session-group[data-current=true]")).toContainText(a.project);
  await page.getByRole("button", { name: "분할 보기", exact: true }).click();
  const boxA = pane(a.key).getByRole("textbox", {
    name: "메시지",
    exact: true,
  });
  const boxB = pane(b.key).getByRole("textbox", {
    name: "메시지",
    exact: true,
  });
  await expect(boxA).toHaveValue("첫 번째 초안");
  await expect(boxB).toHaveValue("두 번째 초안");
  await expect.poll(subscriptions).toEqual([a.key, b.key].sort());
  const divider = page.getByRole("separator", { name: "세션 패널 너비 조절" });
  const widthA = async () => (await pane(a.key).boundingBox())!.width;
  const beforeResize = await widthA();
  await divider.focus();
  await divider.press("ArrowLeft");
  await expect
    .poll(async () => Math.abs((await widthA()) - beforeResize))
    .toBeGreaterThan(2);
  const resized = await widthA();
  await page.reload();
  await expect(boxA).toHaveValue("첫 번째 초안");
  await expect(boxB).toHaveValue("두 번째 초안");
  await expect
    .poll(async () => Math.abs((await widthA()) - resized))
    .toBeLessThan(5);
  barrier("hold");
  try {
    await pane(a.key)
      .getByRole("button", { name: "메시지 보내기", exact: true })
      .click();
    await pane(b.key)
      .getByRole("button", { name: "메시지 보내기", exact: true })
      .click();
    await expect
      .poll(async () => {
        const rows = await statuses();
        return [rows[a.key], rows[b.key]];
      })
      .toEqual(["busy", "running"]);
    await expect(
      pane(a.key).locator("article").filter({ hasText: "첫 번째 초안" }),
    ).toBeVisible();
    await expect(
      pane(b.key).locator("article").filter({ hasText: "두 번째 초안" }),
    ).toBeVisible();
    await expect(
      pane(a.key).locator("article").filter({ hasText: "두 번째 초안" }),
    ).toHaveCount(0);
    const stale = await page.request.post(
      base + "/api/sessions/" + encodeURIComponent(b.key) + "/interrupt",
      {
        headers: { Origin: base },
        data: { epoch: "obsolete-provider" },
      },
    );
    expect(stale.status()).toBe(409);
    await pane(b.key)
      .getByRole("button", { name: "중단", exact: true })
      .click();
    await expect
      .poll(async () => {
        const rows = await statuses();
        return [rows[a.key], rows[b.key]];
      })
      .toEqual(["busy", "interrupted"]);
  } finally {
    barrier("release");
  }
  await expect.poll(async () => (await statuses())[a.key]).toBe("idle");
  await page.setViewportSize({ width: 390, height: 844 });
  const switcher = page.getByRole("navigation", { name: "분할 세션 전환" });
  await switcher.getByRole("button", { name: "첫 번째 세션" }).click();
  await expect(boxA).toBeVisible();
  await expect.poll(subscriptions).toEqual([a.key]);
  await switcher.getByRole("button", { name: "두 번째 세션" }).click();
  await expect(boxB).toBeVisible();
  await expect.poll(subscriptions).toEqual([b.key]);
  await page.setViewportSize({ width: 1500, height: 900 });
  await expect.poll(subscriptions).toEqual([a.key, b.key].sort());
  await page
    .getByRole("button", { name: new RegExp(b.project + ".*탭 닫기") })
    .click();
  await expect.poll(subscriptions).toEqual([a.key]);
});

type ReceiptProbe = {
  path: string;
  fault: "lost-receipt" | "before-submit" | "none";
  readable: boolean;
  ids: string[];
  forwarded: number;
  receiptReads: number;
  ack?: { http: number; status?: string; matched: boolean };
};
const probeSlot = "fixture.promptReceipt";

async function installReceiptProbe(page: Page) {
  await page.addInitScript((slot) => {
    const request = window.fetch.bind(window);
    window.fetch = async (...args: Parameters<typeof fetch>) => {
      const stored = sessionStorage.getItem(slot);
      if (!stored) return request(...args);
      const data: ReceiptProbe = JSON.parse(stored);
      const [input, init] = args;
      const path = new URL(
        input instanceof Request ? input.url : String(input),
        location.href,
      ).pathname;
      if (path.startsWith(data.path + "/prompt-receipts/")) {
        data.receiptReads++;
        sessionStorage.setItem(slot, JSON.stringify(data));
        if (!data.readable) return new Response(null, { status: 503 });
      }
      if (path !== data.path + "/prompt" || init?.method !== "POST")
        return request(...args);
      const id = JSON.parse(String(init.body)).requestID;
      const fault = data.fault;
      data.fault = "none";
      data.ids.push(id);
      if (fault !== "before-submit") data.forwarded++;
      sessionStorage.setItem(slot, JSON.stringify(data));
      if (fault === "before-submit")
        throw new TypeError("fixture: request did not leave browser");
      // Keep the real browser -> Gateway -> Native request. Only its return
      // value is lost to the app. Every handler settles, even on a bad receipt.
      const response = await request(...args);
      if (fault === "lost-receipt") {
        const ack = await response.json().catch(() => null);
        const current: ReceiptProbe = JSON.parse(sessionStorage.getItem(slot)!);
        current.ack = {
          http: response.status,
          status: ack?.status,
          matched: ack?.requestID === id,
        };
        sessionStorage.setItem(slot, JSON.stringify(current));
        throw new TypeError(
          "fixture: accepted response did not reach the application",
        );
      }
      return response;
    };
  }, probeSlot);
}

function readProbe(page: Page): Promise<ReceiptProbe> {
  return page.evaluate(
    (slot) => JSON.parse(sessionStorage.getItem(slot)!),
    probeSlot,
  );
}

async function receiptStage<T>(page: Page, name: string, run: () => Promise<T>, timeout=25_000) {
  console.log("Prompt receipt verification · " + name);
  try {
    return await test.step(name, run, { timeout });
  } catch (error) {
    // CI stdout survives cleanup of this private instance. Never print the
    // pairing code, message text, cookie, or raw session/request IDs.
    const probe = await Promise.race([
      readProbe(page).catch(() => null),
      new Promise<null>(resolve => setTimeout(() => resolve(null),1000)),
    ]);
    if (probe) console.error("Receipt state", {
      attempts: probe.ids.length, distinct: new Set(probe.ids).size,
      forwarded: probe.forwarded, receiptReads: probe.receiptReads, ack: probe.ack,
    });
    throw error;
  }
}

for (const [provider, fault] of [
  ["provider-v1", "lost-receipt"],
  ["provider-v2", "lost-receipt"],
  ["provider-v1", "before-submit"],
] as const) {
  const description =
    fault === "lost-receipt"
      ? "수신증을 잃고 새로고침"
      : "최초 접수 전 연결 단절";
  test(`${provider} 일반 전송 · ${description}`, async ({ page }) => {
    test.setTimeout(90_000);
    page.setDefaultTimeout(12_000);
    page.setDefaultNavigationTimeout(12_000);
    await installReceiptProbe(page);
    await receiptStage(page, "pair browser", async () => {
      await page.goto(base, { waitUntil: "domcontentloaded" });
      const code = execFileSync(resolve("../scripts/dev"), ["pair"], {
        encoding: "utf8",
        timeout: 8000,
      }).trim();
      await page.getByLabel("페어링 코드").fill(code);
      await page.getByRole("button", { name: "연결하기" }).click();
      await expect(
        page.getByRole("heading", { name: "전체 프로젝트", exact: true }),
      ).toBeVisible();
    });
    await receiptStage(page, "observe native provider readiness", async () => {
      await expect
        .poll(
          async () => {
            const state = await (
              await page.request.get(base + "/api/state", { timeout: 5000 })
            ).json();
            return state.providers.find(
              (item: { id: string }) => item.id === provider,
            );
          },
          { timeout: 45_000 },
        )
        .toMatchObject({
          lifecycle: "running",
          health: { api: true, stream: true },
        });
    }, 50_000);
    await receiptStage(page, "open registered session", async () => {
      const title = "일반 전송 수신 확인 " + provider;
      const session = await fixture(page, provider, "전송-", title);
      await paletteOpen(page, session.key, title);
      const obsolete = await page.request.post(base + "/api/sessions/" + encodeURIComponent(session.key) + "/prompt", {
        headers: { Origin: base },
        data: { text: "잘못된 경로는 보내지 않음", requestID: "cd".repeat(16), project: "old-project", workspace: "old-worktree" },
      });
      expect(obsolete.status()).toBe(409);
      const probe: ReceiptProbe = {
        path: "/api/sessions/" + encodeURIComponent(session.key),
        fault,
        readable: fault === "before-submit",
        ids: [],
        forwarded: 0,
        receiptReads: 0,
      };
      await page.evaluate(
        ([slot, raw]) => sessionStorage.setItem(slot, raw),
        [probeSlot, JSON.stringify(probe)],
      );
    });
    const input = page.getByRole("textbox", { name: "메시지", exact: true });
    const send = page.getByRole("button", {
      name: "메시지 보내기",
      exact: true,
    });
    const retry = page.getByRole("button", {
      name: "같은 전송 ID로 다시 접수",
    });
    const text = "같은 내용, 별도 의도의 전송 시험";
    await receiptStage(page, "interrupt the selected delivery boundary", async () => {
      await input.fill(text);
      await send.click();
      if (fault === "lost-receipt") {
        await expect
          .poll(async () => (await readProbe(page)).ack, { timeout: 12_000 })
          .toEqual({ http: 202, status: "accepted", matched: true });
        await expect(
          page.getByText("메시지 수신 여부를 확인 중입니다."),
        ).toBeVisible();
      } else {
        await expect(retry).toBeEnabled();
        expect((await readProbe(page)).forwarded).toBe(0);
      }
    });
    await receiptStage(page,
      "reload and reconcile the persisted operation",
      async () => {
        const reads = (await readProbe(page)).receiptReads;
        await page.reload({ waitUntil: "domcontentloaded" });
        await expect
          .poll(async () => (await readProbe(page)).receiptReads, {
            timeout: 12_000,
          })
          .toBeGreaterThan(reads);
        await expect(input).toHaveValue(text);
        expect((await readProbe(page)).ids).toHaveLength(1);
        if (fault === "lost-receipt") {
          await expect(
            page.getByText("메시지 수신 여부를 확인 중입니다."),
          ).toBeVisible();
          await page.evaluate((slot) => {
            const probe: ReceiptProbe = JSON.parse(
              sessionStorage.getItem(slot)!,
            );
            probe.readable = true;
            sessionStorage.setItem(slot, JSON.stringify(probe));
          }, probeSlot);
        } else {
          await expect(retry).toBeEnabled();
          await retry.click();
        }
        await expect(input).toHaveValue("", { timeout: 12_000 });
        await expect(
          page.locator("article").getByText(text, { exact: true }),
        ).toHaveCount(1, { timeout: 12_000 });
        const result = await readProbe(page);
        expect(result.forwarded).toBe(1);
        expect(result.ids).toHaveLength(fault === "lost-receipt" ? 1 : 2);
        expect(new Set(result.ids).size).toBe(1);
      },
    );
    if (fault === "lost-receipt")
      await receiptStage(page,
        "send an intentional second identical message",
        async () => {
          await input.fill(text);
          await expect(send).toBeEnabled({ timeout: 12_000 });
          await send.click();
          await expect(
            page.locator("article").getByText(text, { exact: true }),
          ).toHaveCount(2, { timeout: 12_000 });
          await expect(input).toHaveValue("");
          const result = await readProbe(page);
          expect(result.forwarded).toBe(2);
          expect(new Set(result.ids).size).toBe(2);
        },
      );
  });
}

test.describe("작은 화면의 터치·키보드 조작", () => {
  test.use({ hasTouch: true, isMobile: true });
  for (const viewport of [{ width: 667, height: 375 }, { width: 844, height: 390 }]) {
    test(`${viewport.width}×${viewport.height}에서 새 세션을 만들고 응답을 중단한다`, async ({ page }) => {
      test.setTimeout(60_000);
      await page.setViewportSize({ width: 320, height: 568 });
      await page.goto(base);
      await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
      await page.getByRole("button", { name: "연결하기" }).tap();
      const newSession = page.getByRole("button", { name: "새 세션", exact: true }).last();
      await expect(newSession).toBeVisible();
      for (const name of ["전체 프로젝트 개요", "명령 팔레트", "요청함", "설정"]) {
        const box = await page.locator("header").getByRole("button", { name: new RegExp(name) }).boundingBox();
        expect(box).toBeTruthy();
        expect(box!.x).toBeGreaterThanOrEqual(0);
        expect(box!.x + box!.width).toBeLessThanOrEqual(320);
        expect(box!.width).toBeGreaterThanOrEqual(24);
      }
      await page.setViewportSize(viewport);
      await newSession.focus();
      await newSession.press("Enter");
      const dialog = page.getByRole("dialog", { name: "새 세션" });
      await expect(dialog).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(newSession).toBeFocused();

      await newSession.tap();
      await dialog.getByLabel("세션 이름").fill(`가로 터치 ${viewport.width}`);
      const submit = dialog.getByRole("button", { name: "세션 만들기" });
      const client = await page.context().newCDPSession(page);
      const touch = async (type: "touchStart" | "touchMove" | "touchEnd", x: number, y: number) =>
        client.send("Input.dispatchTouchEvent", { type, touchPoints: type === "touchEnd" ? [] : [{ x, y }] });
      const x = viewport.width / 2;
      const y = viewport.height - 44;
      await touch("touchStart", x, y);
      for (let dy = 24; dy < y - 40; dy += 24) await touch("touchMove", x, y - dy);
      await touch("touchEnd", x, 40);
      await expect(submit).toBeInViewport({ ratio: 1 });
      const pressVisible = async (button: typeof submit) => {
        const point = await button.evaluate((node) => {
          const r = node.getBoundingClientRect();
          const x = r.x + r.width / 2, y = r.y + r.height / 2;
          return node.contains(document.elementFromPoint(x, y)) ? { x, y } : null;
        });
        expect(point).toBeTruthy();
        await page.touchscreen.tap(point!.x, point!.y);
      };
      await pressVisible(submit);
      await expect(dialog).toBeHidden();
      const conversation = page.locator(".conversation");
      const input = conversation.getByRole("textbox", { name: "메시지" });
      await expect(input).toBeEnabled();
      await expect(input).toBeInViewport({ ratio: 1 });
      await expect(conversation.locator(".history")).toBeInViewport();
      await input.fill("가로 화면에서 보낸 한글");
      barrier("hold");
      try {
        await pressVisible(conversation.getByRole("button", { name: "메시지 보내기" }));
        const stop = conversation.getByRole("button", { name: "중단", exact: true });
        await expect(stop).toBeEnabled();
        await pressVisible(stop);
        await expect(stop).toBeHidden();
      } finally {
        barrier("release");
      }
    });
  }
});
