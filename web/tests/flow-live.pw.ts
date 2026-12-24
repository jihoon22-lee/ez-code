import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// From a task to its merged pull request with the screens alone, on a desktop
// (1440×900) and on a phone (390×844): the browser half of
// scripts/flow-test.py, with a real OpenCode binary and a stand-in for GitHub.
//
// Runs only with EZ_CODE_TEST_FLOW=1 on the harness's isolated instance.
// EZ_FLOW_LIVE says which Projects there are, one for each size, and what
// their check and their CI say of the code. With EZ_FLOW_SCREENSHOTS set,
// desktop-*.png and mobile-*.png are saved there.

interface Live {
  file: string;
  /** What the check prints of the first go, and of the later ones. */
  wrong: string;
  right: string;
  /** What CI says of the second go. */
  says: string;
  projects: Record<"desktop" | "mobile", { id: string; name: string; repository: string }>;
}

const shots = process.env.EZ_FLOW_SCREENSHOTS;
// GitHub is asked now and then, and its checks take some seconds.
const slow = { timeout: 60_000 };

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  await page.screenshot({ path: join(shots, name), animations: "disabled" });
}

const fits = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);

for (const [size, viewport] of [
  ["desktop", { width: 1440, height: 900 }],
  ["mobile", { width: 390, height: 844 }],
] as const) {
  test(`${size}: 작업을 써서 맡기고, 검토와 검사를 거쳐 PR을 병합하고 정리한다`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_FLOW !== "1", "Run scripts/test-stack flow");
    test.setTimeout(300_000);
    page.setDefaultTimeout(20_000);
    await page.setViewportSize(viewport);
    const live: Live = JSON.parse(process.env.EZ_FLOW_LIVE!);
    const { name } = live.projects[size];
    const title = "열 개까지 허용";
    await openPrivateBrowser(page);

    const dialog = (of: string) => page.getByRole("dialog", { name: of, exact: true });
    const press = (at: string | RegExp, within: Locator = page.locator("body")) => within.getByRole("button", { name: at, exact: typeof at === "string" }).click();
    const card = page.locator("[data-task-detail]");
    const row = (of: string) => card.locator(`[data-flow-row="${of}"]`);
    const status = card.locator("[data-task-status]").first();
    // ez-code asks GitHub every two minutes; the user need not wait for that.
    const untilCI = (says: string) =>
      expect(async () => {
        await press("GitHub에서 새로고침", row("PR"));
        await expect(row("CI").getByText(says).first()).toBeVisible({ timeout: 2_000 });
      }).toPass(slow);
    const look = async (as: string) => {
      expect(await fits(page), as).toBe(true);
      await shot(page, `${size}-${as}.png`);
    };

    // A task with a condition, given to a session in a Worktree of its own.
    if (size === "mobile") await press("세션", page.getByRole("navigation", { name: "모바일 하단 탐색" }));
    await press(/^작업과 메모/);
    // Beside it is the one of the line for a title alone.
    await page.getByRole("button", { name: "작업 추가", exact: true }).first().click();
    const draft = dialog("작업 추가");
    await draft.getByLabel("제목", { exact: true }).fill(title);
    const where = draft.getByLabel("프로젝트");
    if (await where.count()) await where.selectOption({ label: name });
    await draft.getByLabel("내용 (Markdown)").fill("한도는 열 개다.\n\nez-journey fix first");
    await press("조건 추가", draft);
    await draft.getByLabel("완료 조건 1", { exact: true }).fill("열 개까지 허용한다");
    await press("추가하고 맡기기", draft);
    const give = dialog("작업 맡기기");
    await give.getByLabel("새 Worktree를 만들어 맡기기").check();
    await look("1-give");
    await press("맡기기", give);
    await expect(give).toHaveCount(0, slow);

    // It waits for its Worktree, is worked on, and comes back to be looked at.
    await page.locator("[data-task-row]").filter({ hasText: name }).getByRole("button", { name: new RegExp(`^#\\d+${title}`) }).click();
    await expect(card).toContainText(title);
    await expect(status).toHaveAttribute("data-task-status", "doing");
    await look("2-doing");
    await expect(status).toHaveAttribute("data-task-status", "review", slow);
    await expect(row("변경")).toContainText("파일 1개");
    await look("3-worked");

    // The check says what is wrong.
    await press("시험 실행", row("검사"));
    await expect(row("검사")).toContainText("실패", slow);
    await press("시험 출력 보기", row("검사"));
    const output = page.getByRole("dialog").filter({ hasText: live.wrong });
    await expect(output).toBeVisible();
    await look("4-output");
    await press("닫기", output);

    // A comment on the line sends the session back to work.
    await press("검토", row("변경"));
    const review = dialog("변경 사항 리뷰");
    await expect(review.getByText("count < 10").first()).toBeVisible();
    await review.getByRole("button", { name: "2행에 코멘트", exact: true }).first().click();
    await review.getByLabel(/2행에 코멘트$/).and(review.locator("textarea")).fill("열 개도 되어야 합니다. ez-journey fix second");
    await press("코멘트 저장", review);
    await look("5-comment");
    await press("코멘트 1개 보내기", review);
    const send = dialog("코멘트 보내기");
    await expect(send.getByLabel("보낼 내용")).toContainText("count < 10");
    await press("코멘트 1개 보내기", send);
    await expect(review).toHaveCount(0);
    await expect(status).toHaveAttribute("data-task-status", "doing");
    await expect(status).toHaveAttribute("data-task-status", "review", slow);

    // The result of the check is an old one now; the next is good.
    await expect(row("검사")).toContainText("그 뒤로 파일이 바뀌었습니다.");
    await press("시험 실행", row("검사"));
    await expect(row("검사")).toContainText("통과", slow);

    // One dialog commits, pushes and makes the pull request.
    await press("PR 만들기", row("PR"));
    const pull = dialog("PR 만들기");
    await expect(pull.getByLabel("제목", { exact: true })).toHaveValue(new RegExp(title));
    await expect(pull.getByLabel("커밋 메시지")).not.toHaveValue("");
    await look("6-pull");
    await press("PR 만들기", pull);
    await expect(pull).toHaveCount(0, slow);
    await expect(row("PR")).toContainText("열림");

    // CI finds what the check here does not know of. Its log goes to the
    // session only when the user has seen it.
    await untilCI("실패");
    await press("CI / lint 고치게 하기", row("CI"));
    const failure = dialog("실패한 검사 고치게 하기");
    const message = failure.getByLabel("보낼 메시지");
    await expect(message).toHaveValue(new RegExp(live.says), slow);
    await look("7-failure");
    await message.fill(`${await message.inputValue()}\n\nez-journey fix third`);
    await press("보내기", failure);
    await expect(failure).toHaveCount(0);
    await expect(status).toHaveAttribute("data-task-status", "doing");
    await expect(status).toHaveAttribute("data-task-status", "review", slow);

    // The fix goes to the same pull request, and CI passes.
    await press("검토", row("변경"));
    await review.getByRole("radio", { name: "커밋 안 한 변경" }).click();
    await review.getByLabel("커밋 메시지").fill("fix: 남은 debugger 문 제거");
    await press("커밋", review);
    await expect(review.getByLabel("커밋 메시지")).toHaveValue("");
    await press("닫기", review);
    await press("올리기", row("PR"));
    await untilCI("모두 통과");

    // Merged, completed by the user, and put away.
    await press("병합", row("병합"));
    const merge = dialog("PR 병합");
    await look("8-merge");
    await press("병합", merge);
    await expect(merge).toHaveCount(0, slow);
    await expect(row("PR")).toContainText("병합됨");
    await look("9-merged");
    await press("작업 완료", row("정리"));
    await expect(status).toHaveAttribute("data-task-status", "done");
    await press("Worktree 정리", row("정리"));
    const away = dialog("Worktree 정리");
    await press("정리", away);
    await expect(away).toContainText("Worktree를 정리했습니다.", slow);
    await away.getByText("닫기", { exact: true }).click();
    await expect(card).toContainText(title);
    await look("10-done");
  });
}
