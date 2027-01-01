import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { createNativeChild } from "./native-children";
import { PANE_TERMS } from "../src/lib/pane-terms";
import { sessionMenu } from "./session-page";
import { endSearch, searchList } from "./sidebar-page";

function controlModel(action: "hold" | "release") {
  execFileSync("python3", ["-c",
    `from instance import daemon_request; assert daemon_request("/ipc/test-model/${action}", method="POST")[0] < 300`],
  { cwd: resolve("../scripts") });
}

// Per-pane tab strips, the v4 → v5 layout import and the sub-agent tree on
// real Native child sessions (created through the Native API of the private
// instance; the fixture model cannot spawn task-tool children).

test("panes own their tabs, restore after reload and nest sub-agent sessions", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_SHELL !== "1", "Run scripts/test-stack shell in its own instance");
  test.setTimeout(180000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  if (root === join(homedir(), ".local/share/ez-code-dev") || access.Public !== 0) {
    throw new Error("A private loopback test instance is required");
  }
  const base = "http://localhost:" + access.Local;
  const headers = { Origin: base };
  const shots = process.env.EZ_PHASE4_SHOTS;
  if (shots) mkdirSync(shots, { recursive: true });
  const shot = async (name: string) => {
    if (!shots) return;
    await page.waitForTimeout(400); // let colour transitions settle
    await page.screenshot({ path: join(shots, name + ".png") });
  };

  await page.emulateMedia({ colorScheme: "dark" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(base);
  await page.locator("#pair-code").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();

  const dir = mkdtempSync(join(root, "test-workspaces/panes-"));
  const projects: Project[] = [];
  for (const name of ["Atlas API", "Mobile Client"]) {
    const directory = join(dir, name);
    mkdirSync(directory);
    const response = await page.request.post(base + "/api/projects", { headers, data: { directory, trust: true } });
    expect(response.ok()).toBeTruthy();
    projects.push(await response.json());
  }
  const snapshot = async (): Promise<StateSnapshot> => (await page.request.get(base + "/api/state")).json();
  const providers = (await snapshot()).providers.sort((a, b) => a.version.localeCompare(b.version, undefined, { numeric: true }));
  const create = async (projectIdx: number, providerIdx: number, title: string) => {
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
    return ((await res.json()) as { key: string }).key;
  };
  const a = await create(0, 1, "라우트 검토");
  const b = await create(0, 0, "오류 응답 정리");
  const c = await create(1, 1, "탐색 개선");
  const d = await create(1, 0, "색상 토큰");

  // Real Native children: two under A, one grandchild under the second.
  const kid1 = await createNativeChild(root, a, "라우트 테스트 작성");
  const kid2 = await createNativeChild(root, a, "보안 헤더 점검", "general");
  const grand = await createNativeChild(root, kid2, "CSP 정책 조사", "general");
  // And one on the other pinned binary (B runs on 2.2.5, A on 2.4.3).
  const kidB = await createNativeChild(root, b, "오류 코드 표 정리", "general");
  await expect.poll(async () => {
    const rows = (await snapshot()).sessions;
    const parent = (key: string) => rows.find((s) => s.key === key)?.parentNative;
    return [parent(kid1), parent(kid2), parent(grand), parent(kidB)].join(",");
  }, { timeout: 30000 }).toBe([a, a, kid2, b].map((k) => k.split("~")[1]).join(","));
  const kidRows = (await snapshot()).sessions.filter((s) => [kid1, kid2, grand, kidB].includes(s.key));
  expect(kidRows.every((s) => s.project === projects[0].id && s.workspace === projects[0].workspaces[0].id)).toBe(true);

  // A v0.6 layout (shared tab bar, split) is imported once into the new key.
  const v4 = JSON.stringify({
    version: 0,
    state: {
      theme: "dark",
      mainView: "session",
      openTabs: [a, b, c],
      splitMode: true,
      focusedPane: "right",
      activeSessionLeft: a,
      activeSessionRight: c,
      pinnedSessions: { [b]: true },
      collapsedProjects: {},
    },
  });
  await page.evaluate((raw) => {
    localStorage.removeItem("ez-code-ui-v5");
    localStorage.setItem("ez-code-ui-v4", raw);
  }, v4);
  // The app is opened, as that browser will: a reload asks for the screen in the address.
  await page.goto(base);
  const left = page.getByRole("group", { name: "왼쪽 세션 패널" });
  const right = page.getByRole("group", { name: "오른쪽 세션 패널" });
  await expect(left.locator(`[data-session-key="${a}"]`)).toBeVisible();
  await expect(right.locator(`[data-session-key="${c}"]`)).toBeVisible();
  await expect(right).toHaveAttribute("data-focused", "true");
  const tabs = (pane: ReturnType<Page["getByRole"]>) => pane.getByRole("tablist", { name: /세션 탭/ }).getByRole("tab");
  await expect(tabs(left)).toHaveText([/라우트 검토/, /오류 응답 정리/]);
  await expect(tabs(right)).toHaveText([/탐색 개선/]);
  expect(await page.evaluate(() => localStorage.getItem("ez-code-ui-v4"))).toBe(v4);
  // A snapshot that prunes nothing writes nothing: v5 appears with the first
  // real layout change (below), and v4 is never touched.

  // Sub-agents are not top-level rows; the parent's toggle reveals them.
  const sidebar = page.locator("#left-sidebar");
  const row = (key: string) => sidebar.locator(`[data-sidebar-session="${key}"]`);
  // The list only draws the rows in sight: this brings a session there
  // without filtering out (or expanding) any of its children.
  const reveal = async (title: string, key: string) => {
    await tabs(left).filter({ hasText: title }).click({ button: "right" });
    await page.getByRole("menuitem", { name: "사이드바에서 보기", exact: true }).click();
    await expect(row(key)).toBeVisible();
  };
  await reveal("라우트 검토", a);
  await expect(row(kid1)).toHaveCount(0);
  await row(a).getByRole("button", { name: "서브에이전트 2개 펼치기" }).click();
  await expect(row(kid1)).toBeVisible();
  await expect(row(kid2)).toBeVisible();
  await expect(row(grand)).toHaveCount(0);
  await row(kid2).getByRole("button", { name: "서브에이전트 1개 펼치기" }).click();
  await expect(row(grand)).toBeVisible();
  await expect(row(kidB)).toHaveCount(0);
  // The pinned session stands at the top of the list, with its sub-agent.
  await reveal("오류 응답 정리", b);
  await expect(sidebar.getByText("고정", { exact: true })).toBeVisible();
  await row(b).getByRole("button", { name: "서브에이전트 1개 펼치기" }).click();
  await expect(row(kidB)).toBeVisible();
  await row(b).getByRole("button", { name: "서브에이전트 1개 접기" }).click();
  await expect(row(kidB)).toHaveCount(0);
  await reveal("라우트 검토", a);
  await shot("desktop-split-tree-expanded-dark");

  // Focus follows keyboard focus into a pane; opening a session that is
  // already shown in the other pane focuses it instead of duplicating it.
  await left.locator("textarea").focus();
  await expect(left).toHaveAttribute("data-focused", "true");
  await row(c).getByRole("button").filter({ hasText: "탐색 개선" }).click();
  await expect(right).toHaveAttribute("data-focused", "true");
  await expect.poll(() => page.evaluate(() => Boolean(localStorage.getItem("ez-code-ui-v5")))).toBe(true);
  expect(await page.evaluate(() => localStorage.getItem("ez-code-ui-v4"))).toBe(v4);
  await expect(page.locator(`[data-session-key="${c}"]`)).toHaveCount(1);
  await expect(tabs(left)).toHaveCount(2);

  // A sub-agent opens inside its root's tab; the strip switches conversations.
  await row(grand).getByRole("button").filter({ hasText: "CSP 정책 조사" }).click();
  await expect(left).toHaveAttribute("data-focused", "true");
  await expect(left.locator(`[data-session-key="${grand}"]`)).toBeVisible();
  await expect(tabs(left)).toHaveCount(2);
  const strip = left.getByRole("tablist", { name: "서브에이전트 세션" });
  await expect(strip.getByRole("tab", { name: /CSP 정책 조사/ })).toHaveAttribute("aria-selected", "true");
  await shot("desktop-subagent-strip-dark");
  await strip.getByRole("tab", { name: /라우트 테스트 작성/ }).click();
  const kidPane = left.locator(`[data-session-key="${kid1}"]`);
  await expect(kidPane).toBeVisible();
  await strip.getByRole("tab", { name: /메인/ }).click();
  await expect(left.locator(`[data-session-key="${a}"]`)).toBeVisible();

  // Keyboard: one Tab stop per tablist, arrows move and activate, and the
  // focused tab shows a visible ring.
  const outline = () => page.evaluate(() => getComputedStyle(document.activeElement as Element).outlineStyle);
  await strip.getByRole("tab", { name: /메인/ }).focus();
  await page.keyboard.press("ArrowRight");
  // The first chip after 메인 (running ones sort first) is selected and keeps
  // focus although the conversation under it remounts.
  const selectedChip = strip.locator('[role="tab"][aria-selected="true"][data-subagent-key]');
  await expect(selectedChip).toBeFocused();
  const chipKey = await selectedChip.getAttribute("data-subagent-key");
  expect([kid1, kid2, grand]).toContain(chipKey);
  await expect(left.locator(`[data-session-key="${chipKey}"]`)).toBeVisible();
  await page.keyboard.press("Home");
  await expect(strip.getByRole("tab", { name: /메인/ })).toHaveAttribute("aria-selected", "true");
  await expect(strip.getByRole("tab", { name: /메인/ })).toBeFocused();
  await expect(strip.locator('[role="tab"][tabindex="0"]')).toHaveCount(1);
  const leftTabs = tabs(left);
  await expect(left.getByRole("tablist", { name: /세션 탭/ }).locator('[role="tab"][tabindex="0"]')).toHaveCount(1);
  await leftTabs.first().focus();
  await page.keyboard.press("ArrowRight");
  await expect(leftTabs.nth(1)).toBeFocused();
  await expect(leftTabs.nth(1)).toHaveAttribute("aria-selected", "true");
  expect(await outline()).toBe("solid");
  await shot("desktop-tab-keyboard-focus-dark");
  await page.keyboard.press("ArrowLeft");
  await expect(leftTabs.first()).toHaveAttribute("aria-selected", "true");

  // The composer of a sub-agent session sends like any other session, also
  // when the session keeps its sub-agent mode ("general", as the task tool
  // creates them): Native runs it and the reply arrives (2.4.3).
  await strip.getByRole("tab", { name: /라우트 테스트 작성/ }).click();
  await kidPane.locator("textarea").fill("서브에이전트 세션에서 보낸 요청");
  await kidPane.locator("textarea").press("Enter");
  await expect(kidPane.getByText("서브에이전트 세션에서 보낸 요청").first()).toBeVisible();
  await strip.getByRole("tab", { name: /보안 헤더 점검/ }).click();
  const generalPane = left.locator(`[data-session-key="${kid2}"]`);
  await expect(generalPane.getByRole("button", { name: /general/ }).first()).toBeVisible();
  await generalPane.locator("textarea").fill("general 모드 서브에이전트에 보낸 요청");
  await generalPane.locator("textarea").press("Enter");
  await expect(generalPane.getByText("general 모드 서브에이전트에 보낸 요청").first()).toBeVisible();
  const history = async (key: string) =>
    ((await (await page.request.get(base + `/api/sessions/${encodeURIComponent(key)}/messages`)).json()) as { messages: { role: string; text: string }[] }).messages;
  await expect.poll(async () => (await history(kid2)).some((m) => m.role === "assistant"), { timeout: 30000 }).toBe(true);

  // A queued follow-up for a "general" sub-agent drains after the run (2.2.5).
  controlModel("hold");
  try {
    const prompt = await page.request.post(base + `/api/sessions/${encodeURIComponent(kidB)}/prompt`, { headers, data: { text: "먼저 실행할 요청" } });
    expect(prompt.ok()).toBeTruthy();
    await expect.poll(async () => (await snapshot()).sessions.find((x) => x.key === kidB)?.status, { timeout: 30000 }).toBe("running");
    const state = await snapshot();
    const queued = await page.request.post(base + `/api/sessions/${encodeURIComponent(kidB)}/queue`, {
      headers,
      data: {
        id: randomBytes(16).toString("hex"),
        action: "add",
        project: projects[0].id,
        workspace: projects[0].workspaces[0].id,
        epoch: state.providers.find((x) => x.id === kidB.split("~")[0])!.epoch,
        generation: (state as StateSnapshot & { epoch: string }).epoch,
        text: "대기열에서 보낸 후속 요청",
      },
    });
    expect(queued.ok()).toBeTruthy();
  } finally {
    controlModel("release");
  }
  await expect.poll(async () => (await history(kidB)).some((m) => m.role === "user" && m.text.includes("대기열에서 보낸 후속 요청")), { timeout: 60000 }).toBe(true);

  await row(a).getByRole("button", { name: "서브에이전트 2개 접기" }).click();
  await expect(row(kid1)).toHaveCount(0);

  // Reload restores both panes, their tabs and the selected sub-agent.
  await page.reload();
  await expect(left.locator(`[data-session-key="${kid2}"]`)).toBeVisible();
  await expect(right.locator(`[data-session-key="${c}"]`)).toBeVisible();
  await expect(tabs(left)).toHaveCount(2);

  // Closing the last tab of the right pane ends the split (Delete on a
  // focused tab closes it).
  await tabs(right).filter({ hasText: "탐색 개선" }).focus();
  await page.keyboard.press("Delete");
  await expect(right).toHaveCount(0);
  await expect(page.getByRole("group", { name: "세션 패널" })).toBeVisible();

  // Reloading can leave the other project outside the virtualized
  // sidebar. Locate that session before testing ⌘/Ctrl-click.
  await searchList(sidebar, "색상 토큰");
  await row(d).getByText("색상 토큰", { exact: true }).click({ modifiers: ["ControlOrMeta"] });
  await endSearch(sidebar);
  await expect(right.locator(`[data-session-key="${d}"]`)).toBeVisible();
  await expect(left.locator(`[data-session-key="${kid2}"]`)).toBeVisible();

  // "분할 해제 (탭 유지)" merges the pane's tabs into the other one; an unsent draft
  // (kept per session key) survives the move.
  await right.locator(`[data-session-key="${d}"] textarea`).fill("패널을 닫아도 남는 초안");
  // It lives in the ⋯ menu (no look-alike icon next to the tools toggle).
  await expect(right.getByRole("button", { name: new RegExp(PANE_TERMS.closeSplit.split(" ")[0]) })).toHaveCount(0);
  await sessionMenu(right, "탭", PANE_TERMS.closeSplit);
  await expect(right).toHaveCount(0);
  const single = page.getByRole("group", { name: "세션 패널" });
  await expect(tabs(single)).toHaveCount(3);
  await tabs(single).filter({ hasText: "색상 토큰" }).click();
  await expect(single.locator(`[data-session-key="${d}"] textarea`)).toHaveValue("패널을 닫아도 남는 초안");
  await tabs(single).filter({ hasText: "라우트 검토" }).click();

  // "옆으로 분할" moves the active tab into a new right pane.
  await single.getByRole("button", { name: PANE_TERMS.splitBeside }).click();
  await expect(right).toBeVisible();
  await expect(tabs(left)).toHaveCount(2);
  await expect(tabs(right)).toHaveCount(1);

  // Mobile has no split: one pane whose line leads to the tabs of both.
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(left).toHaveCount(0);
  await expect(right).toHaveCount(0);
  await page.getByRole("group", { name: "세션 패널" }).getByRole("button", { name: "열린 탭 3개" }).click();
  await expect(page.locator('[data-menu-id^="tab-"]')).toHaveCount(3);
  await page.keyboard.press("Escape");
  await shot("mobile-panes-dark");
});
