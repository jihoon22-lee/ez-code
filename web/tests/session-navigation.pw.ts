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
  await tabs.getByRole("tab", { name: new RegExp(a.project) }).click();
  await expect(page.locator(".session-list .session-group").first()).toContainText(a.project);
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

test("실제 두 Provider가 접수한 일반 메시지는 브라우저가 수신증을 잃고 새로고침해도 한 번만 실행된다", async ({
  page,
}) => {
  test.setTimeout(90_000);
  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(
      execFileSync(resolve("../scripts/dev"), ["pair"], {
        encoding: "utf8",
      }).trim(),
    );
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(
    page.getByRole("heading", { name: "전체 프로젝트", exact: true }),
  ).toBeVisible();
  for (const provider of ["provider-v1", "provider-v2"]) {
    await expect
      .poll(
        async () => {
          const state = await (
            await page.request.get(base + "/api/state")
          ).json();
          return state.providers.find(
            (item: { id: string }) => item.id === provider,
          );
        },
        { timeout: 30000 },
      )
      .toMatchObject({
        lifecycle: "running",
        health: { api: true, stream: true },
      });
    const title = "일반 메시지 수신 확인 " + provider;
    const session = await fixture(page, provider, "전송-", title);
    const path = "/api/sessions/" + encodeURIComponent(session.key);
    await paletteOpen(page, session.key, title);
    const ids: string[] = [];
    let receiptsReadable = false;
    await page.route("**" + path + "/prompt-receipts/*", (route) =>
      receiptsReadable ? route.continue() : route.fulfill({ status: 503 }),
    );
    await page.route("**" + path + "/prompt", async (route) => {
      ids.push(route.request().postDataJSON().requestID);
      if (ids.length !== 1) return route.continue();
      const response = await route.fetch();
      expect(await response.json()).toMatchObject({
        requestID: ids[0],
        status: "accepted",
      });
      return route.abort("connectionreset");
    });
    const text = "같은 내용, 별도 의도의 전송 시험";
    const input = page.getByRole("textbox", { name: "메시지", exact: true });
    const send = page.getByRole("button", {
      name: "메시지 보내기",
      exact: true,
    });
    await input.fill(text);
    await send.click();
    await expect(
      page.getByText("메시지 수신 여부를 확인 중입니다."),
    ).toBeVisible();
    await page.reload();
    await expect(
      page.getByText("메시지 수신 여부를 확인 중입니다."),
    ).toBeVisible();
    await expect(input).toHaveValue(text);
    expect(ids).toHaveLength(1);
    receiptsReadable = true;
    // The restored panel polls its receipt as soon as the Gateway responds.
    await expect(input).toHaveValue("");
    await expect(
      page.locator("article").getByText(text, { exact: true }),
    ).toHaveCount(1);
    expect(ids).toHaveLength(1);
    await input.fill(text);
    await send.click();
    await expect(
      page.locator("article").getByText(text, { exact: true }),
    ).toHaveCount(2);
    await expect(input).toHaveValue("");
    expect(ids).toHaveLength(2);
    expect(ids[0]).not.toBe(ids[1]);
    await page.unroute("**" + path + "/prompt-receipts/*");
    await page.unroute("**" + path + "/prompt");
    if (provider === "provider-v1") {
      const retries: string[] = [];
      await page.route("**" + path + "/prompt", (route) => {
        retries.push(route.request().postDataJSON().requestID);
        return retries.length === 1
          ? route.abort("internetdisconnected")
          : route.continue();
      });
      await input.fill("접수 전 네트워크 중단");
      await send.click();
      await expect(
        page.getByRole("button", { name: "같은 전송 ID로 다시 접수" }),
      ).toBeVisible();
      await page.reload();
      const retry = page.getByRole("button", {
        name: "같은 전송 ID로 다시 접수",
      });
      await expect(retry).toBeEnabled();
      expect(retries).toHaveLength(1);
      await retry.click();
      await expect(input).toHaveValue("");
      expect(retries).toEqual([retries[0], retries[0]]);
      await page.unroute("**" + path + "/prompt");
    }
  }
});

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
