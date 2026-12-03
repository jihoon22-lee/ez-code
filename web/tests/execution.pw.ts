import { expect, test } from "@playwright/test";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import type { Snapshot } from "../src/state";

const instance = process.env.EZ_CODE_INSTANCE_ROOT;
if (!instance || realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev"))
  throw new Error("Run make smoke to use an isolated instance");
const access = JSON.parse(readFileSync(join(instance, "access.json"), "utf8"));
if (access.Public) throw new Error("Execution tests require a local-only instance");
const base = "http://localhost:" + access.Local;

test("전체 작업에서 세션을 열고 타임라인의 오래된 응답을 무시한다", async ({ page }) => {
  const observed = 1715100000000;
  const snapshot: Snapshot = {
    epoch: "test-daemon",
    revision: 1,
    cloneRoot: "/fixtures",
    providers: [{
      id: "opencode",
      name: "OpenCode",
      version: "2.4.3",
      agents: ["build"],
      models: ["test-model"],
      health: { api: true, stream: true, process: true },
      lifecycle: "running",
      epoch: "test-provider",
    }],
    projects: ["Alpha", "Beta"].map((name) => ({
      id: name.toLowerCase(),
      name,
      directory: "/fixtures/" + name,
      workspaces: [{ id: name, directory: "/fixtures/" + name, host: "local" }],
    })),
    sessions: ["Alpha", "Beta"].map((name) => ({
      key: "opencode:" + name,
      workspace: name,
      project: name.toLowerCase(),
      attention: { known: true, permissions: 0, questions: 0 },
      native: name,
      title: name + " 세션",
      provider: "opencode",
      agent: "build",
      model: "test-model",
      status: "idle",
      updated: observed,
    })),
  };
  const items = snapshot.sessions.map((session) => ({
    id: "run-1",
    kind: "run",
    status: "running",
    title: session.project + " 실행",
    source: "session.status",
    observed,
    session: session.key,
    project: session.project,
    provider: session.provider,
    epoch: "test-provider",
  }));
  await page.addInitScript(() => {
    window.EventSource = class extends EventTarget {
      onopen?: (event: Event) => void;
      constructor() {
        super();
        window.addEventListener("fixture:execution", this.forward);
      }
      forward = (event: Event) => {
        const { type, data } = (event as CustomEvent).detail;
        if (type === "open") this.onopen?.(new Event(type));
        this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) }));
      };
      close() {
        window.removeEventListener("fixture:execution", this.forward);
      }
    } as unknown as typeof EventSource;
  });
  const emit = (type: string, data?: unknown) => page.evaluate(
    (detail) => window.dispatchEvent(new CustomEvent("fixture:execution", { detail })),
    { type, data },
  );
  let olderPageRequests = 0;
  await page.route("**/api/**", (route) => {
    const url = new URL(route.request().url());
    const path = decodeURIComponent(url.pathname);
    if (path === "/api/state") return route.fulfill({ json: snapshot });
    if (path === "/api/tasks") {
      const offset = url.searchParams.get("offset");
      if (offset === "50") {
        olderPageRequests++;
        return route.fulfill({ json: {
          items: [{ ...items[0], status: "unknown", title: "이전 실행" }],
          revision: olderPageRequests,
          total: 51,
        } });
      }
      return route.fulfill({ json: {
        items: [...items, ...Array.from({ length: 48 }, (_, index) => ({
          ...items[0], id: `older-${index}`, title: `이전 작업 ${index + 1}`,
        }))],
        revision: 1,
        total: 51,
        nextOffset: 50,
      } });
    }
    if (path.endsWith("/messages"))
      return route.fulfill({ json: { messages: [], revision: 1, epoch: snapshot.providers[0].epoch } });
    return route.fulfill({ status: 404 });
  });
  let detailRequests = 0;
  let releaseOldResponse!: () => void;
  const oldResponse = new Promise<void>((resolve) => { releaseOldResponse = resolve; });
  await page.route("**/api/sessions/*/execution", async (route) => {
    const path = decodeURIComponent(new URL(route.request().url()).pathname);
    expect(path).toBe("/api/sessions/opencode:Beta/execution");
    const request = ++detailRequests;
    if (request === 2) await oldResponse;
    const run = {
      ...items[1],
      title: request === 2 ? "늦은 응답" : items[1].title,
      status: request === 1 ? "running" : "interrupted",
      phase: "text",
      phaseSource: "sse.session.text.delta",
      phaseObserved: observed + 1000,
    };
    const tool = {
      ...run, id: "tool-1", parent: run.id, kind: "tool", status: "failed", title: "도구 실행", source: "message.part.updated",
    };
    return route.fulfill({ json: { items: request === 1 ? [run] : [run, tool], revision: request } });
  });

  await page.goto(base);
  await page.getByText("실행 및 위임 기록", { exact: true }).click();
  const tasks = page.getByRole("region", { name: "전체 작업" });
  await expect(tasks.getByText("alpha 실행")).toBeVisible();
  await expect(tasks.getByText("beta 실행")).toBeVisible();
  await expect(tasks.locator("time").first()).toHaveAttribute("datetime", new Date(observed).toISOString());
  await expect(tasks.getByText("session.status").first()).toBeVisible();
  await tasks.getByRole("button", { name: "다음" }).click();
  await expect(tasks.getByText("이전 실행")).toBeVisible();
  await expect(tasks.getByText("결과 확인 불가")).toBeVisible();
  await emit("snapshot", snapshot);
  await expect.poll(() => olderPageRequests).toBe(2);
  await expect(tasks.getByText("이전 실행")).toBeVisible();
  await tasks.getByRole("button", { name: "이전" }).click();
  await tasks.getByRole("button", { name: "Beta 세션 열기" }).click();
  await expect(page.getByRole("heading", { name: "Beta 세션" })).toBeVisible();
  await expect(page.locator(".session-group[data-current=true]")).toContainText(/beta/i);
  await page.locator(".session-details > summary").click();
  const timeline = page.locator(".execution-timeline");
  await timeline.getByText("실행 타임라인").click();
  await expect(timeline.getByText("실행 중", { exact: true })).toBeVisible();
  await expect(timeline.getByText("관측된 구간 텍스트 응답")).toBeVisible();
  await expect(timeline.getByText("sse.session.text.delta")).toBeVisible();
  await emit("execution", { session: "opencode:Alpha" });
  await emit("execution", { session: "opencode:Beta" });
  await expect.poll(() => detailRequests).toBe(2);
  await timeline.evaluate((node) => {
    node.setAttribute("data-stale-visible", "false");
    new MutationObserver(() => {
      if (node.textContent?.includes("늦은 응답"))
        node.setAttribute("data-stale-visible", "true");
    }).observe(node, { childList: true, characterData: true, subtree: true });
  });
  await emit("execution", { session: "opencode:Beta" });
  releaseOldResponse();
  await expect(timeline.getByText("중단", { exact: true })).toBeVisible();
  await expect(timeline.getByText("실패", { exact: true })).toBeVisible();
  await expect(timeline.getByText("상위 실행 beta 실행")).toBeVisible();
  await expect(timeline).toHaveAttribute("data-stale-visible", "false");
  await emit("snapshot", snapshot);
  await expect.poll(() => detailRequests).toBe(4);
  await emit("open");
  await expect.poll(() => detailRequests).toBe(5);
  await page.getByRole("button", { name: "전체 프로젝트 개요" }).click();
  await page.getByText("실행 및 위임 기록", { exact: true }).click();
  await expect(tasks.getByRole("button", { name: "Alpha 세션 열기" }).first()).toBeVisible();
  await expect(timeline).toBeHidden();
});

test("분할 보기에서 팔레트가 찾은 오래된 작업의 세션·실행 세대·행까지 이동한다", async ({ page }) => {
  const { installBrowserOnlyFixture } = await import("./performance-fixture");
  await installBrowserOnlyFixture(page);
  const session = "perf-session-0";
  const olderTask = {
    id: "shared-task", kind: "tool", status: "succeeded", title: "과거 검토",
    source: "fixture", observed: 1, epoch: "retired-epoch", session,
    project: "perf-project", provider: "provider-fixture",
  };
  await page.route("**/api/search?*", route => {
    const q = new URL(route.request().url()).searchParams.get("q");
    return q === "과거 검토" || q === "만료 기록"
      ? route.fulfill({ json: { items: [{ ...olderTask, kind: "task",
          title: q, epoch: q === "과거 검토" ? olderTask.epoch : "unavailable" }] } })
      : route.fallback();
  });
  await page.route("**/api/sessions/*/execution", route => {
    const key = new URL(route.request().url()).pathname.split("/")[3];
    const rows = Array.from({ length: 60 }, (_, i) => ({
      ...olderTask, id: "task-" + i, epoch: "fixture-epoch", session: key, title: "작업 " + i,
    }));
    return route.fulfill({ json: { revision: 2, items: [...rows,
      { ...olderTask, epoch: "fixture-epoch", session: key, title: "다른 세대" },
      { ...olderTask, session: key },
    ] } });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(base);
  await expect(page.getByRole("button", { name: "명령 팔레트" })).toBeVisible();
  const select = async (q: string) => {
    await page.keyboard.press("Control+k");
    const dialog = page.getByRole("dialog", { name: "명령 팔레트" });
    await dialog.getByRole("combobox").fill(q);
    await dialog.getByRole("option").filter({ hasText: q }).first().click();
  };
  await select("Perf session 0");
  await select("Perf session 1");
  await page.getByRole("button", { name: "분할 보기", exact: true }).click();
  await select("과거 검토");
  const pane = page.locator('[data-session-key="perf-session-0"]');
  const row = pane.locator('[aria-current="true"]').filter({ hasText: "과거 검토" });
  await expect(row).toBeFocused();
  await expect(row).toBeInViewport();
  await expect(pane.locator(".execution-timeline-content")).not.toHaveJSProperty("scrollTop", 0);
  await expect(page.locator('[data-session-key="perf-session-1"] .execution-timeline')).not.toHaveAttribute("open", "");
  await page.setViewportSize({ width: 390, height: 844 });
  await select("만료 기록");
  await expect(pane.getByText("선택한 작업이 현재 세션 기록에 없습니다.")).toBeVisible();
  await expect(pane.locator(".execution-item[aria-current]")).toHaveCount(0);
});
