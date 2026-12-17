import { expect, test, type Page, type Route } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { openPrivateBrowser } from "./private-browser";

// What a browser meets when part of the app is gone or broken, on the real
// bundle and a private instance:
// - a code chunk an update removed: the area that asked for it says so, one
//   automatic reload first, the header and the other areas keep working;
// - a browser whose storage throws on every access: the app still runs, says
//   once that it cannot keep settings, and never reloads by itself;
// - a part that throws while rendering: only its area shows the error, and
//   the session pane and the tool panels recover when the user moves on;
// - a checkpoint restore that left the files mixed: the notice stays above
//   the conversation, survives a reload, and 복원 취소 clears it.

const UPDATED = "앱이 새 버전으로 업데이트되었습니다";
const OFFER = "앱 일부를 불러오지 못했습니다. 새 버전으로 업데이트되었을 수 있습니다.";
const MIXED = "체크포인트 복원이 끝나지 않아 파일이 두 시점의 상태로 섞여 있을 수 있습니다";

// Projects a test registered; unregistered afterwards so that the specs after
// this one in the shared instance find only their own rows in the sidebar.
const registered: { base: string; id: string }[] = [];
test.afterEach(async ({ page }) => {
  for (const p of registered.splice(0)) {
    // A run that just ended can hold the unregistration back for a moment.
    await expect
      .poll(async () => (await page.request.delete(`${p.base}/api/projects/${p.id}`, { headers: { Origin: p.base } })).status(), { timeout: 20000 })
      .toBeLessThan(300);
  }
});

function enabled() {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
}

/** A chunk of the built bundle, answered 404 as a server answers after a deploy removed it. */
async function removeChunk(page: Page, name: string) {
  await page.route(new RegExp(`/assets/${name}-[^/]+\\.js$`), (route) => route.fulfill({ status: 404, body: "" }));
}

/** Counts every load of the page's main document. */
function loads(page: Page) {
  const seen = { count: 0 };
  page.on("load", () => void seen.count++);
  return seen;
}

async function setup(page: Page) {
  const { root, base, post } = await openPrivateBrowser(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const dir = mkdtempSync(join(root, "test-workspaces/faults-"));
  const git = (cwd: string, ...args: string[]) =>
    execFileSync("git", ["-c", "user.name=ez", "-c", "user.email=ez@example.invalid", ...args], { cwd, stdio: "pipe" });
  const projects: Project[] = [];
  // The instance is shared with the specs before this one: the sidebar is
  // filtered to this test's Projects, named with a token of their own.
  const token = `fx${Date.now().toString(36)}`;
  for (const name of [`Atlas API ${token}`, `Mobile Client ${token}`]) {
    const directory = join(dir, name);
    mkdirSync(directory);
    writeFileSync(join(directory, "README.md"), `# ${name}\n`);
    git(directory, "init", "-q", "-b", "main");
    git(directory, "add", ".");
    git(directory, "commit", "-q", "-m", "init");
    projects.push(await post("/api/projects", { directory, trust: true }));
    registered.push({ base, id: projects[projects.length - 1].id });
  }
  const state = async (): Promise<StateSnapshot> => (await page.request.get(base + "/api/state")).json();
  const provider = (await state()).providers[0];
  const create = async (project: number, title: string): Promise<string> =>
    (await post("/api/sessions", {
      project: projects[project].id,
      workspace: projects[project].workspaces[0].id,
      provider: provider.id,
      model: "demo/demo",
      agent: "build",
      title,
    })).key;
  const a = await create(0, "라우트 검토");
  const b = await create(1, "색상 토큰");
  await expect
    .poll(async () => (await state()).sessions.filter((x) => [a, b].includes(x.key)).every((x) => x.attention.known), { timeout: 30000 })
    .toBe(true);
  await page.reload();
  await expect(overviewHeading(page)).toBeVisible();
  const sidebar = page.locator("#left-sidebar");
  const filter = sidebar.getByPlaceholder("프로젝트·세션 필터");
  const row = (key: string) => {
    const found = sidebar.locator(`[data-sidebar-session="${key}"]`).first();
    return {
      click: async () => {
        if ((await filter.inputValue()) !== token) await filter.fill(token);
        await found.click();
      },
    };
  };
  const titles: Record<string, string> = { [a]: "라우트 검토", [b]: "색상 토큰" };
  const openSession = async (key: string) => {
    await row(key).click();
    await expect(page.getByRole("tablist", { name: /세션 탭/ }).locator('[role="tab"][aria-selected="true"]')).toContainText(titles[key]);
    await expect(page.locator("textarea").first()).toBeVisible({ timeout: 15000 });
  };
  return { root, base, post, projects, a, b, sidebar, row, openSession, state };
}

const coreNav = (page: Page) => page.getByRole("navigation", { name: "핵심 보기" });
const overviewHeading = (page: Page) => page.getByRole("heading", { name: "전체 프로젝트", exact: true });

/** The reload banner lies over the header; the user closes it. */
async function closeOffer(page: Page) {
  const offer = page.locator("#ez-code-reload-offer");
  if (await offer.count()) {
    await offer.getByRole("button", { name: "닫기" }).click();
    await expect(offer).toHaveCount(0);
  }
}

/** The header's way out works and leads to a healthy overview. */
async function headerStillWorks(page: Page) {
  await closeOffer(page);
  const out = page.locator("header").getByRole("button", { name: "전체 프로젝트로 이동" });
  await expect(out).toBeVisible();
  // On the overview itself the button has nowhere to go.
  if (await out.isEnabled()) await out.click();
  await expect(overviewHeading(page)).toBeVisible();
  await expect(coreNav(page)).toBeVisible();
}

test("사라진 코드 조각: 요청한 영역만 안내하고, 한 번만 자동으로 새로고침하며, 헤더와 다른 영역은 동작한다", async ({ page }) => {
  enabled();
  test.setTimeout(180000);
  await page.emulateMedia({ colorScheme: "dark" });
  const s = await setup(page);
  const loaded = loads(page);
  for (const chunk of ["UsageView", "SchedulesView", "DiagnosticsView", "ProviderManagerView", "GitPanel"]) await removeChunk(page, chunk);

  // The first missing chunk reloads the page once, by itself.
  const before = loaded.count;
  await coreNav(page).getByRole("button", { name: "사용량", exact: true }).click();
  await expect.poll(() => loaded.count, { timeout: 15000 }).toBe(before + 1);
  await expect(coreNav(page)).toBeVisible({ timeout: 15000 });
  // After it the same chunk is still gone: no second reload, the area and a banner say why.
  const areas: [string, () => Promise<void>][] = [
    ["사용량", () => coreNav(page).getByRole("button", { name: "사용량", exact: true }).click()],
    ["예약", () => coreNav(page).getByRole("button", { name: "예약", exact: true }).click()],
    ["진단", () => coreNav(page).getByRole("button", { name: "진단", exact: true }).click()],
    ["Provider 관리", async () => {
      await page.locator("header").getByRole("button", { name: "설정", exact: true }).click();
      await page.getByRole("button", { name: /OpenCode Provider 관리/ }).click();
    }],
  ];
  for (const [label, open] of areas) {
    await headerStillWorks(page);
    await open();
    const notice = page.getByRole("alert").filter({ hasText: UPDATED });
    await expect(notice, label).toHaveCount(1);
    await expect(notice.getByRole("button", { name: "다시 시도" })).toHaveCount(0);
    await expect(page.locator("#ez-code-reload-offer")).toContainText(OFFER);
    await expect(s.sidebar).toBeVisible();
  }
  // A tool panel: only its place in the tools says so; the conversation stays.
  await closeOffer(page);
  await s.openSession(s.a);
  if ((await page.getByRole("button", { name: "우측 도구" }).getAttribute("aria-pressed")) !== "true") {
    await page.getByRole("button", { name: "우측 도구" }).click();
  }
  const tools = page.getByRole("tablist", { name: "워크스페이스 도구" });
  await tools.getByRole("tab", { name: "Git", exact: true }).click();
  await expect(page.getByRole("alert").filter({ hasText: UPDATED })).toHaveCount(1);
  await expect(page.locator("textarea").first()).toBeVisible();
  await tools.getByRole("tab", { name: "파일", exact: true }).click();
  await expect(page.getByRole("alert").filter({ hasText: UPDATED })).toHaveCount(0);
  await expect(page.getByText("README.md", { exact: true }).first()).toBeVisible({ timeout: 15000 });
  await headerStillWorks(page);
  expect(loaded.count).toBe(before + 1);
});

test("저장소가 막힌 브라우저: 앱이 뜨고 동작하며, 설정을 저장하지 못한다고 한 번 알리고, 사라진 코드 조각에도 스스로 새로고침하지 않는다", async ({ page }) => {
  enabled();
  test.setTimeout(150000);
  // Blocked site data: reading the property itself throws, as Safari and Chromium do.
  // Each time the warning appears is counted, however briefly it stays.
  await page.addInitScript(() => {
    const w = window as unknown as { unsavedWarnings: number };
    w.unsavedWarnings = 0;
    new MutationObserver((records) => {
      for (const r of records) {
        for (const n of r.addedNodes) {
          if (n instanceof HTMLElement && n.textContent?.includes("화면 설정을 저장하지 못했습니다")) w.unsavedWarnings++;
        }
      }
    }).observe(document, { childList: true, subtree: true });
    for (const area of ["localStorage", "sessionStorage"]) {
      Object.defineProperty(window, area, {
        configurable: true,
        get() {
          throw new DOMException("The operation is insecure.", "SecurityError");
        },
      });
    }
  });
  await page.emulateMedia({ colorScheme: "dark" });
  const s = await setup(page);
  const loaded = loads(page);
  await expect(page.evaluate(() => { try { return typeof window.localStorage; } catch { return "blocked"; } })).resolves.toBe("blocked");

  // Screens that store a setting: each works, and the failure to keep them is said once.
  await coreNav(page).getByRole("button", { name: "예약", exact: true }).click();
  await expect(page.getByRole("heading", { name: "예약", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "좌측 사이드바 전환" }).click();
  await page.getByRole("button", { name: "좌측 사이드바 전환" }).click();
  await headerStillWorks(page);
  await s.openSession(s.a);
  await s.openSession(s.b);
  const warnings = () => page.evaluate(() => (window as unknown as { unsavedWarnings: number }).unsavedWarnings);
  await expect.poll(warnings).toBe(1);

  // Nothing to remember the reload in: it is offered, never done.
  await removeChunk(page, "UsageView");
  const before = loaded.count;
  await coreNav(page).getByRole("button", { name: "사용량", exact: true }).click();
  await expect(page.getByRole("alert").filter({ hasText: UPDATED })).toHaveCount(1);
  await expect(page.locator("#ez-code-reload-offer")).toContainText(OFFER);
  await page.waitForTimeout(1500);
  expect(loaded.count).toBe(before);
  await headerStillWorks(page);
  expect(await warnings()).toBe(1);
});

test("렌더 중 오류: 세션 화면과 도구 패널은 그 자리에만 오류를 보이고, 다른 세션·작업 경로로 옮기면 풀린다", async ({ page }) => {
  enabled();
  test.setTimeout(180000);
  await page.emulateMedia({ colorScheme: "dark" });
  const s = await setup(page);
  const ws = s.projects.map((p) => p.workspaces[0].id);

  // A tool panel: Git status of the wrong shape breaks the Git panel of workspace 0.
  // It is in place from the start: the status read once is shared by every view of the workspace.
  const gitOf0 = (url: URL) => url.pathname === `/api/workspaces/${encodeURIComponent(ws[0])}/git`;
  const brokenGit = async (route: Route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    return route.fulfill({ response: res, json: { ...(await res.json()), commits: "init" } });
  };
  await page.route(gitOf0, brokenGit);

  // The session pane: a checkpoint list of the wrong shape breaks session A's render.
  const listOfA = (url: URL) => url.pathname === `/api/sessions/${encodeURIComponent(s.a)}/checkpoints`;
  const brokenList = async (route: Route) => {
    if (route.request().method() !== "GET") return route.fallback();
    return route.fulfill({ json: { checkpoints: 7 } });
  };
  await page.route(listOfA, brokenList);
  await s.row(s.a).click();
  const sessionCrash = page.getByRole("alert").filter({ hasText: "세션 렌더링 중 오류가 발생했습니다" });
  await expect(sessionCrash).toBeVisible({ timeout: 20000 });
  await expect(sessionCrash.getByRole("button", { name: "다시 시도" })).toBeVisible();
  await expect(s.sidebar).toBeVisible();
  await expect(page.locator("header").getByRole("button", { name: "전체 프로젝트로 이동" })).toBeVisible();
  // The crash belongs to A: B opens clean, and A opens clean once its data is.
  await s.openSession(s.b);
  await expect(sessionCrash).toHaveCount(0);
  await page.unroute(listOfA, brokenList);
  await s.openSession(s.a);
  await expect(sessionCrash).toHaveCount(0);

  if ((await page.getByRole("button", { name: "우측 도구" }).getAttribute("aria-pressed")) !== "true") {
    await page.getByRole("button", { name: "우측 도구" }).click();
  }
  await page.getByRole("tablist", { name: "워크스페이스 도구" }).getByRole("tab", { name: "Git", exact: true }).click();
  const gitCrash = page.getByRole("alert").filter({ hasText: "Git 렌더링 중 오류가 발생했습니다" });
  await expect(gitCrash).toBeVisible({ timeout: 20000 });
  await expect(page.locator("textarea").first()).toBeVisible();
  // Another workspace's tools reset the boundary: its Git panel draws.
  await page.unroute(gitOf0, brokenGit);
  await s.openSession(s.b);
  await expect(gitCrash).toHaveCount(0);
  await expect(page.getByText("최근 커밋", { exact: true })).toBeVisible({ timeout: 15000 });
});

test("체크포인트 복원 실패: 파일이 두 시점으로 섞이면 안내가 대화 위에 남고, 새로고침 뒤에도 보이며, 복원 취소로 사라진다", async ({ page }) => {
  enabled();
  test.setTimeout(180000);
  await page.emulateMedia({ colorScheme: "dark" });
  const s = await setup(page);
  // Through the composer: a prompt sent with its request ID records the turn's checkpoint.
  await s.openSession(s.a);
  await page.locator("textarea").first().fill("README를 정리해 줘");
  await page.keyboard.press("Enter");
  await expect(page.getByText("로컬 모델 응답을 완료했습니다", { exact: false })).toBeVisible({ timeout: 30000 });
  const restore = page.getByRole("button", { name: "이전으로 복원" }).first();
  await expect(restore).toBeVisible({ timeout: 30000 });

  // The Daemon's answer to a restore that stopped part-way and could not be
  // put back (internal/ade/checkpoints.go), and its checkpoint list after it.
  const undo = "cp-pre-restore";
  const message = "체크포인트 복원이 실패했고 작업 트리를 되돌리지 못했습니다. 복원 취소로 복원 전 상태를 되찾을 수 있습니다.";
  let failed = false;
  let undone = false;
  const base = `/api/sessions/${encodeURIComponent(s.a)}/checkpoints`;
  await page.route((url) => url.pathname.startsWith(base), async (route) => {
    const url = new URL(route.request().url());
    if (route.request().method() === "POST" && url.pathname === `${base}/${undo}/restore`) {
      undone = true;
      failed = false;
      return route.fulfill({ json: {} });
    }
    if (route.request().method() === "POST" && url.pathname.endsWith("/restore")) {
      failed = true;
      return route.fulfill({ status: 409, json: { message, mixed: true, undo } });
    }
    if (route.request().method() === "GET" && url.pathname === base) {
      const res = await route.fetch();
      const body = await res.json();
      return route.fulfill({ response: res, json: failed ? { ...body, restoreFailure: { message, undo } } : body });
    }
    return route.fallback();
  });

  await restore.click();
  await page.getByRole("button", { name: "이 시점으로 복원" }).click();
  const notice = page.getByRole("alert").filter({ hasText: MIXED });
  await expect(notice).toBeVisible();
  await expect(notice).toContainText(message);
  await expect(notice.getByRole("button", { name: "복원 취소" })).toBeEnabled();
  // The toast is not the 6-second kind: it is there until closed.
  const toast = page.getByText("체크포인트 복원 실패", { exact: true });
  await expect(toast).toBeVisible();
  await page.waitForTimeout(7000);
  await expect(toast).toBeVisible();

  // The Daemon's record brings the notice back after a reload.
  await page.reload();
  await expect(notice).toBeVisible({ timeout: 20000 });
  await notice.getByRole("button", { name: "복원 취소" }).click();
  await expect.poll(() => undone).toBe(true);
  await expect(notice).toHaveCount(0);
  await expect(page.getByText("복원을 취소했습니다", { exact: true })).toBeVisible();
});
