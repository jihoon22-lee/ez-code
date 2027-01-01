// Starting work, in the built app: making a Worktree for a session takes a while,
// and the user may look at something else meanwhile; a schedule leads to the
// session it last worked in.
import { expect, test, type Browser, type Page, type Request } from "@playwright/test";
import type { Schedule } from "../src/lib/schedules";
import type { Session } from "../src/lib/types";
import { hitOverlaps } from "./hit-overlaps";
import { screenReply, screenWorld, type ScreenWorld } from "./screen-fixture";
import { openScreen } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

test.describe.configure({ mode: "parallel" });

const NEW = "oc~ses_new";
const TEXT = "결제 재시도 간격을 지수로 늘리고, 실패 이유를 로그에 남겨 줘.";

/** Requests for a session wait until the spec answers them. */
async function open(browser: Browser, world: ScreenWorld, phone = false) {
  const opened = await openScreen(browser, world, {
    phone, ready: "메시지 보내기",
    // Every session has the conversation of the world, and the new one has a message in its queue.
    reply: (request, url) => {
      if (request.method() !== "GET") return undefined;
      const path = decodeURIComponent(url.pathname);
      if (path === `/api/sessions/${NEW}/queue`) {
        return { items: [{ id: "q1", session: NEW, project: "pay", workspace: "pay-w9", epoch: "e", generation: "g", text: TEXT, state: "waiting", revision: 1, reason: "prepare" }], revision: 1 };
      }
      if (path === `/api/sessions/${NEW}/messages`) return { epoch: world.snapshot.providers[0].epoch, revision: 1, messages: [] };
      const key = /^\/api\/sessions\/([^/]+)\//.exec(path)?.[1];
      return key && key !== world.focus ? screenReply(world, new URL(path.replace(key, world.focus) + url.search, url)) : undefined;
    },
  });
  const { page } = opened;
  const asked: { body: ReturnType<Request["postDataJSON"]>; answer: (status: number, json: unknown) => Promise<void> }[] = [];
  await page.route("**/api/sessions", (route) => {
    const request = route.request();
    if (request.method() !== "POST") return route.fallback();
    asked.push({ body: request.postDataJSON(), answer: (status, json) => route.fulfill({ status, json }) });
  });
  return { ...opened, asked };
}

/** What lies outside the screen, or makes the page scroll sideways. */
const outside = (page: Page) => page.evaluate(() => {
  const controls = document.querySelector('[role="main"]')!.querySelectorAll("button, select, input, textarea");
  if (!controls.length) return ["no controls"];
  return [
    document.documentElement.scrollWidth > innerWidth ? "the page scrolls sideways" : "",
    ...Array.from(controls, (el) => {
      const { left, right } = el.getBoundingClientRect();
      return left < 0 || right > innerWidth ? `${el.getAttribute("aria-label") ?? el.textContent}: ${left}–${right}` : "";
    }),
  ].filter(Boolean);
});

const field = (page: Page) => page.getByRole("textbox", { name: "새 세션 첫 프롬프트" });
const own = (page: Page) => page.getByRole("checkbox", { name: "새 Worktree에서 시작" });
const making = (page: Page) => page.getByRole("status").filter({ hasText: "Worktree를 만들어" });
const start = (page: Page) => page.getByRole("button", { name: "새 세션", exact: true }).click();

test("새 Worktree에서 시작한 세션은 다른 화면을 보는 동안에도 만들어지고, 알림에서 연다", async ({ browser }) => {
  const world = screenWorld(Date.now(), daemonFeatures());
  const { page, tell, asked } = await open(browser, world);
  await start(page);
  await expect(field(page)).toBeFocused();
  await field(page).fill(TEXT);
  await own(page).check();
  await page.getByRole("textbox", { name: "브랜치 이름" }).fill("feat/backoff");
  await page.keyboard.press("Enter"); // in the name: nothing is sent from there
  await field(page).press("Enter");
  await expect(making(page)).toBeVisible();
  await expect(field(page)).toBeFocused();
  await field(page).press("Enter");
  expect(asked).toHaveLength(1);
  expect(asked[0].body).toMatchObject({ project: "pay", worktree: { branch: "feat/backoff" }, text: TEXT, requestId: expect.stringMatching(/^[0-9a-f]{32}$/) });

  // The conversation that is looked at meanwhile stays where it is.
  const title = page.locator('[data-tab-key] [role="tab"][aria-selected="true"]');
  const other = world.snapshot.sessions.find((s) => s.key === world.tabs[1])!;
  await page.locator(`#left-sidebar [data-sidebar-session="${other.key}"] [data-open-session]`).click();
  await expect(title).toContainText(other.title);
  await start(page);
  await expect(making(page)).toBeVisible();
  await expect(field(page)).toHaveValue(TEXT);
  await expect(own(page)).toBeChecked();
  await page.locator(`#left-sidebar [data-sidebar-session="${other.key}"] [data-open-session]`).click();
  await expect(title).toContainText(other.title);

  const pay = world.snapshot.projects.find((p) => p.id === "pay")!;
  const made: Session = { ...other, key: NEW, native: "ses_new", project: "pay", workspace: "pay-w9", title: TEXT.slice(0, 60), status: "idle", updated: Date.now() };
  pay.workspaces.push({ id: "pay-w9", host: "local", directory: "/work/pay-backoff", branch: "feat/backoff" });
  world.snapshot.sessions.push(made);
  await tell(["projects", world.snapshot.projects], ["session", made]);
  await asked[0].answer(200, { key: NEW, workspace: "pay-w9", queued: true, readOnlyReview: false });
  await expect(page.getByText("새 세션을 만들었습니다")).toBeVisible();
  await expect(title).toContainText(other.title);
  await page.getByRole("button", { name: "세션 열기" }).click();
  await expect(title).toContainText(made.title);
  // The Daemon has the first message: it waits in the queue, and is not sent from here too.
  await expect(page.getByRole("group", { name: "대기 중인 후속 요청" })).toContainText(TEXT);
  await expect(page.locator("[data-pending]")).toHaveCount(0);
  // And the conversation does not ask for a first message meanwhile.
  await expect(page.getByText("대화를 시작하세요")).toHaveCount(1);
  await expect(page.getByText("대화를 시작하세요")).toBeHidden();

  await start(page);
  await expect(field(page)).toHaveValue("");
  await expect(making(page)).toHaveCount(0);
});

test("메뉴나 이슈에서 열어도 바로 쓸 수 있고, 이슈는 쓰던 글 뒤에 붙고 고른 것은 그대로다", async ({ browser }) => {
  const world = screenWorld(Date.now(), daemonFeatures());
  const { page, asked } = await open(browser, world);
  const issue = { number: 12, title: "재시도 간격이 늘 같습니다", state: "open", author: "octo", url: "https://github.com/acme/pay/issues/12" };
  await page.route("**/github/connection", (route) => route.fulfill({ json: { host: "github.com", repository: "acme/pay", status: "ready", registered: true } }));
  await page.route("**/github/issues", (route) =>
    route.fulfill({ json: route.request().postDataJSON().number ? { item: { ...issue, body: "1초마다 다시 보냅니다.\n".repeat(40) } } : { items: [issue] } }));

  await page.getByRole("button", { name: "결제 서비스 메뉴", exact: true }).click();
  await page.getByRole("menuitem", { name: "새 세션", exact: true }).click();
  await expect(field(page)).toBeFocused();
  const typed = Array.from({ length: 30 }, (_, i) => `${i + 1}번 결제부터 재현해 줘`).join("\n");
  await page.keyboard.insertText(typed);
  await page.getByRole("combobox", { name: "에이전트 모드 선택" }).selectOption("plan");

  await page.getByRole("tablist", { name: "도구" }).getByRole("tab", { name: "GitHub" }).click();
  await page.getByRole("button", { name: "이슈", exact: true }).click();
  await page.getByRole("button", { name: new RegExp(issue.title) }).click();
  await page.getByRole("button", { name: "세션 시작", exact: true }).click();
  await expect(field(page)).toBeFocused();
  const now = await field(page).evaluate((el: HTMLTextAreaElement) => {
    const line = parseFloat(getComputedStyle(el).lineHeight);
    const caret = (el.value.slice(0, el.selectionStart).split("\n").length - 1) * line;
    return { before: el.value.slice(0, el.selectionStart), after: el.value.slice(el.selectionStart), seen: el.scrollTop <= caret && caret + line <= el.scrollTop + el.clientHeight };
  });
  expect(now).toMatchObject({ before: `${typed}\n\n`, after: expect.stringMatching(/^이슈 #12 ‘재시도 간격이 늘 같습니다’의 내용을/), seen: true });
  await expect(page.getByRole("combobox", { name: "에이전트 모드 선택" })).toHaveValue("plan");
  expect(asked).toHaveLength(0);
});

for (const width of [390, 320]) {
  test(`휴대폰 ${width}px: 긴 이름과 모든 선택이 화면 안에 있고, 시작하지 못한 까닭이 그 자리에 남는다`, async ({ browser }) => {
    const world = screenWorld(Date.now(), daemonFeatures());
    const pay = world.snapshot.projects.find((p) => p.id === "pay")!;
    pay.name = "결제 서비스와 정산, 환불을 모두 맡는 아주 긴 이름의 저장소";
    pay.auto = true;
    for (const w of pay.workspaces) w.branch &&= `feature/${"아주-긴-브랜치-이름-".repeat(6)}${w.id}`;
    const { page, asked } = await open(browser, world, true);
    await page.setViewportSize({ width, height: 740 });
    await start(page);
    await own(page).check();
    await field(page).fill(TEXT);
    expect(await outside(page)).toEqual([]);
    expect(await hitOverlaps(page)).toEqual([]);

    const go = page.getByRole("button", { name: "세션 시작 및 전송" });
    await go.tap();
    await expect(making(page)).toBeVisible();
    await asked[0].answer(409, { error: "이 작업 경로의 관리 Worktree 여덟 개를 정리한 뒤 추가하세요." });
    await expect(page.getByText("여덟 개를 정리한 뒤")).toBeInViewport();
    await expect(making(page)).toHaveCount(0);
    expect(await hitOverlaps(page)).toEqual([]);
    await page.getByRole("button", { name: "Worktree 목록 보기" }).tap();
    await expect(page.getByRole("dialog", { name: "Worktree 목록" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(field(page)).toHaveValue(TEXT);
    await go.tap();
    await expect(making(page)).toBeVisible();
    expect(asked[1].body.requestId).not.toBe(asked[0].body.requestId);
  });
}

/** Schedules of the world: one with a session of its own, one that gives a task to new sessions, one whose session is gone. */
function schedules(world: ScreenWorld, now: number): Schedule[] {
  const { sessions } = world.snapshot;
  const own = sessions.find((s) => s.key === world.focus)!;
  const other = sessions.find((s) => world.snapshot.progress[s.key]?.state === "working" && s.project === own.project && s.key !== own.key) ?? sessions.find((s) => s.key !== own.key)!;
  const task = world.work.find((p) => p.project === own.project)!.tasks[0];
  const base: Schedule = {
    id: "sch_1", project: own.project, workspace: own.workspace, session: own.key, provider: "", agent: "", model: "", title: "아침마다 시험을 돌리고 결과를 정리하는 아주 긴 이름의 예약",
    text: "밤새 바뀐 것을 확인해 줘", repeat: "weekly", days: 62, minute: 540, at: 0, enabled: true, next: now + 86_400_000, created: 1, updated: 1,
    lastAt: now - 3_600_000, lastStatus: "passed", lastDetail: "세션이 응답을 기다리고 있어 건너뛰었습니다.", lastSession: own.key,
  };
  return [
    base,
    { ...base, id: "sch_2", session: "", provider: "oc", model: "anthropic/claude-sonnet-4-5", agent: "build", title: "", text: "", task: task.id, worktree: true, repeat: "interval", every: 90, maxRuns: 10, runs: 3, lastStatus: "queued", lastDetail: "", lastSession: other.key },
    { ...base, id: "sch_3", session: "oc~ses_gone", title: "지워진 세션의 예약", repeat: "daily", enabled: false, next: 0, lastStatus: "failed", lastDetail: "대상 세션을 찾을 수 없습니다.", lastSession: "", attention: { code: "deleted", message: "대상 세션이 삭제되었습니다." } },
  ];
}

for (const size of ["desktop", 390, 320] as const) {
  test(`예약 카드(${size}): 마지막 세션이 지금 무엇을 하는지 보이고, 누르면 그 세션이 열린다`, async ({ browser }) => {
    const now = Date.now();
    const world = screenWorld(now, daemonFeatures());
    for (const s of world.snapshot.sessions) s.title += ", 그리고 그 밖에 함께 고칠 것들을 모두 적은 긴 제목";
    const { page, shot, tell } = await openScreen(browser, world, {
      phone: size !== "desktop", ready: "메시지 보내기",
      reply: (request, url) => {
        if (request.method() !== "GET") return undefined;
        const path = decodeURIComponent(url.pathname);
        if (path === "/api/schedules") return { timezone: "Asia/Seoul", offset: 540, now, schedules: schedules(world, now) };
        const key = /^\/api\/sessions\/([^/]+)\//.exec(path)?.[1];
        return key && key !== world.focus ? screenReply(world, new URL(path.replace(key, world.focus) + url.search, url)) : undefined;
      },
    });
    if (size === "desktop") {
      await page.getByRole("navigation", { name: "핵심 보기" }).getByRole("button", { name: "예약", exact: true }).click();
    } else {
      await page.setViewportSize({ width: size, height: 844 });
      await page.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션", exact: true }).tap();
      await page.getByRole("button", { name: "예약", exact: true }).tap();
    }
    const cards = page.getByRole("list", { name: "예약 목록" }).getByRole("listitem");
    await expect(cards).toHaveCount(3);
    await shot(`schedules-${size}`);
    expect(await outside(page)).toEqual([]);
    if (size !== "desktop") expect(await hitOverlaps(page, '[role="main"]')).toEqual([]);

    const [own, , gone] = schedules(world, now);
    const line = cards.first().locator('[data-schedule-field="session"]');
    await expect(line).toContainText("응답 필요");
    await expect(cards.first().locator('[data-schedule-field="last"]')).toContainText("응답을 기다리고 있어 건너뛰었습니다.");
    await expect(cards.first().locator('[data-schedule-field="last-session"]')).toHaveCount(0);
    await expect(cards.last().locator('[data-schedule-field="session"]')).toHaveCount(0);
    await expect(cards.last()).toContainText(gone.attention!.message);
    await tell(["progress", { key: own.session, summary: { state: "working", started: now } }]);
    await expect(line).toContainText("실행 중");

    const last = schedules(world, now)[1].lastSession;
    await cards.nth(1).locator('[data-schedule-field="last-session"] button').click();
    await expect.poll(() => page.evaluate(() => JSON.parse(localStorage.getItem("ez-code-ui-v5")!).state.layout.left.active)).toBe(last);
    await expect(page.locator("[data-conversation-history]")).toBeVisible();
  });
}
