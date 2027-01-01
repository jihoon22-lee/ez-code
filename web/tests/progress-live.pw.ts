import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { GROUP_LABEL, type ProgressGroup } from "../src/lib/progress";
import { openPrivateBrowser } from "./private-browser";

// What a user sees of several sessions at once: the browser half of
// scripts/progress-test.py, on desktop (1440×900) and on a phone (390×844),
// with real OpenCode binaries. The overview puts every session under its state
// with what it is at; the conversation says it in full above the composer.
//
// Runs only with EZ_CODE_TEST_PROGRESS=1 on the harness's isolated instance.
// EZ_PROGRESS_LIVE says where the sessions run and what the fixture model
// asks, prints and refuses. With EZ_PROGRESS_SCREENSHOTS set, desktop-*.png
// and mobile-*.png are saved there.

interface Live {
  project: string;
  workspace: string;
  directory: string;
  model: string;
  /** The registrations: one without a todo tool, one with it. */
  plain: string;
  todo: string;
  question: string;
  answer: string;
  refusal: string;
  /** The two steps of the plan. */
  steps: string[];
  /** What the held command prints first. */
  printed: string;
}

const shots = process.env.EZ_PROGRESS_SCREENSHOTS;

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  await page.screenshot({ path: join(shots, name) });
}

/** Nothing is cut off at the side, and nothing makes the page scroll sideways. */
const fits = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);

for (const [size, viewport] of [
  ["desktop", { width: 1440, height: 900 }],
  ["mobile", { width: 390, height: 844 }],
] as const) {
  test(`${size}: 여러 세션이 무엇을 하는지 한 화면에서 보고, 대화에서 자세히 본다`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_PROGRESS !== "1", "Run scripts/test-stack progress");
    test.setTimeout(180_000);
    await page.setViewportSize(viewport);
    const live: Live = JSON.parse(process.env.EZ_PROGRESS_LIVE!);
    const { base, post } = await openPrivateBrowser(page);
    const start = async (provider: string, title: string, scenario: string): Promise<string> => {
      const { key } = await post("/api/sessions", {
        project: live.project, workspace: live.workspace, provider, model: live.model, agent: "build", title: `${title} (${size})`,
      });
      await post(`/api/sessions/${encodeURIComponent(key)}/prompt`, {
        text: `ez-journey ${scenario} ${size}-${scenario}`, requestID: crypto.randomUUID().replaceAll("-", ""),
      });
      return key;
    };
    const group = (id: ProgressGroup) => page.locator(`[data-progress-group="${id}"]`);
    const row = (at: Locator, key: string) => at.locator(`[data-progress-row="${key}"]`);
    const overview = async () => {
      await page.getByRole("button", { name: "전체 프로젝트로 이동" }).first().click();
      await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
    };
    const open = async (at: Locator, key: string) => {
      await at.getByRole("button").first().click();
      const pane = page.locator(`[data-session-key="${key}"]`);
      await expect(pane).toBeVisible();
      return { pane, line: pane.locator("[data-progress-line]") };
    };

    // What earlier checks left to look at goes with one press per group.
    for (const id of ["failed", "done"] as const) {
      const all = group(id).getByRole("button", { name: "모두 확인" });
      if (await all.count()) await all.click();
      await expect(group(id)).toHaveCount(0);
    }

    const planned = await start(live.todo, "계획대로 고치기", "planned");
    const agents = await start(live.plain, "둘로 나눠 조사하기", "linger");
    const refused = await start(live.plain, "거절된 요청", "refuse");
    const asking = await start(live.plain, "버튼 색 정하기", "ask");

    // Each session stands under its state, with what it is at in words.
    const atPlan = row(group("working"), planned);
    await expect(atPlan).toContainText("0/2");
    await expect(atPlan).toContainText(live.steps[0]);
    await expect(atPlan).toContainText(live.printed); // the command it runs
    await expect(atPlan).toContainText(/\d+초/);
    const atAgents = row(group("working"), agents);
    await expect(atAgents).toContainText("서브에이전트 2개 실행");
    // Why this one shows no plan, and the other says nothing of the kind.
    await expect(atAgents).toContainText("할 일 도구 꺼짐");
    await expect(atPlan).not.toContainText("할 일 도구 꺼짐");
    await expect(row(group("failed"), refused)).toContainText(live.refusal);
    await expect(group("reply")).toContainText(live.question);
    // What needs the user comes first.
    expect(await page.locator("[data-progress-group]").evaluateAll((all) => all.map((g) => g.getAttribute("data-progress-group"))))
      .toEqual(["reply", "failed", "working"]);
    await expect(group("working").getByRole("heading")).toHaveText(`${GROUP_LABEL.working}2`);
    expect(await fits(page)).toBe(true);
    await shot(page, `${size}-overview.png`);

    // The command began before this conversation was opened: what it has
    // printed is there, and the line above the composer shows how far the plan is.
    let { pane, line } = await open(atPlan, planned);
    await expect(pane.locator("[data-shell-output]")).toContainText(live.printed);
    await expect(line).toHaveAttribute("data-progress-line", "working");
    await expect(line).toContainText("0/2");
    await expect(line).toContainText(live.steps[0]);
    await line.getByRole("button", { expanded: false }).click();
    await expect(line.getByRole("heading", { name: "에이전트의 계획 (0/2)" })).toBeVisible();
    await expect(line.locator("[data-plan-item=in_progress]")).toContainText(live.steps[0]);
    expect(await fits(page)).toBe(true);
    await shot(page, `${size}-plan.png`);
    writeFileSync(join(live.directory, `${size}-planned.go`), "");
    await expect(line.getByRole("heading", { name: "에이전트의 계획 (2/2)" })).toBeVisible({ timeout: 30_000 });
    // The user watched it end: it is over here, and no news in any list. What
    // was opened stays; without it nothing stands above the composer at rest.
    await expect(line).toHaveAttribute("data-progress-line", "idle", { timeout: 30_000 });
    // At the tab, which on a phone is the name in the line above the conversation.
    await expect(page.locator(`[data-tab-key="${planned}"]`).getByTitle("쉬는 중, 마지막 실행 완료")).toBeVisible();
    await expect(pane.getByRole("button", { name: "계획을 2번 갱신하고 명령 1개를 실행했습니다" })).toBeVisible();
    await line.getByRole("button", { expanded: true }).click();
    await expect(line).toHaveCount(0);
    await overview();
    await expect(row(page.locator("[data-progress-group]"), planned)).toHaveCount(0);

    // Its agents work on, each with a line of its own; one press stops all.
    ({ pane, line } = await open(row(group("working"), agents), agents));
    await expect(line).toContainText("서브에이전트 2개 실행");
    await line.getByRole("button", { expanded: false }).click();
    await expect(line.locator("[data-progress-agent]")).toHaveCount(2);
    await expect(line.locator("[data-progress-agent]").first()).toContainText("실행 중");
    await expect(line.getByRole("button", { name: "Provider 관리에서 켜기" })).toBeVisible();
    await shot(page, `${size}-agents.png`);
    await pane.getByRole("button", { name: "중단", exact: true }).click();
    await expect(line).toHaveAttribute("data-progress-line", "idle", { timeout: 30_000 });
    await expect(line.locator("[data-progress-agent]").first()).toContainText("중단됨");
    await overview();

    // The question stands for the call that asks it. Its answer lets the run go on.
    await expect(group("reply").getByText(live.question)).toBeVisible();
    await page.goto(`${base}/?session=${encodeURIComponent(asking)}`);
    pane = page.locator(`[data-session-key="${asking}"]`);
    line = pane.locator("[data-progress-line]");
    await expect(pane.locator("[data-question-card]")).toContainText(live.question);
    await expect(pane.locator("[data-tool-card]")).toHaveCount(0);
    // The card says what is asked. The line says that the work waits for it.
    await expect(line).toHaveAttribute("data-progress-line", "reply");
    await expect(line).toContainText("응답을 기다리는 중");
    await expect(line).not.toContainText(live.question);
    expect(await fits(page)).toBe(true);
    await shot(page, `${size}-question.png`);
    await pane.getByRole("button", { name: new RegExp(live.answer) }).first().click();
    await pane.getByRole("button", { name: "답변 보내기" }).click();
    await expect(line).toHaveCount(0, { timeout: 30_000 });
    await overview();
    await expect(group("reply")).toHaveCount(0);

    // An end nobody watched is news until its conversation was opened.
    const quiet = await start(live.plain, "혼자 끝낸 일", "plain");
    await expect(row(group("done"), quiet)).toBeVisible({ timeout: 30_000 });
    await expect(row(group("failed"), refused)).toBeVisible();
    await shot(page, `${size}-ends.png`);
    for (const [id, key] of [["done", quiet], ["failed", refused]] as const) {
      ({ line } = await open(row(group(id), key), key));
      // Why a run failed stays in the conversation, also when it is no news any more.
      if (id === "failed") await expect(line).toContainText(`실패: ${live.refusal}`);
      else await expect(line).toHaveCount(0);
      await overview();
      await expect(row(group(id), key)).toHaveCount(0);
    }
  });
}
