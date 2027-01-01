import { expect, test, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// A CLI that speaks ACP: the browser half of scripts/agents-test.py, on a
// desktop (1440×900) and on a phone (390×844). The user registers it with its
// arguments, gives it work, sees its plan, allows one change and refuses
// another, answers its question and stops it. On the desktop it offers models
// and modes, on the phone it offers none.
//
// Runs only with EZ_CODE_TEST_AGENTS=1 on the harness's isolated instance.
// With EZ_AGENTS_SCREENSHOTS set, desktop-*.png and mobile-*.png are saved there.

interface Live {
  cli: string;
  desktop: { project: string; workspace: string; store: string };
  mobile: { project: string; workspace: string; store: string };
}

const shots = process.env.EZ_AGENTS_SCREENSHOTS;

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  await page.screenshot({ path: join(shots, name) });
}

const fits = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);

for (const [size, viewport] of [
  ["desktop", { width: 1440, height: 900 }],
  ["mobile", { width: 390, height: 844 }],
] as const) {
  test(`${size}: ACP를 지원하는 CLI를 앱에서 등록하고 일을 맡긴다`, async ({ page }) => {
    test.skip(process.env.EZ_CODE_TEST_AGENTS !== "1", "Run scripts/test-stack agents");
    test.setTimeout(120_000);
    await page.setViewportSize(viewport);
    const live: Live = JSON.parse(process.env.EZ_AGENTS_LIVE!);
    const { project, workspace, store } = live[size];
    const plain = size === "mobile";
    const id = `cli-${size}`;
    const { base, post } = await openPrivateBrowser(page);

    // It is registered like any other Provider, with what it is started with.
    await page.getByRole("button", { name: /^Provider \d+\/\d+ 실행 중/ }).click();
    await page.getByRole("button", { name: "Provider 추가" }).click();
    const form = page.getByRole("dialog", { name: "Provider 추가" });
    await form.locator("#provider-protocol").selectOption("acp");
    await form.getByLabel("Provider ID").fill(id);
    await form.getByLabel("표시 이름").fill(`연습용 CLI (${size})`);
    await form.getByLabel("실행 파일 절대 경로").fill(live.cli);
    await form.getByLabel(/^실행 인자/).fill(["--acp", ...(plain ? ["--plain"] : []), "--store", store].join("\n"));
    await shot(page, `${size}-1-register.png`);
    await form.getByRole("button", { name: "등록 및 시작" }).click();
    await expect(form).toBeHidden({ timeout: 30_000 });
    const card = page.locator("div.rounded-xl").filter({ hasText: id }).last();
    await expect(card.getByText("실행 중", { exact: true })).toBeVisible({ timeout: 30_000 });
    await expect(card).toContainText("0.4.2");
    expect(await fits(page)).toBe(true);
    await shot(page, `${size}-2-provider.png`);

    const model = plain ? `${id}/default` : `${id}/swift`;
    const start = async (title: string, text: string): Promise<string> => {
      const { key } = await post("/api/sessions", { project, workspace, provider: id, model, agent: plain ? "default" : "build", title });
      await post(`/api/sessions/${encodeURIComponent(key)}/prompt`, { text, requestID: crypto.randomUUID().replaceAll("-", "") });
      return key;
    };
    const open = async (key: string) => {
      await page.goto(`${base}/?session=${encodeURIComponent(key)}`);
      const pane = page.locator(`[data-session-key="${key}"]`);
      await expect(pane).toBeVisible();
      return { pane, line: pane.locator("[data-progress-line]"), composer: pane.getByRole("textbox").last() };
    };

    // Its plan and what it asks before it changes a file. During a run it takes nothing more.
    const work = await open(await start("제한 시간 바꾸기", "work 제한 시간을 30초로 바꿔 주세요"));
    await expect(work.line).toHaveAttribute("data-progress-line", "reply", { timeout: 30_000 });
    await expect(work.pane).toContainText("+timeout=30");
    await expect(work.pane).toContainText("CLI 규칙으로 허용 → CLI의 ‘Always allow edits in");
    await work.pane.getByRole("button", { name: "보내는 방식: 대기" }).click();
    const now = page.locator('[data-menu-id="send-steer"]');
    await expect(now).toContainText("이 CLI는 실행 중에 지시를 더 받지 않습니다");
    await expect(now).toBeDisabled();
    await page.keyboard.press("Escape");
    expect(await fits(page)).toBe(true);
    await shot(page, `${size}-3-approval.png`);
    await work.pane.getByRole("button", { name: /^이번만 허용/ }).click();
    await expect(work.pane).toContainText("제한 시간을 30초로 바꾸고 내용을 확인했습니다.", { timeout: 30_000 });
    // Only what it offers can be chosen.
    await expect(work.pane.locator(`button[data-model="${model}"]`)).toHaveCount(plain ? 0 : 1);
    await shot(page, `${size}-4-done.png`);

    // A change of many lines is there whole. Refused, it is not made.
    const long = await open(await start("규칙 추가", "long 규칙 파일을 만들어 주세요"));
    const text = long.pane.getByRole("region", { name: "요청 내용" });
    await expect(text).toContainText("rule-120 = allow", { timeout: 30_000 });
    await shot(page, `${size}-5-long.png`);
    await long.pane.getByRole("button", { name: /^거절/ }).click();
    await expect(long.pane).toContainText("규칙을 저장하지 않았습니다.", { timeout: 30_000 });

    // A question that takes one or two answers.
    const ask = await open(await start("배포 지역", "ask 배포해 주세요"));
    await expect(ask.pane).toContainText("1~2개 선택", { timeout: 30_000 });
    await ask.pane.getByRole("button", { name: "유럽" }).click();
    await ask.pane.getByRole("button", { name: "아시아" }).click();
    await shot(page, `${size}-6-question.png`);
    await ask.pane.getByRole("button", { name: "답변 보내기" }).click();
    await expect(ask.pane).toContainText("배포할 지역: 유럽, 아시아", { timeout: 30_000 });

    // What is written during a run waits for its end, here the user's stop.
    const wait = await open(await start("로그 보기", "wait 로그를 지켜봐 주세요"));
    await expect(wait.line).toHaveAttribute("data-progress-line", "working", { timeout: 30_000 });
    await wait.composer.fill("안녕하세요");
    await wait.composer.press("Enter");
    await expect(wait.pane.locator("[data-queue-phase]")).toContainText("안녕하세요");
    await wait.pane.getByRole("button", { name: "중단", exact: true }).click();
    await expect(wait.pane.getByRole("button", { name: "중단", exact: true })).toHaveCount(0, { timeout: 30_000 });

    // An error of its model's ends the turn and says why.
    const fail = await open(await start("모델 오류", "fail 실행해 주세요"));
    await expect(fail.pane).toContainText("model overloaded", { timeout: 30_000 });
    await shot(page, `${size}-7-failed.png`);
  });
}
