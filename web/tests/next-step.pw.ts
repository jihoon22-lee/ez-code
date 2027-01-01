// From changed files to the merge, in the built app. Where a step ends, the
// button for the next one is there: with the keyboard alone, and on a phone.
// And back to an agent, with a check that failed.
import { expect, test, type Locator, type Page } from "@playwright/test";
import type { CommandRun, FlowCheck, PullRequest, PullUpdate, WorkspaceFlow } from "../src/lib/flow";
import { screenWorld, type ScreenWorld } from "./screen-fixture";
import { openScreen } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

test.describe.configure({ mode: "parallel" });

const BRANCH = "feat/retry-policy";
const PULL: PullRequest = {
  repository: "acme/pay", number: 219, title: "재시도 간격을 설정에서 읽기", url: "https://github.com/acme/pay/pull/219",
  state: "open", branch: BRANCH, base: "main", head: "a1", created: 1, updated: 1, merge: "blocked", checks: "running", runs: [{ name: "go", state: "running" }],
};

/** A Daemon with one change: what it is asked to do is done, and told when it is asked what there is. */
function daemon(world: ScreenWorld) {
  const at = { staged: false, committed: false, pushed: false, pull: undefined as PullRequest | undefined, checks: [] as FlowCheck[] };
  const files = [{ path: "internal/payment/retry.go", status: "modified" }];
  const asked: [string, unknown][] = [];
  let read = 1;
  const update = (): PullUpdate => {
    read += 1;
    return {
      repository: { name: "acme/pay", default: "main", writes: true, methods: ["squash"], deletes: false, read },
      pulls: [{ repository: "acme/pay", branch: BRANCH, pull: at.pull, read }],
    };
  };
  const flow = (): WorkspaceFlow => ({
    git: true, repository: "acme/pay", login: true, branch: BRANCH, default: "main", baseBranch: "main", head: "a1", checks: at.checks,
    changed: { files: 1, added: 9 }, open: at.committed ? {} : { files: 1, added: 9 },
    ahead: at.committed ? 1 : 0, unpushed: at.committed && !at.pushed ? 1 : 0, commits: at.committed ? [{ hash: "a1", subject: "fix: 재시도 간격" }] : [],
    worktree: { id: "wt1", source: "src", status: "ready" },
  });
  const steps: Record<string, () => unknown> = {
    "/git/stage-all": () => void (at.staged = true),
    "/git/commit": () => {
      at.committed = true;
      return { ok: true, commit: "abcdef1" };
    },
    "/git/remote": () => void (at.pushed = true),
    "/pull": () => {
      Object.assign(at, { pushed: true, pull: PULL });
      return update();
    },
    "/pull/merge": () => {
      at.pull = { ...PULL, state: "merged" };
      return update();
    },
  };
  return {
    asked,
    checked: (...checks: FlowCheck[]) => void (at.checks = checks),
    /** CI passed. */
    passed: () => {
      at.pull = { ...PULL, merge: "ready", checks: "passed", runs: [{ name: "go", state: "passed" }] };
      return update();
    },
    reply: (request: { method(): string; postDataJSON(): unknown }, { pathname }: URL) => {
      const path = /^\/api\/workspaces\/[^/]+(\/.*)$/.exec(pathname)?.[1] ?? "";
      if (request.method() === "POST" && steps[path]) {
        asked.push([path, request.postDataJSON()]);
        return steps[path]() ?? { ok: true };
      }
      if (request.method() !== "GET") return undefined;
      if (pathname === "/api/pulls") return [];
      if (path === "/flow") return flow();
      if (path === "/pull") return update();
      if (path !== "/git") return undefined;
      const left = at.committed ? [] : files;
      return { available: true, branch: BRANCH, commits: [], changes: left, staged: at.staged ? left : [], unstaged: at.staged ? [] : left };
    },
    workspace: world.snapshot.sessions.find((s) => s.key === world.focus)!.workspace,
  };
}

const next = (at: Page | Locator) => at.locator("[data-next-step]");
const row = (page: Page, name: string) => page.locator(`[data-flow-row="${name}"]`);
const dialog = (page: Page, name: string) => page.getByRole("dialog", { name, exact: true });
/** Goes on to a button with Tab alone. */
async function tabTo(page: Page, button: Locator) {
  for (let press = 0; press < 12 && !(await button.evaluate((el) => el === document.activeElement)); press++) await page.keyboard.press("Tab");
  await expect(button).toBeFocused();
}

test("커밋에서 병합까지 키보드만으로 이어지고, 누르고 있는 Enter는 다음 단계를 누르지 않는다", async ({ browser }) => {
  const world = screenWorld(Date.now(), daemonFeatures());
  const at = daemon(world);
  const { page, tell, shot } = await openScreen(browser, world, { ready: "메시지 보내기", reply: at.reply });
  const chip = page.locator("[data-change-chip]");
  await expect(chip).toHaveText("변경 1 +9");
  await expect(next(page)).toHaveCount(0);

  await page.getByRole("button", { name: "모두 스테이징" }).press("Enter");
  const message = page.getByLabel("커밋 메시지");
  await message.fill("fix: 재시도 간격");
  await page.keyboard.down("Enter");
  await expect(next(page)).toHaveText("PR 만들기");
  await expect(next(page)).toBeFocused();
  for (let repeat = 0; repeat < 3; repeat++) await page.keyboard.down("Enter");
  await page.keyboard.up("Enter");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText("커밋했습니다 (abcdef1)")).toBeVisible();
  await expect(chip).toHaveText("커밋 1 · PR 만들기");
  await shot("next-commit");

  await page.keyboard.press("Enter");
  const pull = dialog(page, "PR 만들기");
  await expect(pull.getByLabel("제목")).toBeFocused();
  // It begins with the task of the session.
  await expect(pull.getByLabel("제목")).toHaveValue("결제 재시도 간격 개선");
  await page.keyboard.press("Control+Enter");
  await expect(pull.getByRole("status")).toHaveText(/^PR을 만들었습니다\.#219/);
  await expect(pull.getByRole("status")).toBeFocused();
  await shot("next-pull");
  await tabTo(page, pull.getByRole("button", { name: "CI 보기" }));
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(row(page, "CI")).toBeFocused();
  await expect(chip).toHaveText("PR #219 · CI 실행 중");

  await tell(["pulls", at.passed()]);
  await expect(chip).toHaveText("PR #219 · 병합 가능");
  await chip.press("Enter");
  await expect(row(page, "병합")).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(next(page)).toBeFocused();
  await expect(next(page)).toHaveText("병합");
  await page.keyboard.press("Enter");
  const merge = dialog(page, "PR 병합");
  await tabTo(page, merge.getByLabel("커밋 제목"));
  await page.keyboard.press("Control+Enter");
  await expect(merge.getByRole("status")).toBeFocused();
  await expect(merge.getByRole("status")).toContainText("main 브랜치에 병합했습니다.");
  await expect(merge.getByRole("button", { name: "작업 완료" })).toBeVisible();
  await shot("next-merge");
  await tabTo(page, merge.getByRole("button", { name: "Worktree 정리" }));
  await page.keyboard.press("Enter");
  await expect(dialog(page, "Worktree 정리")).toBeVisible();
  await expect(merge).toHaveCount(0);
  await page.keyboard.press("Escape");
  // The button for the merge is gone.
  await expect(row(page, "정리")).toBeFocused();
  await expect(chip).toHaveText("병합됨 · Worktree 정리");
  expect(at.asked.map(([step]) => step)).toEqual(["/git/stage-all", "/git/commit", "/pull", "/pull/merge"]);
});

test("휴대폰: 검토하던 화면에서 커밋하고 PR을 만들어 CI까지 간다", async ({ browser }) => {
  const world = screenWorld(Date.now(), daemonFeatures());
  const at = daemon(world);
  const { page, shot } = await openScreen(browser, world, { phone: true, ready: "메시지 보내기", reply: at.reply });
  await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: /^변경/ }).tap();
  await row(page, "변경").getByRole("button", { name: "검토" }).tap();
  const review = dialog(page, "변경 사항 리뷰");
  await review.getByRole("radio", { name: "커밋 안 한 변경" }).tap();
  await review.getByLabel("커밋 메시지").fill("fix: 재시도 간격");
  await review.getByRole("button", { name: "커밋", exact: true }).tap();
  await expect(review.getByText("커밋했습니다 (abcdef1)")).toBeVisible();
  await expect(review.getByLabel("커밋 메시지")).toHaveCount(0);
  await expect(next(review)).toHaveText("PR 만들기");
  await shot("next-review");
  await next(review).tap();

  const pull = dialog(page, "PR 만들기");
  await pull.getByRole("button", { name: "PR 만들기" }).tap();
  await expect(pull).toContainText("PR을 만들었습니다.");
  const fits = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
  expect(fits).toBe(true);
  await shot("next-pull");
  await pull.getByRole("button", { name: "CI 보기" }).tap();
  await expect(page.getByRole("dialog", { name: "PR 만들기" })).toHaveCount(0);
  await expect(row(page, "CI")).toBeInViewport();
  await expect(row(page, "CI")).toBeFocused();
  await shot("next-ci");
  expect(at.asked.map(([step]) => step)).toEqual(["/git/stage-all", "/git/commit", "/pull"]);
});

for (const phone of [false, true]) {
  test(`${phone ? "휴대폰: " : ""}실패한 검사를 고른 세션에 맡기고, 자동 재시도가 맡은 것에는 버튼이 없다`, async ({ browser }) => {
    const now = Date.now();
    const world = screenWorld(now, daemonFeatures());
    const at = daemon(world);
    // Another session of the same folder, which the user has used less lately.
    const focus = world.snapshot.sessions.find((s) => s.key === world.focus)!;
    const other = { ...focus, key: "oc~ses_100", native: "ses_100", title: "재시도 시험 보강", status: "idle", updated: focus.updated! - 1000, attention: { known: true, permissions: 0, questions: 0 } };
    world.snapshot.sessions.push(other);
    const run: CommandRun = { id: "run1", project: "pay", workspace: at.workspace, command: "unit", kind: "check", name: "단위 시험", state: "failed", exit: 1, created: now - 60_000, started: now - 50_000, ended: now - 30_000 };
    const lint: FlowCheck = { id: "lint", name: "린트", run: { ...run, id: "run0", command: "lint", name: "린트", state: "passed", exit: 0 } };
    at.checked({ id: "unit", name: "단위 시험", run }, lint);
    const sent: [string, unknown][] = [];
    const { page, shot, tell } = await openScreen(browser, world, {
      phone, ready: "메시지 보내기",
      reply: (request, url) => {
        if (url.pathname === "/api/command-runs/run1") return { run, output: "--- FAIL: TestBackoff (0.01s)\n    retry_test.go:41: want 800ms, got 400ms\nFAIL" };
        if (url.pathname === "/api/command-runs/run1/failure") return { text: "작업 경로에서 돌린 검사가 실패했습니다.\n\n## 단위 시험 (종료 코드 1)\n\nwant 800ms, got 400ms", log: true };
        if (url.pathname.endsWith("/queue") && request.method() === "POST") {
          sent.push([decodeURIComponent(url.pathname.split("/")[3]), request.postDataJSON().text]);
          return { items: [], revision: 2 };
        }
        return at.reply(request, url);
      },
    });
    if (phone) await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: /^변경/ }).tap();
    const checks = row(page, "검사");
    const give = checks.getByRole("button", { name: /(고치게 하기|다시 보내기)$/ });
    /** What can be done is in the card, however narrow it is. */
    const fits = () =>
      checks.evaluate((el) => {
        const card = el.getBoundingClientRect();
        return [...el.querySelectorAll("button")].every((b) => b.getBoundingClientRect().left >= card.left && b.getBoundingClientRect().right <= card.right);
      });
    await expect(checks).toContainText("2개 중 1개 실패");
    await expect(give).toHaveCount(1);
    expect(await fits()).toBe(true);
    await checks.scrollIntoViewIfNeeded();
    await shot("check-failed");

    await checks.getByRole("button", { name: "단위 시험 출력 보기" }).click();
    const output = dialog(page, "단위 시험 출력");
    await expect(output).toContainText("want 800ms, got 400ms");
    await shot("check-output");
    await output.getByRole("button", { name: "단위 시험 고치게 하기" }).click();
    const fix = dialog(page, "실패한 검사 고치게 하기");
    await expect(fix.getByLabel("보낼 메시지")).toHaveValue(/작업 경로에서 돌린 검사가 실패했습니다/);
    await expect(fix.getByLabel("보낼 세션")).toHaveValue(focus.key);
    await shot("check-fix");
    await fix.getByLabel("보낼 세션").selectOption(other.key);
    await fix.getByLabel("보낼 메시지").fill("간격을 800ms로 고쳐 주세요.");
    await fix.getByRole("button", { name: "보내기", exact: true }).click();
    await expect(page.getByRole("dialog", { name: "실패한 검사 고치게 하기" })).toHaveCount(0);
    expect(sent).toEqual([[other.key, "간격을 800ms로 고쳐 주세요."]]);
    await expect(checks.getByRole("button", { name: "단위 시험 출력 보기" })).toBeFocused();
    await expect(checks).toContainText("세션에 보냈습니다.");
    await expect(give).toHaveAccessibleName("단위 시험 다시 보내기");
    await shot("check-sent");

    // It fails again, and the session at work on the task gets it by itself.
    at.checked({ id: "unit", name: "단위 시험", run: { ...run, id: "run2" }, retry: { state: "sent", try: 1, of: 3 } }, lint);
    await tell(["flow", { workspace: at.workspace }]);
    await expect(checks).toContainText("맡은 세션에 돌려보냈습니다 (3번 중 1번째).");
    await expect(give).toHaveCount(0);
    expect(await fits()).toBe(true);
    await shot("check-retry");
  });
}
