import { expect, test, type Locator, type Route } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { registeredProviders } from "./private-browser";
import { sessionMenu } from "./session-page";
import { openSettings } from "./settings-page";
import { endSearch, searchList } from "./sidebar-page";

test("v0.4.0 3-pane cockpit handles multi-project dual-V2 sessions, files, Git, and mobile views", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(150000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  if (root === join(homedir(), ".local/share/ez-code-dev") || access.Public !== 0) {
    throw new Error("A private loopback test instance is required");
  }
  const base = "http://localhost:" + access.Local;
  const headers = { Origin: base };
  const dir = mkdtempSync(join(root, "test-workspaces/shell-"));
  const screenshots = process.env.EZ_SHELL_SCREENSHOTS;

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(base);
  await page.locator("#pair-code").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();

  const projects: Project[] = [];
  const names = ["Atlas API", "Mobile Client", "Design System"];
  for (const name of names) {
    const directory = join(dir, name);
    mkdirSync(directory);
    if (projects.length < 2) {
      const git = (...args: string[]) =>
        execFileSync(
          "git",
          ["-C", directory, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", ...args],
          { env: { PATH: "/usr/bin:/bin", GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: "/dev/null" } },
        );
      git("init", "-q", "-b", "main", "--template=");
      writeFileSync(join(directory, "routes.ts"), 'export const routes = ["/projects"];\n');
      git("add", "routes.ts");
      git("commit", "-qm", "Initial routes");
      writeFileSync(join(directory, "routes.ts"), 'export const routes = ["/projects", "/sessions"];\n');
    }
    const response = await page.request.post(base + "/api/projects", { headers, data: { directory, trust: true } });
    expect(response.ok()).toBeTruthy();
    projects.push(await response.json());
  }

  const snapshot = async (): Promise<StateSnapshot> => (await page.request.get(base + "/api/state")).json();
  const providers = (await snapshot()).providers.sort((a, b) =>
    a.version.localeCompare(b.version, undefined, { numeric: true }),
  );
  expect(providers).toHaveLength(registeredProviders(root));

  if (screenshots) {
    mkdirSync(screenshots, { recursive: true });
    await page.screenshot({ path: join(screenshots, "desktop-overview.png") });
  }

  // Create two sessions across both OpenCode V2 providers
  const createSess = async (projectIdx: number, providerIdx: number, title: string) => {
    const res = await page.request.post(base + "/api/sessions", {
      headers,
      data: {
        project: projects[projectIdx].id,
        workspace: projects[projectIdx].workspaces[0].id,
        provider: providers[providerIdx].id,
        model: "demo/demo",
        agent: "build",
        title,
      },
    });
    expect(res.ok()).toBeTruthy();
    return (await res.json()) as { key: string };
  };

  const s1 = await createSess(0, 0, "세션 라우트 검토");
  const s2 = await createSess(1, 1, "모바일 탐색 개선");

  // Other live specs have already registered projects in this private
  // instance. Find each row through the sidebar even when it is virtualized.
  const selectFromSidebar = async (key: string, title: string) => {
    await searchList(page, title);
    await page.locator(`[data-sidebar-session="${key}"]`).getByText(title, { exact: true }).click();
    await endSearch(page);
  };
  await selectFromSidebar(s1.key, "세션 라우트 검토");
  await expect(page.locator(`[data-session-key="${s1.key}"]`)).toBeVisible();

  // Open Git diff in Right Sidebar (v0.6.0 starts collapsed on desktop until toggled)
  const rightPane = page.locator('[id="right-sidebar"]');
  if (!(await rightPane.isVisible())) {
    await page.getByRole("button", { name: "우측 도구", exact: true }).click();
  }
  await rightPane.getByRole("tab", { name: "변경", exact: true }).click();
  await expect(rightPane.getByText("routes.ts")).toBeVisible();

  if (screenshots) {
    await page.screenshot({ path: join(screenshots, "desktop-session-git.png") });
  }

  await rightPane.getByTitle("스테이징", { exact: true }).click();
  await expect(rightPane.getByText("스테이징됨 (1)")).toBeVisible();
  await rightPane.getByRole("tab", { name: "GitHub", exact: true }).click();
  await expect(rightPane.getByText(/GitHub origin이 설정되어 있지 않습니다/)).toBeVisible();

  const source = page.locator(`[data-session-key="${s1.key}"]`);
  await sessionMenu(source, "협업", "세션 이어가기");
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("button", { name: /Worktree 병렬 작업/ }).click();
  await dialog.getByPlaceholder("feat/my-experiment").fill("feat/review-scope");
  const childResponse = page.waitForResponse(r => new URL(r.url()).pathname === "/api/sessions" && r.request().method() === "POST");
  await dialog.getByRole("button", { name: "초안 열기" }).click();
  const created = await (await childResponse).json();
  const { session: child } = await (await page.request.get(base + "/api/sessions/" + created.key)).json();
  expect(child.project).toBe(projects[0].id);
  expect(child.workspace).not.toBe(projects[0].workspaces[0].id);
  await expect(page.locator(`[data-session-key="${child.key}"]`)).toBeVisible();
  await rightPane.getByRole("tab", { name: "파일", exact: true }).click();
  await rightPane.getByRole("button", { name: "routes.ts", exact: true }).click();
  await expect(rightPane.locator(".cm-content")).not.toContainText("/sessions");
  const quote = rightPane.getByTitle("선택한 코드 범위 또는 파일 참조를 채팅에 삽입");
  await expect(quote).toBeVisible();
  await rightPane.getByRole("combobox").first().selectOption(projects[0].workspaces[0].id);
  await rightPane.getByRole("button", { name: "routes.ts", exact: true }).click();
  await expect(rightPane.locator(".cm-content")).toContainText("/sessions");
  await expect(quote).toBeHidden();

  // Open second session and verify tab bar appears
  await selectFromSidebar(s2.key, "모바일 탐색 개선");
  await expect(page.locator(`[data-session-key="${s2.key}"]`)).toBeVisible();

  await page.reload();
  await expect(page.locator(`[data-session-key="${s2.key}"]`)).toBeVisible();
  // Verify mobile viewport slide-over drawer and tools sheet
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션" }).click();
  await expect(page.getByText("프로젝트와 세션")).toBeVisible();
  if (screenshots) {
    await page.screenshot({ path: join(screenshots, "mobile-drawer.png") });
  }
  await page.getByRole("button", { name: "사이드바 닫기" }).click();
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경" }).click();
  await page.getByRole("button", { name: "우측 도구 닫기" }).click();
  await expect(page.locator(`[data-session-key="${s2.key}"] textarea`)).toBeVisible();

  await sessionMenu(page.locator(`[data-session-key="${s2.key}"]`), "협업", "Git 변경 리뷰");
  const reviewRequest = page.waitForResponse(r => new URL(r.url()).pathname === "/api/sessions" && r.request().method() === "POST");
  await dialog.getByRole("button", { name: "지금 전송" }).click();
  const review = await (await reviewRequest).json();
  expect(review.readOnlyReview).toBe(true);
  const reviewPane = page.locator(`[data-session-key="${review.key}"]`);
  await expect(reviewPane.getByText("읽기 전용 리뷰", { exact: true })).toBeVisible();
  await reviewPane.getByRole("button", { name: "메시지에 추가" }).click();
  await expect(page.locator('[data-menu-id="attach"]')).toBeDisabled();
  await expect(page.locator('[data-menu-id="attach"]')).toContainText("읽기 전용 리뷰에서는 파일을 첨부할 수 없습니다.");
  await page.keyboard.press("Escape");
  if (screenshots) await page.screenshot({ path: join(screenshots, "mobile-read-only-review.png") });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.reload();
  await expect(reviewPane.getByText("읽기 전용 리뷰", { exact: true })).toBeVisible();
  if (screenshots) await page.screenshot({ path: join(screenshots, "desktop-read-only-review.png") });

  // Phone and boundary checks. Their frames go beside the review's others.
  const shot4 = async (name: string, target?: Locator) => {
    if (!screenshots) return;
    const path = join(screenshots, `${name}.png`);
    if (target) await target.screenshot({ path, animations: "disabled" });
    else await page.screenshot({ path, animations: "disabled" });
  };
  const nav = page.getByRole("navigation", { name: "모바일 하단 탐색" });
  const overviewHeading = page.getByRole("heading", { name: "전체 프로젝트", exact: true });
  /** The control under a point, as the button it belongs to (or the element itself). */
  const hitAt = (x: number, y: number) =>
    page.evaluate(([px, py]) => {
      const el = document.elementFromPoint(px, py);
      const b = el?.closest("button") ?? el;
      return b ? (b.getAttribute("aria-label") ?? b.textContent ?? "").trim() : "";
    }, [x, y] as const);
  /** A small control answers a touch anywhere in the 44x44 square around its centre (the part of it on screen). */
  const expectTouchArea = async (control: Locator, name: string) => {
    // A dialog scales in: measure and touch once its opening animation has ended.
    await page.evaluate(() =>
      Promise.all(
        document
          .getAnimations()
          .filter((a) => a.effect?.getComputedTiming().iterations !== Infinity)
          .map((a) => a.finished.catch(() => {})),
      ),
    );
    const box = (await control.boundingBox())!;
    const view = page.viewportSize()!;
    const [cx, cy] = [box.x + box.width / 2, box.y + box.height / 2];
    for (const [dx, dy] of [[-20, 0], [20, 0], [0, -20], [0, 20]]) {
      const [x, y] = [Math.min(Math.max(cx + dx, 0), view.width - 1), Math.min(Math.max(cy + dy, 0), view.height - 1)];
      expect(await hitAt(x, y), `${name}: a touch ${dx},${dy} px from the centre reaches it`).toBe(name);
    }
  };

  // Desktop keeps its density: a header icon button is drawn and hit at its own small size.
  const leftToggle = page.getByRole("button", { name: "좌측 사이드바 전환" });
  const toggleBox = (await leftToggle.boundingBox())!;
  expect(toggleBox.width).toBeLessThanOrEqual(32);
  expect(toggleBox.height).toBeLessThanOrEqual(32);
  expect(await hitAt(toggleBox.x + toggleBox.width / 2 + 20, toggleBox.y + toggleBox.height / 2)).not.toBe("좌측 사이드바 전환");

  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(base + "/?session=" + encodeURIComponent(s2.key));
  const pane2 = page.locator(`[data-session-key="${s2.key}"]`);
  await expect(pane2.locator("textarea")).toBeVisible();

  // The drawer is a dialog: focus moves in, Escape closes it, focus goes back to the tab that opened it.
  const sessionsTab = nav.getByRole("button", { name: "세션" });
  await sessionsTab.click();
  const drawer = page.getByRole("dialog", { name: "프로젝트와 세션" });
  await expect(drawer).toBeVisible();
  await expect(drawer).toHaveAttribute("aria-modal", "true");
  await expect(drawer).toBeFocused();
  // The drawer's close button and the icon buttons in it take a touch in 44x44 although drawn smaller.
  const drawerClose = drawer.getByRole("button", { name: "사이드바 닫기" });
  expect((await drawerClose.boundingBox())!.width).toBeLessThan(44);
  await expectTouchArea(drawerClose, "사이드바 닫기");
  await shot4("mobile-drawer-dialog");
  // Escape that closes a menu opened in the drawer leaves the drawer open.
  await searchList(drawer, "Atlas API");
  await drawer.getByRole("button", { name: "Atlas API 메뉴" }).first().click();
  await expect(page.getByRole("menu")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
  await endSearch(drawer);
  await expect(drawer).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(drawer).toHaveCount(0);
  await expect(sessionsTab).toBeFocused();

  // The tools sheet likewise; closed it stays mounted but hidden and inert, and the conversation is back.
  const changesTab = nav.getByRole("button", { name: "변경" });
  await changesTab.click();
  const sheet = page.getByRole("dialog", { name: "작업 경로 도구" });
  await expect(sheet).toBeVisible();
  await expect(sheet).toHaveAttribute("aria-modal", "true");
  await expect(sheet).toBeFocused();
  await expect(sheet).not.toHaveAttribute("inert");
  await expectTouchArea(sheet.getByRole("button", { name: "우측 도구 닫기" }), "우측 도구 닫기");
  await shot4("mobile-tools-sheet-dialog");
  await page.keyboard.press("Escape");
  await expect(sheet).toBeHidden();
  const sheetBox = page.locator('[role="dialog"][aria-label="작업 경로 도구"]');
  await expect(sheetBox).toHaveCount(1);
  await expect(sheetBox).toHaveAttribute("inert", "");
  await expect(changesTab).toBeFocused();
  await expect(pane2.locator("textarea")).toBeVisible();

  // A Modal's close button takes a touch in 44x44 as well.
  await (await openSettings(page, "에이전트")).getByRole("button", { name: /^프롬프트 스니펫/ }).click();
  const snippets = page.getByRole("dialog");
  await expect(snippets).toBeVisible();
  await expectTouchArea(snippets.getByRole("button", { name: "닫기", exact: true }), "닫기");
  await page.keyboard.press("Escape");
  await expect(snippets).toHaveCount(0);
  await nav.getByRole("button", { name: "대화" }).click();
  await expect(pane2.locator("textarea")).toBeVisible();

  // A failed send's toast clears the bottom tab bar and the composer on a phone.
  const refuse = (route: Route) =>
    route.request().method() === "POST"
      ? route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "테스트가 거절한 전송" }) })
      : route.fallback();
  const promptURL = (url: URL) => /^\/api\/sessions\/[^/]+\/prompt$/.test(url.pathname);
  await page.route(promptURL, refuse);
  const disjoint = (a: { x: number; y: number; width: number; height: number }, b: typeof a) =>
    a.x + a.width <= b.x || b.x + b.width <= a.x || a.y + a.height <= b.y || b.y + b.height <= a.y;
  const toastHost = page.locator("[data-toast-host]");
  try {
    await pane2.locator("textarea").fill("보내지 않을 메시지");
    await pane2.getByRole("button", { name: "메시지 보내기" }).click();
    const failed = toastHost.getByText("전송 실패", { exact: true });
    await expect(failed).toBeVisible();
    const toastBox = (await toastHost.boundingBox())!;
    expect(disjoint(toastBox, (await nav.boundingBox())!), "the toast is clear of the bottom tab bar").toBe(true);
    expect(disjoint(toastBox, (await pane2.locator("textarea").boundingBox())!), "the toast is clear of the composer's text").toBe(true);
    expect(disjoint(toastBox, (await pane2.getByRole("button", { name: "메시지 보내기" }).boundingBox())!), "the toast is clear of the send button").toBe(true);
    expect(toastBox.y + toastBox.height).toBeLessThanOrEqual(844);
    await shot4("mobile-send-failed-toast");
    // From the desktop width up the toasts stay in the bottom right corner.
    await page.setViewportSize({ width: 1440, height: 900 });
    // Its gaps to the right and bottom edges are 1rem, as before.
    const rem = await page.evaluate(() => parseFloat(getComputedStyle(document.documentElement).fontSize));
    await expect(async () => {
      const b = (await toastHost.boundingBox())!;
      expect(Math.round(1440 - (b.x + b.width))).toBe(Math.round(rem));
      expect(Math.round(900 - (b.y + b.height))).toBe(Math.round(rem));
    }).toPass({ timeout: 4000 });
    await shot4("desktop-send-failed-toast");
  } finally {
    await page.unroute(promptURL, refuse);
  }
  for (const close of await page.getByRole("button", { name: "알림 닫기" }).all()) await close.click().catch(() => {});
  await pane2.locator("textarea").fill("");

  // A crash in a view outside the conversation stays in that view: the header and the sidebar
  // keep working, and "전체 프로젝트" leads out of it. A Diagnostics answer of the wrong shape breaks its render.
  const broken = async (route: Route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    return route.fulfill({ response: res, json: { ...(await res.json()), providers: 7 } });
  };
  const diagnosticsURL = (url: URL) => url.pathname === "/api/diagnostics";
  await page.route(diagnosticsURL, broken);
  try {
    for (const [size, label] of [
      [{ width: 1440, height: 900 }, "desktop"],
      [{ width: 390, height: 844 }, "mobile"],
    ] as const) {
      await page.setViewportSize(size);
      await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
      await expect(overviewHeading).toBeVisible();
      if (label === "mobile") await nav.getByRole("button", { name: "세션" }).click();
      else if (!(await page.locator("#left-sidebar").isVisible())) await page.getByRole("button", { name: "좌측 사이드바 전환" }).click();
      const side = label === "mobile" ? page.getByRole("dialog", { name: "프로젝트와 세션" }) : page.locator("#left-sidebar");
      await side.getByRole("button", { name: "진단", exact: true }).click();
      const alert = page.getByRole("alert").filter({ hasText: "진단 화면 렌더링 중 오류가 발생했습니다" });
      await expect(alert).toBeVisible();
      await expect(alert.getByRole("button", { name: "다시 시도" })).toBeVisible();
      await expect(page.locator("header").getByRole("button", { name: "전체 프로젝트로 이동" })).toBeVisible();
      if (label === "desktop") await expect(page.locator("#left-sidebar").getByRole("button", { name: "진단", exact: true })).toBeVisible();
      else await expect(nav).toBeVisible();
      await shot4(`${label}-diagnostics-crash`);
      await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
      await expect(overviewHeading).toBeVisible();
      await expect(alert).toHaveCount(0);
    }
  } finally {
    await page.unroute(diagnosticsURL, broken);
  }

  // Two Projects with the same name are told apart on the overview by their parent directory.
  const forkDir = join(dir, "forks", "Atlas API");
  mkdirSync(forkDir, { recursive: true });
  const forkResponse = await page.request.post(base + "/api/projects", { headers, data: { directory: forkDir, trust: true } });
  expect(forkResponse.ok()).toBeTruthy();
  const fork: Project = await forkResponse.json();
  try {
    expect(fork.name).toBe(projects[0].name);
    for (const [size, label] of [
      [{ width: 1440, height: 900 }, "desktop"],
      [{ width: 390, height: 844 }, "mobile"],
    ] as const) {
      await page.setViewportSize(size);
      await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
      await expect(overviewHeading).toBeVisible();
      // Earlier specs of the suite registered Projects of the same names in their own directories:
      // every Project whose name another one has gets a hint, and the others look as before.
      const listed = (await snapshot()).projects;
      const shared = listed.filter((p) => listed.some((o) => o.id !== p.id && o.name === p.name));
      expect(shared.length).toBeGreaterThanOrEqual(2);
      const hints = page.locator("[data-name-hint]");
      await expect(hints).toHaveCount(shared.length);
      // This spec's two "Atlas API" Projects: each shows the parent that tells it apart, next to its name.
      for (const [project, text] of [
        [projects[0], `…/${dir.split("/").pop()}`],
        [fork, "…/forks"],
      ] as const) {
        const hint = page.locator(`[data-name-hint][title="${project.directory}"]`);
        await expect(hint).toBeVisible();
        await expect(hint).toHaveText(text);
        await expect(hint.locator("..")).toContainText(project.name);
      }
      await page.locator(`[data-name-hint][title="${fork.directory}"]`).scrollIntoViewIfNeeded();
      await shot4(`${label}-overview-same-name`);
    }
  } finally {
    const removed = await page.request.delete(base + "/api/projects/" + encodeURIComponent(fork.id), { headers });
    expect(removed.ok()).toBeTruthy();
  }
  await page.setViewportSize({ width: 1440, height: 900 });
});
