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
