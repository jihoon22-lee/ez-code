import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";
import { atRest, openSessionMenu } from "./session-page";
import { openSettings } from "./settings-page";

// From a task to its merged pull request with the screens alone, on a desktop
// (1440×900) and on a phone (390×844): the browser half of
// scripts/flow-test.py, with a real OpenCode binary and a stand-in for GitHub.
//
// Runs only with EZ_CODE_TEST_FLOW=1 on the harness's isolated instance.
// EZ_FLOW_LIVE says which Projects there are, two for each size, and what
// their check and their CI say of the code. With EZ_FLOW_SCREENSHOTS set,
// desktop-*.png and mobile-*.png are saved there.

interface Live {
  review: boolean;
  model: string;
  file: string;
  /** What the check prints of the first go, and of the later ones. */
  wrong: string;
  right: string;
  /** What CI says of the second go. */
  says: string;
  projects: Record<"desktop" | "mobile", { id: string; name: string; repository: string }>;
  /** Names of the Projects whose session starts on the new-session screen, and a file of another one that it needs. */
  lines: Record<"desktop" | "mobile", string>;
  other: { name: string; file: string };
  /** Names of the Projects with Git hooks, and what these print before a commit and of a push they refuse. */
  hooks: { projects: Record<"desktop" | "mobile", string>; looks: string; says: string };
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

function screens(page: Page, size: "desktop" | "mobile") {
  const dialog = (of: string) => page.getByRole("dialog", { name: of, exact: true });
  const press = (at: string | RegExp, within: Locator = page.locator("body")) => within.getByRole("button", { name: at, exact: typeof at === "string" }).click();
  const card = page.locator("[data-task-detail]");
  return {
    dialog,
    press,
    /** The button under what a dialog did. The cross in the corner has the same name. */
    close: (of: Locator) => of.getByText("닫기", { exact: true }).click(),
    card,
    row: (of: string) => card.locator(`[data-flow-row="${of}"]`),
    status: card.locator("[data-task-status]").first(),
    look: async (as: string) => {
      expect(await fits(page), as).toBe(true);
      await shot(page, `${size}-${as}.png`);
    },
    /** A new task with one condition, as far as the dialog that gives it to a session. */
    write: async (project: string, title: string) => {
      if (size === "mobile") await press("세션", page.getByRole("navigation", { name: "모바일 하단 탐색" }));
      await press(/^작업과 메모/);
      // Beside it is the one of the line for a title alone.
      await page.getByRole("button", { name: "작업 추가", exact: true }).first().click();
      const draft = dialog("작업 추가");
      // Selecting a project opens that project's own draft.
      const where = draft.getByRole("combobox", { name: "프로젝트", exact: true });
      await where.selectOption({ label: project });
      await expect(where.locator("option:checked")).toHaveText(project);
      await draft.getByLabel("제목", { exact: true }).fill(title);
      await draft.getByLabel("내용 (Markdown)").fill("한도는 열 개다.\n\nez-journey fix first");
      await press("조건 추가", draft);
      await draft.getByLabel("완료 조건 1", { exact: true }).fill("열 개까지 허용한다");
      await press("추가하고 맡기기", draft);
    },
  };
}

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
    const { name, repository } = live.projects[size];
    const title = "열 개까지 허용";
    await openPrivateBrowser(page);
    const { dialog, press, close, card, row, status, look, write } = screens(page, size);

    if (repository.startsWith("git.corp.example/")) {
      await openSettings(page, "GitHub");
      await expect(page.getByRole("button", { name: "github.com 연결 확인", exact: true })).toBeVisible();
      await press("git.corp.example 연결 확인");
      await expect(page.getByText("gh 로그인 확인 완료", { exact: true })).toBeVisible();
      await look("0-github-server");
      await press("ez-code, 전체 프로젝트로 이동");
    }

    // ez-code asks GitHub every two minutes; the user need not wait for that.
    const untilCI = (says: string) =>
      expect(async () => {
        await press("GitHub에서 새로고침", row("PR"));
        await expect(row("CI").getByText(says).first()).toBeVisible({ timeout: 2_000 });
      }).toPass(slow);

    // A task with a condition, given to a session in a Worktree of its own.
    await write(name, title);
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

    // The check says what is wrong, and the session gets that to put it right.
    await press("시험 실행", row("검사"));
    await expect(row("검사")).toContainText("실패", slow);
    await press("시험 출력 보기", row("검사"));
    const output = page.getByRole("dialog").filter({ hasText: live.wrong });
    await expect(output).toBeVisible();
    await look("4-output");
    await press("시험 고치게 하기", output);
    const failure = dialog("실패한 검사 고치게 하기");
    const message = failure.getByLabel("보낼 메시지");
    await expect(message).toHaveValue(new RegExp(live.wrong));
    await look("4-fix");
    await press("보내기", failure);
    await expect(failure).toHaveCount(0);
    await expect(row("검사")).toContainText("세션에 보냈습니다.");
    await expect(status).toHaveAttribute("data-task-status", "doing");
    await expect(status).toHaveAttribute("data-task-status", "review", slow);

    // The result of the check is an old one now; the next is good.
    await expect(row("검사")).toContainText("그 뒤로 파일이 바뀌었습니다.");
    await press("시험 실행", row("검사"));
    await expect(row("검사")).toContainText("통과", slow);

    // A comment on a line sends the session back to work.
    await press("검토", row("변경"));
    const review = dialog("변경 검토");
    await expect(review.getByText("count <= 10").first()).toBeVisible();
    await press("3행에 코멘트", review);
    await review.getByLabel(/3행에 코멘트$/).and(review.locator("textarea")).fill("왜 열 개까지인가요? ez-journey fix second");
    await press("코멘트 저장", review);
    await look("5-comment");
    await press("코멘트 1개 보내기", review);
    const send = dialog("코멘트 보내기");
    await expect(send.getByLabel("보낼 내용")).toContainText("count <= 10");
    await press("코멘트 1개 보내기", send);
    await expect(review).toHaveCount(0);
    await expect(status).toHaveAttribute("data-task-status", "doing");
    await expect(status).toHaveAttribute("data-task-status", "review", slow);
    // It left the files as they were, so the result of the check still holds.
    await expect(row("검사")).toContainText("통과");
    await expect(row("검사")).not.toContainText("그 뒤로 파일이 바뀌었습니다.");

    // One dialog commits, pushes and makes the pull request.
    await press("PR 만들기", row("PR"));
    const pull = dialog("PR 만들기");
    await expect(pull.getByLabel("제목", { exact: true })).toHaveValue(new RegExp(title));
    await expect(pull.getByLabel("커밋 메시지")).not.toHaveValue("");
    await look("6-pull");
    await press("PR 만들기", pull);
    await expect(pull).toContainText("PR을 만들었습니다.", slow);
    await look("6-pull-made");
    await press("CI 보기", pull);
    await expect(pull).toHaveCount(0);
    await expect(row("CI")).toBeFocused();
    await expect(row("PR")).toContainText("열림");

    // CI finds what the check here does not know of. Its log goes to the
    // session only when the user has seen it.
    await untilCI("실패");
    await press("CI / lint 고치게 하기", row("CI"));
    await expect(message).toHaveValue(new RegExp(live.says), slow);
    expect(await message.inputValue()).toContain(repository);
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
    await expect(review).toContainText(/커밋했습니다 \([0-9a-f]{7,}\)/, slow);
    await look("8-committed");
    await press("푸시", review);
    await expect(review.locator("[data-next-step]")).toHaveCount(0, slow);
    await press("닫기", review);
    await untilCI("모두 통과");

    // Merged, completed by the user, and put away.
    await press("병합", row("병합"));
    const merge = dialog("PR 병합");
    await look("8-merge");
    await press("병합", merge);
    await expect(merge).toContainText("브랜치에 병합했습니다.", slow);
    await expect(row("PR")).toContainText("병합됨");
    await look("9-merged");
    await press("작업 완료", merge);
    await expect(status).toHaveAttribute("data-task-status", "done");
    await press("Worktree 정리", merge);
    const away = dialog("Worktree 정리");
    await press("정리", away);
    await expect(away).toContainText("Worktree를 정리했습니다.", slow);
    await close(away);
    await expect(card).toContainText(title);
    await look("10-done");
  });

  test(`${size}: 역할을 정해 맡기면 실패한 검사를 스스로 고치고, 리뷰와 인계 노트로 이어진다`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_FLOW !== "1", "Run scripts/test-stack flow");
    test.setTimeout(300_000);
    page.setDefaultTimeout(20_000);
    await page.setViewportSize(viewport);
    const live: Live = JSON.parse(process.env.EZ_FLOW_LIVE!);
    const { name } = live.projects[size];
    const [title, role] = ["한도 검사 고치기", `꼼꼼한 구현자 ${size}`];
    await openPrivateBrowser(page);
    const { dialog, press, card, row, status, look, write } = screens(page, size);
    await write(name, title);

    // A role is made of what is chosen, and picked.
    const give = dialog("작업 맡기기");
    await press(/^역할:/, give);
    await page.getByRole("menuitem", { name: "지금 설정으로 프리셋 만들기…" }).click();
    const preset = dialog("프리셋 만들기");
    await preset.getByLabel("이름").fill(role);
    await preset.getByLabel("지침 (선택)").fill("바꾸기 전에 이유를 한 줄로 적어 주세요.");
    await look("11-preset");
    await press("저장", preset);
    await expect(preset).toHaveCount(0);
    await press(/^역할:/, give);
    await page.getByRole("menuitemcheckbox", { name: new RegExp(role) }).or(page.getByRole("menuitem", { name: new RegExp(role) })).first().click();
    await expect(give.getByRole("button", { name: `역할: ${role}, 바꾸기` })).toBeVisible();
    await give.getByLabel("새 Worktree를 만들어 맡기기").check();
    await give.getByLabel(/실패하면 3번까지 돌려보내기$/).check();
    await look("12-give");
    await press("맡기기", give);
    await expect(give).toHaveCount(0, slow);

    // Nobody runs the check or answers it: the session gets what failed and mends it.
    await page.locator("[data-task-row]").filter({ hasText: name }).getByRole("button", { name: new RegExp(`^#\\d+${title}`) }).click();
    await expect(card).toContainText("결과를 맡은 세션에 돌려보냈습니다 (3번 중 1번째)", slow);
    await expect(row("검사")).toContainText("통과", slow);
    await expect(status).toHaveAttribute("data-task-status", "review", slow);
    await expect(card.getByRole("switch", { name: /^검사가 실패하면 세션에 돌려보내기/ })).toBeChecked();
    await look("13-mended");

    // Another session that can only read says what it thinks of it, and decides nothing.
    await press("리뷰 맡기기", card);
    const review = dialog("완료 조건에 맞춰 리뷰");
    await look("14-review");
    if (live.review) {
      await press("리뷰 맡기기", review);
      await expect(review).toHaveCount(0, slow);
      await expect(card.getByText("The journey fixture finished.")).toBeVisible(slow);
    } else {
      await expect(review.getByRole("button", { name: "리뷰 맡기기", exact: true })).toBeDisabled();
      await expect(review).toContainText("읽기 전용 리뷰를 할 수 있는 Provider");
      await press("취소", review);
    }
    await expect(status).toHaveAttribute("data-task-status", "review");
    await expect(card.getByRole("checkbox", { name: /^열 개까지 허용한다/ })).not.toBeChecked();
    await look("15-reviewed");

    // Where the work stands goes into a note, and with it to a new session.
    await press("인계", card);
    const handoff = dialog("인계 노트");
    await press("인계 노트 만들기", handoff);
    await expect(handoff).toContainText("메모를 만들었습니다.", slow);
    await look("16-handoff");
    await press("새 세션에 이어서", handoff);
    await expect(give.getByRole("radio", { name: "새 세션" })).toBeChecked();
    await press("취소", give);

    // The conversation tells what ez-code sent along.
    await press("열기", card.locator("section, div").filter({ has: page.getByRole("button", { name: "인계", exact: true }) }).last());
    await expect(page.getByText("The journey fixture finished.").last()).toBeVisible(slow);
    await page.getByText("The journey fixture finished.").last().hover();
    await expect(async () => {
      await page.mouse.wheel(0, -3000);
      await expect(page.getByText("역할 지침", { exact: true }).first()).toBeVisible({ timeout: 1_000 });
    }).toPass(slow);
    await look("17-conversation");
  });

  test(`${size}: 새 브라우저의 첫 화면에서 새 Worktree의 세션을 시작하고, 한 번 허락하고, 대화 위의 한 줄이 알려 주는 대로 커밋에서 병합과 정리까지 간다`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_FLOW !== "1", "Run scripts/test-stack flow");
    test.setTimeout(300_000);
    page.setDefaultTimeout(20_000);
    await page.setViewportSize(viewport);
    const { lines, model, other } = JSON.parse(process.env.EZ_FLOW_LIVE!) as Live;
    await openPrivateBrowser(page);
    const { dialog, press, close, look } = screens(page, size);
    const overview = page.getByRole("heading", { name: "전체 프로젝트", exact: true });
    await expect(overview).toBeVisible();

    // Written before there is a folder to work in, the message waits for what prepares the Worktree, and goes once.
    await press("새 세션");
    await page.getByRole("combobox", { name: "프로젝트 선택" }).selectOption({ label: lines[size] });
    await page.getByRole("combobox", { name: "모델 선택" }).selectOption(model);
    await page.getByRole("checkbox", { name: "새 Worktree에서 시작" }).check();
    await page.getByRole("textbox", { name: "브랜치 이름" }).fill("feat/ten");
    await page.getByRole("textbox", { name: "새 세션 첫 프롬프트" }).fill("한도를 열 개로 올려 줘.\n\nez-journey fix third");
    await look("19-start");
    await press("세션 시작 및 전송");
    const pane = page.locator("[data-session-key]");
    await expect(pane.locator("[data-queue-phase]")).toContainText("준비 명령이 끝나면 보냅니다", slow);
    await expect(pane.locator("[data-session-title]")).toContainText(size === "desktop" ? "feat/ten" : "한도를 열 개로 올려 줘.");
    await look("19-waits");
    await expect(pane.locator("[data-message-id]").filter({ hasText: "한도를 열 개로 올려 줘." })).toHaveCount(1, slow);
    await expect(pane.locator("[data-queue-phase]")).toHaveCount(0);

    // The next message needs another Project. That is asked about once, and then it is at hand.
    const card = pane.locator("[data-approval-card]");
    const say = async (scenario: string, word: string) => {
      await pane.locator('textarea[placeholder*="메시지"]').fill(`ez-journey ${scenario} ${other.file} ${word}`);
      await press("메시지 보내기", pane);
    };
    const answered = (word: string) => expect(pane.getByText(`The journey fixture finished. ${word}`, { exact: true })).toBeVisible(slow);
    await expect(pane.getByText("The journey fixture finished.", { exact: true })).toBeVisible(slow);
    await say("borrow", "one");
    await expect(card).toContainText(`‘${other.name}’ 프로젝트를 쓰려고 합니다`, slow);
    await look("19-other");
    await press(/허용하고 기억/, card);
    await answered("one");
    await say("borrow", "two");
    await answered("two");

    // A command asks as before, until the user says from its card that nothing is asked here.
    await say("print", "three");
    await expect(card).toContainText("이 명령을 실행할까요?", slow);
    await press("다른 선택", card);
    await page.getByRole("menuitem", { name: "이 프로젝트에서 묻지 않고 진행…" }).click();
    const auto = dialog(`${lines[size]}에서 묻지 않고 진행할까요?`);
    await expect(auto).toContainText(`허락해 둔 ‘${other.name}’에서도 묻지 않습니다.`);
    await look("19-unasked");
    await press("켜기", auto);
    await expect(auto).toHaveCount(0);
    await answered("three");
    await say("print", "four");
    await answered("four");
    await expect(pane.getByText("자동 허용").first()).toBeVisible();

    const row = (of: string) => page.locator(`[data-flow-row="${of}"]`);
    const chip = pane.locator("[data-change-chip]");
    const entry = page.locator('[data-menu-id="step"]');

    /** Goes where the line leads once it says so. A phone has it as the first entry of its menu. */
    const follow = async (says: string, to: string) => {
      if (size === "desktop") {
        await expect(chip).toHaveText(says, slow);
        await chip.click();
      } else {
        // An open menu keeps what it said, so each look opens it anew.
        await expect(async () => {
          await openSessionMenu(pane);
          if (await entry.filter({ hasText: says }).count()) return entry.click();
          await page.keyboard.press("Escape");
          throw Error(`The menu does not say "${says}"`);
        }).toPass(slow);
      }
      await expect(row(to)).toBeFocused();
      await expect(row(to)).toBeInViewport();
    };
    const back = async () => {
      if (size === "mobile") await press("우측 도구 닫기");
    };

    if (size === "desktop") {
      await expect(chip).toHaveText("변경 1 +1 −1", slow);
      await chip.click();
    } else await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "변경 커밋하지 않은 파일 1개" }).click(slow);
    await press("모두 스테이징");
    await page.getByLabel("커밋 메시지").fill("feat: 열 개까지 허용");
    await look("20-commit");
    await press("커밋");
    await expect(page.getByText(/^커밋했습니다 \([0-9a-f]{7,}\)$/)).toBeVisible(slow);
    await back();

    // All projects are one press away, going back leads here again, and so does loading the page anew.
    await page.getByRole("button", { name: "전체 프로젝트로 이동" }).filter({ visible: true }).first().click();
    await expect(overview).toBeVisible();
    await atRest(page);
    await page.goBack();
    await expect(pane).toBeVisible();
    await page.reload();
    await expect(pane.getByText("The journey fixture finished. four", { exact: true })).toBeVisible(slow);

    // Without a connection nobody knows whether there is a pull request already: the line says what is sure.
    await follow("커밋 1", "변경");
    await press("연결 켜기", row("PR"));
    await expect(row("PR")).toContainText("아직 PR이 없습니다.", slow);
    await back();
    await follow("커밋 1 · PR 만들기", "PR");
    await press("PR 만들기", row("PR"));
    const pull = dialog("PR 만들기");
    await expect(pull.getByLabel("제목", { exact: true })).toHaveValue("feat: 열 개까지 허용");
    await press("PR 만들기", pull);
    await expect(pull).toContainText("PR을 만들었습니다.", slow);
    await close(pull);
    // The user need not wait until GitHub is asked again.
    await expect(async () => {
      await press("GitHub에서 새로고침", row("PR"));
      await expect(row("CI")).toContainText("모두 통과", { timeout: 2_000 });
    }).toPass(slow);
    await back();

    await follow("PR #1 · 병합 가능", "병합");
    await look("21-merge");
    await press("병합", row("병합"));
    const merge = dialog("PR 병합");
    await press("병합", merge);
    await expect(merge).toContainText("브랜치에 병합했습니다.", slow);
    await close(merge);
    await back();

    await follow("병합됨 · Worktree 정리", "정리");
    await press("Worktree 정리", row("정리"));
    const away = dialog("Worktree 정리");
    await press("정리", away);
    await expect(away).toContainText("Worktree를 정리했습니다.", slow);
    await close(away);
    await expect(chip).toHaveCount(0);
    // The session went with its Worktree. The tools stay with the project and show what it was made from.
    await expect(page.locator("[data-tools-place]")).toContainText(`main · line-${size}`);
    await look("22-away");
  });

  test(`${size}: Hook이 막은 푸시를 세션이 고치고, 켠 뒤의 커밋과 푸시는 Hook을 거친다`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_FLOW !== "1", "Run scripts/test-stack flow");
    test.setTimeout(300_000);
    page.setDefaultTimeout(20_000);
    await page.setViewportSize(viewport);
    const { hooks, model } = JSON.parse(process.env.EZ_FLOW_LIVE!) as Live;
    await openPrivateBrowser(page);
    const { dialog, press, look } = screens(page, size);
    const chip = page.locator("[data-change-chip]");
    const hook = page.locator("[data-hook-run]");
    const state = (to: string) => expect(hook).toHaveAttribute("data-hook-run", to, slow);
    /** The change tool, which goes with the page on a phone. */
    const changes = () => (size === "desktop" ? chip : page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: /^변경/ })).click(slow);
    const stage = async (message: string) => {
      await page.getByRole("button", { name: "모두 스테이징" }).click(slow);
      await page.getByLabel("커밋 메시지").fill(message);
    };

    await press("새 세션");
    await page.getByRole("combobox", { name: "프로젝트 선택" }).selectOption({ label: hooks.projects[size] });
    await page.getByRole("combobox", { name: "모델 선택" }).selectOption(model);
    await page.getByRole("textbox", { name: "새 세션 첫 프롬프트" }).fill("한도를 열 개로 올려 줘.\n\nez-journey fix second");
    await press("세션 시작 및 전송");
    await changes();

    // Nobody has allowed the hooks yet: the commit goes without them, and says which.
    await stage("feat: 열 개까지 허용");
    await expect(page.getByText("커밋 Hook(pre-commit)은 실행하지 않습니다.")).toBeVisible(slow);
    await look("23-skipped");
    await press("커밋");
    await expect(page.getByText(/^커밋했습니다 \([0-9a-f]{7,}\)$/)).toBeVisible(slow);
    await expect(hook).toHaveCount(0);

    // The push asks, and does what the hook says.
    await press("원격으로 푸시");
    const ask = dialog("푸시할 때 Hook을 실행할까요?");
    await expect(ask).toContainText("Hook 파일은 에이전트도 바꿀 수 있습니다.");
    await look("24-ask");
    // A press in the first moment may be meant for what was there before, and does nothing.
    await expect(async () => {
      await press("Hook을 켜고 푸시", ask);
      await expect(ask).toHaveCount(0, { timeout: 1_000 });
    }).toPass(slow);
    await state("failed");
    await expect(hook).toContainText(hooks.says);
    await look("25-refused");
    await press("푸시 Hook 고치게 하기", hook);
    const mend = dialog("실패한 Hook 고치게 하기");
    await expect(mend.getByLabel("보낼 메시지")).toHaveValue(new RegExp(hooks.says), slow);
    await look("26-mend");
    await press("보내기", mend);
    await expect(mend).toHaveCount(0, slow);

    // The commit of what the session mended goes on without the page, which shows it again.
    await stage("fix: debugger 문 제거");
    await expect(page.getByText(/커밋 Hook.*실행하지 않습니다/)).toHaveCount(0);
    await press("커밋");
    await state("running");
    await expect(hook).toContainText(hooks.looks, slow);
    await look("27-runs");
    await page.reload();
    await changes();
    await state("running");
    await state("done");
    await expect(page.getByText("fix: debugger 문 제거").first()).toBeVisible(slow);

    // The pull request pushes that commit, past the hook, and asks nothing more.
    await press("PR 만들기", page.locator('[data-flow-row="PR"]'));
    const pull = dialog("PR 만들기");
    await pull.getByLabel("제목", { exact: true }).fill("feat: 열 개까지 허용");
    await press("PR 만들기", pull);
    await expect(pull).toContainText("PR을 만들었습니다.", slow);
    await look("28-pull");
  });
}
