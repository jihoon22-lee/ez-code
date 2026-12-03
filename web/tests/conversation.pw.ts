import { expect, test, type Page } from "@playwright/test";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import type { Message, Session, Snapshot } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (
  !instance ||
  realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")
)
  throw new Error("Run make smoke to use an isolated instance");
const access = JSON.parse(readFileSync(join(instance, "access.json"), "utf8"));
if (access.Public)
  throw new Error("Conversation tests require a local-only instance");
const base = "http://localhost:" + access.Local;
const session: Session = {
  key: "provider-v2~sample",
  native: "sample",
  provider: "provider-v2",
  project: "project",
  workspace: "work",
  title: "대화 검증",
  status: "running",
  agent: "build",
  model: "demo/demo",
  updated: 1,
  attention: { known: true, permissions: 0, questions: 0 },
};
const snapshot: Snapshot = {
  epoch: "fixture-daemon",
  revision: 1,
  cloneRoot: "/fixtures",
  projects: [
    {
      id: "project",
      name: "프로젝트",
      directory: "/fixture",
      workspaces: [{ id: "work", directory: "/fixture", host: "fixture" }],
    },
  ],
  providers: [
    {
      id: "provider-v2",
      name: "OpenCode V2",
      version: "2.4.3",
      epoch: "fixture-provider",
      lifecycle: "running",
      models: ["demo/demo"],
      agents: ["build"],
      health: { process: true, api: true, stream: true },
    },
  ],
  sessions: [session],
};
const path = "/api/sessions/" + encodeURIComponent(session.key) + "/messages";

async function openFixture(page: Page) {
  await page.addInitScript(() => {
    const liveQueries = new Set<URLSearchParams>();
    Object.assign(window, {
      eventQueries: () => [...liveQueries].map((query) => query.toString()),
    });
    window.EventSource = class extends EventTarget {
      onopen?: () => void;
      private query: URLSearchParams;
      constructor(url: string) {
        super();
        this.query = new URL(url, location.href).searchParams;
        liveQueries.add(this.query);
        window.addEventListener("fixture:conversation", this.forward);
        queueMicrotask(() => this.onopen?.());
      }
      forward = (event: Event) => {
        const { type, data, revision } = (event as CustomEvent).detail;
        this.dispatchEvent(
          new MessageEvent(type, {
            data: JSON.stringify(data),
            lastEventId: "fixture-daemon:" + revision,
          }),
        );
      };
      close() {
        liveQueries.delete(this.query);
        window.removeEventListener("fixture:conversation", this.forward);
      }
    } as unknown as typeof EventSource;
  });
  await page.route("**/api/**", (route) => {
    const { pathname } = new URL(route.request().url());
    if (pathname === "/api/state") return route.fulfill({ json: snapshot });
    if (
      pathname === "/api/tasks" ||
      pathname === "/api/attention" ||
      pathname.endsWith("/execution")
    )
      return route.fulfill({ json: { items: [], revision: 1 } });
    return route.fulfill({ status: 404 });
  });
}

function emit(
  page: Page,
  type: string,
  revision: number,
  data?: Record<string, unknown>,
) {
  return page.evaluate(
    (detail) => {
      window.dispatchEvent(new CustomEvent("fixture:conversation", { detail }));
    },
    {
      type,
      data:
        type === "text" || type === "text-delta" || type === "detail"
          ? {
              key: session.key,
              providerEpoch: snapshot.providers[0].epoch,
              ...data,
            }
          : data,
      revision,
    },
  );
}

test("실행 중인 메시지는 비어 있는 Native 페이지로 덮이지 않고 종료 후 최종 내용으로 바뀐다", async ({
  page,
}) => {
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await openFixture(page);
  let revision = 1;
  let canonical = "";
  let reads = 0;
  await page.route("**/messages?limit=60&timeline=1", (route) => {
    reads++;
    return route.fulfill({
      json: {
        messages: [{ id: "reply", role: "assistant", text: canonical }],
        revision,
        epoch: "fixture-provider",
      },
    });
  });
  await page.goto(base);
  await page
    .locator("aside")
    .locator("button.session").filter({ hasText: "대화 검증" })
    .click();
  const history = page.locator(".history");
  await expect.poll(() => reads).toBe(1);
  await expect(history.locator("article")).toBeVisible();
  const queries = () =>
    page.evaluate(() =>
      (window as unknown as { eventQueries: () => string[] }).eventQueries(),
    );
  const expectedQuery = new URLSearchParams({
    multiplex: "1",
    session: session.key,
    textDelta: "1",
  });
  await expect.poll(queries).toEqual([expectedQuery.toString()]);
  await emit(page, "text", 2, {
    id: "reply",
    role: "assistant",
    text: "스트리밍 중에 도착한 문장",
  });
  const partial = history.getByText("스트리밍 중에 도착한 문장");
  await expect(partial).toBeVisible();
  await emit(page, "text", 3, {
    providerEpoch: "obsolete-provider",
    id: "reply",
    role: "assistant",
    text: "오래된 Provider",
  });
  await emit(page, "text", 4, {
    key: "provider-v2~other",
    id: "reply",
    role: "assistant",
    text: "다른 세션",
  });
  await expect(partial).toBeVisible();
  await expect(history.getByText("오래된 Provider")).toHaveCount(0);
  await expect(history.getByText("다른 세션")).toHaveCount(0);
  revision = 3;
  const resync = page.waitForResponse(
    (response) => new URL(response.url()).pathname === path,
  );
  await emit(page, "resync", revision, { key: session.key, revision });
  await resync;
  await expect.poll(() => reads).toBe(2);
  await expect(partial).toBeVisible();

  revision = 4;
  canonical = "스트리밍 중";
  await emit(page, "session", revision, {
    ...session,
    status: "succeeded",
    updated: 2,
  });
  await expect(history.getByText(canonical, { exact: true })).toBeVisible();
  await expect(partial).toBeHidden();
  await page.getByRole("button", { name: "전체 프로젝트 개요" }).click();
  await expect.poll(queries).toEqual(["multiplex=1"]);
  expect(errors).toEqual([]);
});

test("이전 페이지의 경계를 유지하고 중복 없이 130개 메시지를 읽는다", async ({
  page,
}) => {
  await openFixture(page);
  const all: Message[] = Array.from({ length: 130 }, (_, i) => ({
    id: `msg-${i + 1}`,
    role: i % 2 ? "assistant" : "user",
    text: `메시지 ${i + 1}`,
  }));
  const cursors: string[] = [];
  await page.route("**/messages?*", (route) => {
    const cursor =
      new URL(route.request().url()).searchParams.get("cursor") ?? "";
    cursors.push(cursor);
    const json =
      cursor === "before-71"
        ? { messages: [], older: "before-visible" }
        : cursor === "before-visible"
          ? { messages: all.slice(10, 70), older: "before-11" }
          : cursor === "before-11"
            ? { messages: all.slice(0, 11) }
            : { messages: all.slice(70), older: "before-71" };
    return route.fulfill({
      json: { ...json, epoch: "fixture-provider", revision: cursors.length },
    });
  });
  await page.goto(base);
  await page
    .locator("aside")
    .locator("button.session").filter({ hasText: "대화 검증" })
    .click();
  const history = page.locator(".history");
  await expect(history.getByText("메시지 130", { exact: true })).toBeVisible();
  const older = page.getByRole("button", { name: "이전 메시지 불러오기" });
  const first = page.waitForResponse((response) =>
    response.url().includes("cursor=before-71"),
  );
  await older.click();
  await first;
  await expect(older).toBeEnabled();
  const read = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === path &&
      !response.url().includes("cursor="),
  );
  await emit(page, "resync", 5, { key: session.key, revision: 5 });
  await read;
  await older.click();
  await expect.poll(() => cursors.at(-1)).toBe("before-visible");
  await expect(older).toBeEnabled();
  await older.click();
  await expect(older).toBeHidden();
  expect(cursors).toEqual(["", "before-71", "", "before-visible", "before-11"]);
  await expect(history.getByText("메시지 130", { exact: true })).toBeVisible();
  await history.hover();
  await page.mouse.wheel(0, -50_000);
  await expect(history.getByText("메시지 1", { exact: true })).toBeVisible();
  await page.mouse.wheel(0, 50_000);
  await expect(history.getByText("메시지 130", { exact: true })).toBeVisible();
});

test("수신 확인이 다른 브라우저 탭에서 작성한 다음 메시지 초안을 지우지 않는다", async ({ page, context }) => {
  await openFixture(page);
  let arrived!: () => void;
  const received = new Promise<void>((resolve) => { arrived = resolve; });
  let acknowledge!: () => void;
  const pending = new Promise<void>((resolve) => { acknowledge = resolve; });
  await page.route("**/api/sessions/*/prompt", async (route) => {
    const id = route.request().postDataJSON().requestID;
    arrived();
    await pending;
    await route.fulfill({ json: { requestID: id, status: "accepted" } });
  });
  await page.goto(base);
  await page.locator("aside").locator("button.session").filter({ hasText: "대화 검증" }).click();
  await emit(page, "session", 2, { ...session, status: "idle" });
  await page.getByRole("textbox", { name: "메시지" }).fill("본래 전송");
  await page.getByRole("button", { name: "메시지 보내기" }).click();
  await received;
  const other = await context.newPage();
  await openFixture(other);
  await other.goto(base);
  const input = other.getByRole("textbox", { name: "메시지" });
  await expect(input).toHaveValue("본래 전송");
  await input.fill("두 번째 탭에서 준비한 다음 메시지");
  acknowledge();
  await expect(page.getByRole("textbox", { name: "메시지" })).toHaveValue("");
  await other.reload();
  await expect(input).toHaveValue("두 번째 탭에서 준비한 다음 메시지");
});

test("UTF-8 증분 누락을 스냅샷으로 복구하고 이력 조회 실패 후 최종 본문을 자동 확인한다", async ({ page }) => {
  await openFixture(page);
  let failNext = false;
  let canonical = "";
  let reads = 0;
  let failures = 0;
  await page.route("**/messages?limit=60&timeline=1", (route) => {
    reads++;
    if (failNext) {
      failNext = false;
      failures++;
      return route.fulfill({ status: 503, body: "temporarily unavailable" });
    }
    return route.fulfill({ json: {
      messages: [{ id: "reply", role: "assistant", text: canonical }],
      revision: canonical ? 20 : 1, epoch: "fixture-provider",
    } });
  });
  await page.goto(base);
  await page.locator("aside").locator("button.session").filter({ hasText: "대화 검증" }).click();
  const history = page.locator(".history");
  await expect.poll(() => reads).toBe(1);
  const patch = (revision: number, offset: number, delta: string, truncated = false) =>
    emit(page, "text-delta", revision, { id: "reply", offset, delta, truncated });
  await patch(2, 0, "한");
  await patch(3, 3, "🙂");
  await patch(3, 3, "🙂");
  await expect(history.getByText("한🙂", { exact: true })).toBeVisible();
  // A missing fragment is never appended to an unverified prefix. The
  // replacement SSE subscription triggers a head fetch while awaiting its anchor.
  await patch(5, 11, "!");
  await expect.poll(() => reads).toBeGreaterThan(1);
  await expect(history.getByText("한🙂!", { exact: true })).toHaveCount(0);
  await emit(page, "text", 5, { id: "reply", role: "assistant", text: "한🙂abcd!" });
  await patch(6, 12, "끝", true);
  await expect(history.getByText("한🙂abcd!끝", { exact: true })).toBeVisible();
  await expect(history.getByText(/긴 답변의 앞부분/)).toBeVisible();
  failNext = true;
  canonical = "한🙂abcd!끝 … 복구한 전체 답변";
  await emit(page, "session", 19, { ...session, status: "succeeded", updated: 2 });
  await expect.poll(() => failures).toBe(1);
  await expect(history.getByText(canonical, { exact: true })).toBeVisible();
  await expect(history.getByText(/긴 답변의 앞부분/)).toHaveCount(0);
});
