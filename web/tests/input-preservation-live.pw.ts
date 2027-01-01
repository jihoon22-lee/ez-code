import { expect, test, type Locator, type Page } from "@playwright/test";
import { mkdirSync, mkdtempSync } from "node:fs";
import { join } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { openPrivateBrowser } from "./private-browser";

// What the user typed is never lost or sent by accident: an Enter that
// commits an IME syllable sends nothing, a paste of text with a file keeps
// the text, and the new-session text and a first prompt that could not be
// sent survive a failed launch and a reload. One test, one pairing: the
// Daemon accepts only a few pairings a minute from one host.

const PROMPT_PATH = /^\/api\/sessions\/[^/]+\/prompt$/;
const FAILING_PROMPT = "**/api/sessions/*/prompt";
const DONE = "로컬 모델 응답을 완료했습니다.";

/** Records the page's own prompt POSTs and session creations (not page.request calls). */
function recordSends(page: Page) {
  const prompts: string[] = [];
  const creates: string[] = [];
  page.on("request", (req) => {
    if (req.method() !== "POST") return;
    const path = new URL(req.url()).pathname;
    if (PROMPT_PATH.test(path)) prompts.push(req.postData() ?? "");
    if (path === "/api/sessions") creates.push(req.postData() ?? "");
  });
  return { prompts, creates };
}

/**
 * Picks a row of the command palette with one click. The conversation and
 * file search answer while the list is shown; a row the user is pressing
 * stays where it is until the press ends (see the palette step below).
 */
async function pick(page: Page, query: string, row: (page: Page) => Locator, opened: Locator) {
  if (await opened.isVisible()) return;
  await page.keyboard.press("Control+k");
  await page.locator("[cmdk-input]").fill(query);
  await row(page).click();
  await expect(opened).toBeVisible();
}

async function openSession(page: Page, key: string) {
  const pane = page.locator(`[data-session-key="${key}"]`);
  await pick(page, key, (p) => p.locator("[cmdk-item]").first(), pane);
  return pane;
}

/** The new-session screen of a Project, the one a reload comes back to. */
async function openNewSession(page: Page, project: Project) {
  const draft = page.getByRole("textbox", { name: "새 세션 첫 프롬프트" });
  // The Project's row (its meta counts workspaces), not a session named after it.
  await pick(page, project.name, (p) => p.locator("[cmdk-item]").filter({ hasText: project.name }).filter({ hasText: /작업 경로 \d+개/ }).first(), draft);
  return draft;
}

/**
 * A keydown Enter as an IME sends it. Safari's commit Enter has isComposing
 * false and keyCode 229, which a KeyboardEvent init cannot set everywhere,
 * so keyCode is defined on the event itself.
 */
async function imeEnter(target: Locator, init: { isComposing: boolean; keyCode: number }) {
  await target.evaluate((el, { isComposing, keyCode }) => {
    const ev = new KeyboardEvent("keydown", { key: "Enter", code: "Enter", isComposing, bubbles: true, cancelable: true });
    Object.defineProperty(ev, "keyCode", { get: () => keyCode });
    Object.defineProperty(ev, "which", { get: () => keyCode });
    el.dispatchEvent(ev);
  }, init);
}

test("입력은 IME 조합, 붙여넣기, 실패한 시작과 새로고침에도 사라지거나 잘못 보내지지 않는다", async ({ page, browserName }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  // The run that is meant for WebKit must not pass on Chromium by mistake.
  expect(browserName).toBe(process.env.EZ_PLAYWRIGHT_BROWSER || "chromium");
  test.setTimeout(300000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const { root, base, post } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/input-"));
  const project: Project = await post("/api/projects", { directory: dir, trust: true });
  const state: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
  const provider = [...state.providers].sort((a, b) => a.version.localeCompare(b.version))[0];
  const createSession = (title: string): Promise<{ key: string }> =>
    post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id, provider: provider.id, agent: "build", model: "demo/demo", title });
  const sends = recordSends(page);

  await test.step("IME의 조합 Enter는 보내지 않고 일반 Enter는 한 번만 보낸다", async () => {
    const created = await createSession("IME 검증");
    const pane = await openSession(page, created.key);
    const composer = pane.locator("textarea");
    await expect(pane.getByText("대화를 시작하세요")).toBeVisible();

    // Chrome's composing Enter and Safari's commit Enter.
    await composer.fill("한글 조합 중");
    await imeEnter(composer, { isComposing: true, keyCode: 229 });
    await imeEnter(composer, { isComposing: false, keyCode: 229 });
    // A send clears the composer before anything is awaited, so the text
    // still being there means neither Enter started one.
    await expect(composer).toHaveValue("한글 조합 중");

    // A plain Enter sends; a send the IME Enters had started would have been
    // posted before it, so the count says "exactly once".
    await composer.press("Enter");
    await expect(pane.locator("[data-turn-key]").filter({ hasText: "한글 조합 중" }).first()).toBeVisible();
    await expect(pane.locator("article .prose-ez").last()).toContainText(DONE, { timeout: 60000 });
    expect(sends.prompts).toHaveLength(1);
    expect(JSON.parse(sends.prompts[0]).text).toBe("한글 조합 중");

    // New-session screen: the commit Enter starts no session, a plain one starts one.
    const draft = await openNewSession(page, project);
    await draft.fill("새 세션 조합 중");
    await imeEnter(draft, { isComposing: false, keyCode: 229 });
    await imeEnter(draft, { isComposing: true, keyCode: 229 });
    await expect(draft).toHaveValue("새 세션 조합 중");
    await draft.press("Enter");
    const started = page.locator("[data-session-key]").filter({ has: page.locator("[data-turn-key]", { hasText: "새 세션 조합 중" }) });
    await expect(started.locator("article .prose-ez").last()).toContainText(DONE, { timeout: 60000 });
    expect(sends.creates).toHaveLength(1);
    expect(sends.prompts).toHaveLength(2);
  });

  await test.step("검색 결과가 도착하는 순간 누른 명령 팔레트 항목도 한 번에 열린다", async () => {
    // The conversation search answers between the press and the release: a
    // match of another session and the index coverage, both drawn above the
    // pressed row. A press and a release on different rows is a lost click
    // (seen on WebKit before), and a row that moved under the pointer opens
    // the wrong session.
    const wanted = await createSession("팔레트 누르는 중 검색 결과");
    const other = await createSession("팔레트의 다른 세션");
    let answer = () => {};
    const answered = new Promise<void>((resolve) => (answer = resolve));
    let asked = () => {};
    const askedOnce = new Promise<void>((resolve) => (asked = resolve));
    await page.route("**/api/search?*", async (route) => {
      asked();
      await answered;
      await route.fulfill({
        json: {
          messageCoverage: { complete: 2, sessions: 2, characters: 4000 },
          messages: [{ session: other.key, project: project.id, title: "팔레트의 다른 세션", snippet: `${wanted.key} 를 언급한 메시지` }],
        },
      });
    });
    await page.keyboard.press("Control+k");
    await page.locator("[cmdk-input]").fill(wanted.key);
    const row = page.locator("[cmdk-item]").filter({ hasText: "팔레트 누르는 중 검색 결과" });
    await expect(row).toHaveCount(1);
    await askedOnce;
    const box = (await row.boundingBox())!;
    const x = box.x + box.width / 2;
    const y = box.y + box.height / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    await row.evaluate((el) => ((window as unknown as { pressedRow: Element }).pressedRow = el));
    const delivered = page.waitForResponse((r) => new URL(r.url()).pathname === "/api/search");
    answer();
    await delivered;
    // Long enough for the answer to be drawn.
    await page.waitForTimeout(500);
    const stillUnder = await page.evaluate(
      ({ x, y }) => document.elementFromPoint(x, y)?.closest("[cmdk-item]") === (window as unknown as { pressedRow: Element }).pressedRow,
      { x, y },
    );
    expect(stillUnder, "the pressed row stays under the pointer while the press lasts").toBe(true);
    await page.mouse.up();
    await expect(page.locator(`[data-session-key="${wanted.key}"]`)).toBeVisible();
    await expect(page.locator(`[data-session-key="${other.key}"]`)).toHaveCount(0);
    await expect(page.locator("[cmdk-input]")).toHaveCount(0);
    await page.unroute("**/api/search?*");
    // With nothing pressed, search results are drawn as they come.
    await page.keyboard.press("Control+k");
    await page.locator("[cmdk-input]").fill(wanted.key);
    await expect(page.getByText("대화 색인")).toBeVisible();
    await page.keyboard.press("Escape");
  });

  await test.step("팔레트에서 늦은 결과를 버리고 한 세션의 작업과 본문을 중복 표시하지 않는다", async () => {
    const target = await createSession("작업이 있는 대화");
    const prior = await createSession("이전 검색의 대화");
    const input = page.locator("[cmdk-input]");
    let arrived = () => {};
    let release = () => {};
    const requested = new Promise<void>((resolve) => (arrived = resolve));
    const deliver = new Promise<void>((resolve) => (release = resolve));
    const pattern = "**/api/search?*";
    await page.route(pattern, async (route) => {
      const stale = new URL(route.request().url()).searchParams.get("q") === "이전조건";
      if (stale) {
        arrived();
        await deliver;
      }
      const session = stale ? prior.key : target.key;
      const item = { kind: "task", id: "run", title: stale ? "지연된 작업" : "검사 내역", session, project: project.id };
      await route.fulfill({
        json: { items: [item, { ...item, id: "step" }], messages: [{ session, project: project.id, snippet: "같은 대화 본문" }] },
      }).catch((err) => { if (!stale) throw err; });
    });
    try {
      await page.keyboard.press("Control+k");
      await input.fill("이전조건");
      await requested;
      await input.fill("완료 작업");
      const task = page.locator("[cmdk-item]").filter({ hasText: "검사 내역" });
      await expect(task).toHaveCount(1);
      release();
      await page.waitForTimeout(250);
      await expect(page.getByText("지연된 작업")).toHaveCount(0);
      await expect(page.getByText("같은 대화 본문")).toHaveCount(0);
      await task.click();
      await expect(page.locator('[data-session-key="' + target.key + '"]')).toBeVisible();
    } finally {
      release();
      await page.unroute(pattern);
    }
  });

  await test.step("텍스트와 파일을 함께 붙여 넣으면 텍스트 입력을 막지 않고 파일을 첨부한다", async () => {
    const created = await createSession("붙여넣기 검증");
    const pane = await openSession(page, created.key);
    const composer = pane.locator("textarea");
    // A synthetic paste never inserts text by itself: what is checked is that
    // the composer leaves the insertion to the browser (not default-prevented).
    const paste = (withText: boolean, name: string) =>
      composer.evaluate((el, { withText, name }) => {
        const data = new DataTransfer();
        data.items.add(new File(["a\tb\n1\t2\n"], name, { type: "text/plain" }));
        if (withText) data.setData("text/plain", "a\tb\n1\t2");
        const ev = new ClipboardEvent("paste", { clipboardData: data, bubbles: true, cancelable: true });
        el.dispatchEvent(ev);
        return ev.defaultPrevented;
      }, { withText, name });
    expect(await paste(true, "표와-텍스트.txt")).toBe(false);
    await expect(pane.getByText("표와-텍스트.txt")).toBeVisible();
    // A file alone has nothing to insert: the paste is taken over.
    expect(await paste(false, "파일만.txt")).toBe(true);
    await expect(pane.getByText("파일만.txt")).toBeVisible();
  });

  await test.step("새 세션 입력은 새로고침과 실패한 시작 뒤에도 남는다", async () => {
    let draft = await openNewSession(page, project);
    // The last launch was sent: the screen is empty again.
    await expect(draft).toHaveValue("");
    await draft.fill("새로고침 뒤에도 남는 요청");
    // Drafts are saved 300 ms after the last edit or when the page is hidden.
    await page.reload();
    draft = page.getByRole("textbox", { name: "새 세션 첫 프롬프트" });
    await expect(draft).toHaveValue("새로고침 뒤에도 남는 요청");

    // The create call fails: the text stays for another try, across a reload too.
    const createPath = "**/api/sessions";
    await page.route(createPath, (route) =>
      route.request().method() === "POST"
        ? route.fulfill({ status: 503, contentType: "text/plain", body: "세션을 만들 수 없습니다." })
        : route.continue());
    await draft.press("Enter");
    await expect(page.getByText("세션을 만들 수 없습니다.")).toBeVisible();
    await expect(draft).toHaveValue("새로고침 뒤에도 남는 요청");
    await page.unroute(createPath);
    await page.reload();
    draft = page.getByRole("textbox", { name: "새 세션 첫 프롬프트" });
    await expect(draft).toHaveValue("새로고침 뒤에도 남는 요청");
  });

  await test.step("보내지 못한 첫 프롬프트는 입력창에 남고, 보내면 같은 요청을 한 번만 다시 보낸다", async () => {
    const draft = page.getByRole("textbox", { name: "새 세션 첫 프롬프트" });
    await page.route(FAILING_PROMPT, (route) =>
      route.fulfill({ status: 503, contentType: "text/plain", body: "전송 상태를 저장하거나 확인할 수 없습니다." }));
    await draft.press("Enter");
    const failed = page.locator('[data-pending="failed"]').filter({ hasText: "새로고침 뒤에도 남는 요청" });
    await expect(failed).toBeVisible();
    const pane = page.locator("[data-session-key]").filter({ has: failed });
    const key = await pane.getAttribute("data-session-key");
    expect(key).toBeTruthy();
    const composer = page.locator(`[data-session-key="${key}"] textarea`);
    await expect(composer).toHaveValue("새로고침 뒤에도 남는 요청");
    // For review: the failed first prompt with its text kept, on a desktop and a phone.
    const shots = process.env.EZ_EXPERIENCE_SHOTS;
    if (shots) {
      mkdirSync(shots, { recursive: true });
      await page.screenshot({ path: join(shots, `input-kept-desktop-${browserName}.png`) });
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(composer).toBeVisible();
      await page.screenshot({ path: join(shots, `input-kept-mobile-${browserName}.png`) });
      await page.setViewportSize({ width: 1440, height: 900 });
      await expect(composer).toBeVisible();
    }
    await page.unroute(FAILING_PROMPT);
    const before = sends.prompts.length;

    // Linked to its bubble: sending the composer retries that request.
    await composer.press("Enter");
    await expect(composer).toHaveValue("");
    await expect(page.locator(`[data-session-key="${key}"] article .prose-ez`).last()).toContainText(DONE, { timeout: 60000 });
    expect(sends.prompts.length).toBe(before + 1);
    await expect(page.locator(`[data-session-key="${key}"] [data-pending="failed"]`)).toHaveCount(0);
  });

  await test.step("첫 프롬프트가 실패한 뒤 새로고침해도 세션 입력창에 남고, 보내면 한 번만 전달된다", async () => {
    const text = "새로고침 뒤 다시 보낼 요청";
    const draft = await openNewSession(page, project);
    await expect(draft).toHaveValue("");
    await draft.fill(text);
    await page.route(FAILING_PROMPT, (route) =>
      route.fulfill({ status: 503, contentType: "text/plain", body: "전송 상태를 저장하거나 확인할 수 없습니다." }));
    await draft.press("Enter");
    const failed = page.locator('[data-pending="failed"]').filter({ hasText: text });
    await expect(failed).toBeVisible();
    const key = await page.locator("[data-session-key]").filter({ has: failed }).getAttribute("data-session-key");
    await page.unroute(FAILING_PROMPT);
    // The draft is what a reload keeps. The request ID is kept with it, so
    // the failed bubble is back too and the composer is still linked to it.
    await page.reload();
    const reopened = await openSession(page, key!);
    await expect(reopened.locator("textarea")).toHaveValue(text);
    await expect(reopened.locator('[data-pending="failed"]').filter({ hasText: text })).toHaveCount(1);
    const before = sends.prompts.length;
    await reopened.locator("textarea").press("Enter");
    await expect(reopened.locator("textarea")).toHaveValue("");
    await expect(reopened.locator("article .prose-ez").last()).toContainText(DONE, { timeout: 60000 });
    expect(sends.prompts.length).toBe(before + 1);
    await expect(reopened.locator("[data-message-id]").filter({ hasText: text })).toHaveCount(1);
    await expect(reopened.locator("[data-pending]")).toHaveCount(0);
  });

  await test.step("Daemon에는 도착했지만 응답을 잃은 첫 프롬프트는 새로고침 뒤에도 다시 보내지 않는다", async () => {
    const text = "응답만 잃은 요청";
    const draft = await openNewSession(page, project);
    await expect(draft).toHaveValue("");
    await draft.fill(text);
    // The Daemon gets the prompt. Its answer is lost, and so is every read
    // of the receipt: the page cannot tell whether the prompt arrived.
    const receipts = "**/api/sessions/*/prompt-receipts/**";
    await page.route(FAILING_PROMPT, async (route) => {
      await route.fetch().catch(() => undefined);
      await route.fulfill({ status: 503, contentType: "text/plain", body: "응답을 받지 못했습니다." });
    });
    await page.route(receipts, (route) => route.abort());
    // The new-session text is stored until the launch has ended, whichever
    // way: the reload below must come after that, and not a moment later.
    const draftKey = `new-session:${project.id}`;
    const storedDraft = () =>
      page.evaluate((k) => (JSON.parse(localStorage.getItem("ez-code-drafts-v1") ?? "{}") as Record<string, string>)[k] ?? null, draftKey);
    await expect.poll(storedDraft).toBe(text);
    await draft.press("Enter");
    const pane = page.locator("[data-session-key]").filter({ hasText: text });
    await expect(pane).toBeVisible();
    const key = await pane.getAttribute("data-session-key");
    expect(key).toBeTruthy();
    await expect.poll(storedDraft, { timeout: 30000 }).toBeNull();
    expect(sends.prompts.filter((body) => body.includes(text))).toHaveLength(1);
    await page.unroute(FAILING_PROMPT);
    await page.unroute(receipts);
    const before = sends.prompts.length;
    await page.reload();
    const reopened = await openSession(page, key!);
    // Asked under the stored request ID, the Daemon has it: the composer is
    // empty, the prompt is in the conversation once, and nothing was sent.
    await expect(reopened.locator("article .prose-ez").last()).toContainText(DONE, { timeout: 60000 });
    await expect(reopened.locator("textarea")).toHaveValue("");
    await expect(reopened.locator("[data-message-id]").filter({ hasText: text })).toHaveCount(1);
    await expect(reopened.locator("[data-pending]")).toHaveCount(0);
    expect(sends.prompts.length).toBe(before);
  });

  await test.step("예약 편집 중 화면 폭을 바꿔도 입력한 값이 남는다", async () => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.getByRole("navigation", { name: "핵심 보기" }).getByRole("button", { name: "예약", exact: true }).click();
    await page.getByRole("button", { name: "예약 만들기", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "예약 만들기" });
    const message = dialog.getByRole("textbox", { name: "예약할 메시지" });
    const value = "화면을 바꿔도 보존할 임시 문장";
    await message.fill(value);
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 844 });
      await expect(page.getByRole("navigation", { name: "모바일 하단 탐색", includeHidden: true })).toHaveCount(width === 390 ? 1 : 0);
      await expect(message).toHaveValue(value);
    }
    await page.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();
  });
});
