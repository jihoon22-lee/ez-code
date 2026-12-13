import { expect, test, type Locator, type Page, type Route } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// Run by scripts/schedule-test.py (the schedule suite of scripts/test-stack)
// on an isolated instance whose Providers answer from the harness's fixture
// model. EZ_SCHEDULE_LIVE names one fresh idle session per pinned version and
// the message each one's schedule sends; the message carries the harness's
// marker, so the fixture counts the requests it causes. The harness starts
// this spec with no schedules, and this spec leaves none.

const shots = process.env.EZ_SCHEDULE_SCREENSHOTS;
const enabled = () => process.env.EZ_CODE_TEST_SCHEDULE === "1";

interface LiveSession {
  provider: string;
  version: string;
  key: string;
  title: string;
  project: string;
  workspace: string;
  /** The harness's marker word for this session's schedule. */
  mark: string;
  /** The schedule's message: the harness's marker prompt with `mark`. */
  text: string;
}

interface Live {
  marker: string;
  sessions: LiveSession[];
}

function live(): Live {
  const data = JSON.parse(process.env.EZ_SCHEDULE_LIVE ?? "") as Live;
  expect(data.sessions.length, "one session per pinned version").toBeGreaterThanOrEqual(2);
  for (const s of data.sessions) expect(s.text.startsWith(data.marker), `${s.version}: the message starts with the marker`).toBe(true);
  return data;
}

async function shot(page: Page, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  // Toasts from earlier steps would cover the state being shown.
  const close = page.getByRole("button", { name: "알림 닫기" });
  while ((await close.count()) > 0) await close.first().evaluate((el) => (el as HTMLElement).click());
  await expect(close).toHaveCount(0);
  // The dialogs fade and scale in: a still frame, without waiting a fixed time.
  await page.screenshot({ path: join(shots, `${name}.png`), animations: "disabled" });
}

/** A time of day about twelve hours from the Daemon's clock, so a daily or weekly schedule made for it never comes due here. */
async function farTime(page: Page, base: string): Promise<string> {
  const res = await page.request.get(`${base}/api/schedules`);
  expect(res.ok()).toBeTruthy();
  const { now, offset } = (await res.json()) as { now: number; offset: number };
  expect(Number.isFinite(now) && Number.isFinite(offset), "GET /api/schedules has now and offset").toBe(true);
  const minute = (((Math.floor(now / 60_000) + offset) % 1440) + 1440) % 1440;
  return minute < 12 * 60 ? "23:59" : "00:01";
}

/** The screen's own scroller and the page are no wider than the window. */
async function noSidewaysScroll(page: Page, inside: Locator) {
  const overflow = await inside.evaluate((node) => {
    // The nearest scroller around the list: the screen's own.
    let pane: HTMLElement | null = node.parentElement;
    while (pane && !["auto", "scroll"].includes(getComputedStyle(pane).overflowY)) pane = pane.parentElement;
    return {
      page: document.documentElement.scrollWidth - window.innerWidth,
      pane: pane ? pane.scrollWidth - pane.clientWidth : 0,
    };
  });
  expect(overflow.page, "the page does not scroll sideways").toBeLessThanOrEqual(0);
  expect(overflow.pane, "the scroller does not scroll sideways").toBeLessThanOrEqual(0);
}

async function withinWidth(page: Page, el: Locator, what: string) {
  const box = await el.boundingBox();
  const width = page.viewportSize()!.width;
  expect(box, `${what} is laid out`).not.toBeNull();
  expect(box!.x, `${what} starts inside the screen`).toBeGreaterThanOrEqual(0);
  expect(box!.x + box!.width, `${what} ends inside the screen`).toBeLessThanOrEqual(width + 0.5);
}

async function withinScreen(page: Page, el: Locator, what: string) {
  await withinWidth(page, el, what);
  const box = (await el.boundingBox())!;
  const height = page.viewportSize()!.height;
  expect(box.y, `${what} starts inside the screen`).toBeGreaterThanOrEqual(0);
  expect(box.y + box.height, `${what} ends above the bottom of the screen`).toBeLessThanOrEqual(height + 0.5);
}

/** Sets the weekly day buttons to exactly `days` (their labels: 월, 화, …). */
async function chooseDays(dialog: Locator, days: string[]) {
  const group = dialog.getByRole("group", { name: "요일" });
  await expect(group).toBeVisible();
  for (const day of ["월", "화", "수", "목", "금", "토", "일"]) {
    const button = group.getByRole("button", { name: day, exact: true });
    const want = days.includes(day) ? "true" : "false";
    if ((await button.getAttribute("aria-pressed")) !== want) await button.click();
    await expect(button).toHaveAttribute("aria-pressed", want);
  }
}

/** Fills the open new-schedule dialog for an existing session, daily at `time`, and saves. */
async function fillAndSave(dialog: Locator, s: LiveSession, name: string, time: string) {
  await dialog.getByRole("textbox", { name: "이름 (선택)" }).fill(name);
  await dialog.getByRole("textbox", { name: "예약할 메시지" }).fill(s.text);
  const target = dialog.getByRole("radiogroup", { name: "대상" }).getByRole("radio", { name: "기존 세션" });
  await target.click();
  await expect(target).toHaveAttribute("aria-checked", "true");
  const session = dialog.getByRole("combobox", { name: "세션 선택" });
  await session.selectOption(s.key);
  await expect(session).toHaveValue(s.key);
  const daily = dialog.getByRole("radiogroup", { name: "반복" }).getByRole("radio", { name: "매일", exact: true });
  await daily.click();
  await expect(daily).toHaveAttribute("aria-checked", "true");
  await dialog.getByLabel("실행 시각").fill(time);
  await expect(dialog.getByLabel("실행 시각")).toHaveValue(time);
  await dialog.getByRole("button", { name: "예약 만들기", exact: true }).click();
  await expect(dialog).toHaveCount(0, { timeout: 15_000 });
}

interface Message {
  role: string;
  text: string;
}

test.describe("예약", () => {
  test.skip(!enabled(), "Run scripts/test-stack schedule");

  test("예약: 만들기, 편집, 끄고 켜기, 지금 실행, 세션 메뉴에서 만들기, 모바일 390×844, 삭제", async ({ page }) => {
    test.setTimeout(300_000);
    // Every action and read is bounded; the longer waits below say their own.
    page.setDefaultTimeout(15_000);
    const { sessions } = live();
    const [first, second] = sessions;
    await page.emulateMedia({ colorScheme: "dark" });
    await page.setViewportSize({ width: 1440, height: 900 });
    const { base } = await openPrivateBrowser(page);

    // The sidebar's 예약 entry opens the screen, empty.
    await page.getByRole("navigation", { name: "핵심 보기" }).getByRole("button", { name: "예약", exact: true }).click();
    await expect(page.getByRole("heading", { name: "예약", exact: true })).toBeVisible();
    await expect(page.getByText("예약이 없습니다", { exact: true })).toBeVisible({ timeout: 15_000 });

    const time = await farTime(page, base);
    const list = page.getByRole("list", { name: "예약 목록" });
    const card = (name: string) => list.getByRole("listitem", { name, exact: true });
    const field = (c: Locator, name: string) => c.locator(`[data-schedule-field="${name}"]`);

    // Create: an existing session, daily, far from now.
    const firstName = `${first.version} 브라우저 예약`;
    await page.getByRole("button", { name: "예약 만들기", exact: true }).click();
    const create = page.getByRole("dialog", { name: "예약 만들기" });
    await expect(create).toBeVisible();
    await fillAndSave(create, first, firstName, time);
    const one = card(firstName);
    await expect(one).toBeVisible({ timeout: 15_000 });
    await expect(field(one, "repeat")).toHaveText(`매일 ${time}`);
    await expect(field(one, "target")).toHaveText(`세션 · ${first.title}`);
    await expect(field(one, "next").locator("time")).toBeVisible();
    await expect(field(one, "last")).toHaveText("아직 실행하지 않음");
    await shot(page, "schedule-list-desktop");

    // Edit: weekly on two days.
    await one.getByRole("button", { name: "편집", exact: true }).click();
    const edit = page.getByRole("dialog", { name: "예약 편집" });
    await expect(edit).toBeVisible();
    await expect(edit.getByRole("textbox", { name: "예약할 메시지" })).toHaveValue(first.text);
    await expect(edit.getByRole("combobox", { name: "세션 선택" })).toHaveValue(first.key);
    await shot(page, "schedule-dialog-desktop");
    const weekly = edit.getByRole("radiogroup", { name: "반복" }).getByRole("radio", { name: "매주", exact: true });
    await weekly.click();
    await expect(weekly).toHaveAttribute("aria-checked", "true");
    await chooseDays(edit, ["월", "수"]);
    await edit.getByRole("button", { name: "저장", exact: true }).click();
    await expect(edit).toHaveCount(0, { timeout: 15_000 });
    await expect(field(one, "repeat")).toHaveText(`매주 월·수 ${time}`, { timeout: 15_000 });
    await expect(field(one, "next").locator("time")).toBeVisible();

    // Off, then on again.
    await one.getByRole("switch", { name: "예약 끄기" }).click();
    await expect(one.getByRole("switch", { name: "예약 켜기" })).toHaveAttribute("aria-checked", "false", { timeout: 15_000 });
    await expect(field(one, "next")).toHaveText("꺼짐");
    await one.getByRole("switch", { name: "예약 켜기" }).click();
    await expect(one.getByRole("switch", { name: "예약 끄기" })).toHaveAttribute("aria-checked", "true", { timeout: 15_000 });
    await expect(field(one, "next").locator("time")).toBeVisible();

    // 지금 실행: queued, and the session runs the prompt once and is idle again.
    await one.getByRole("button", { name: "지금 실행", exact: true }).click();
    await expect(page.locator("[data-toast-host]").getByText("실행 대기열에 넣었습니다", { exact: true })).toBeVisible({ timeout: 15_000 });
    await expect(field(one, "last")).toContainText("실행 대기열에 넣음", { timeout: 15_000 });
    const conversation = async () => {
      const [res, state] = await Promise.all([
        page.request.get(`${base}/api/sessions/${encodeURIComponent(first.key)}`),
        page.request.get(`${base}/api/state`),
      ]);
      if (!res.ok() || !state.ok()) return { status: `HTTP ${res.status()} ${state.status()}`, messages: [] as Message[] };
      const data = (await res.json()) as { messages: Message[] };
      const rows = ((await state.json()) as { sessions: { key: string; status: string }[] }).sessions;
      return { status: rows.find((row) => row.key === first.key)?.status ?? "missing", messages: data.messages };
    };
    await expect
      .poll(
        async () => {
          const { status, messages } = await conversation();
          const at = messages.findIndex((m) => m.role === "user" && m.text.includes(first.mark));
          const answered = at >= 0 && messages.slice(at + 1).some((m) => m.role === "assistant");
          // A finished run leaves "succeeded" until a list read says "idle".
          const settled = ["running", "busy", "retry"].includes(status) || status.startsWith("HTTP") || status === "missing" ? status : "settled";
          return `${at >= 0 ? "sent" : "not sent"} ${answered ? "answered" : "unanswered"} ${settled}`;
        },
        { timeout: 120_000, intervals: [500, 1000, 2000] },
      )
      .toBe("sent answered settled");
    const { messages } = await conversation();
    expect(messages.filter((m) => m.role === "user" && m.text.includes(first.mark)), "the prompt reached the session once").toHaveLength(1);
    // The due time is the weekly one still: 지금 실행 does not move it.
    await expect(one.getByRole("switch", { name: "예약 끄기" })).toHaveAttribute("aria-checked", "true");

    // The second version's session: 예약 만들기 from its sidebar menu opens the dialog for it.
    const filter = page.getByRole("textbox", { name: "프로젝트 및 세션 필터" });
    await filter.fill(second.title);
    const row = page.locator(`[data-sidebar-session="${second.key}"]`);
    await expect(row).toBeVisible({ timeout: 15_000 });
    await row.click({ button: "right", position: { x: 60, y: 10 } });
    await page.getByRole("menu").getByRole("menuitem", { name: "예약 만들기" }).click();
    const fromMenu = page.getByRole("dialog", { name: "예약 만들기" });
    await expect(fromMenu).toBeVisible({ timeout: 15_000 });
    await expect(fromMenu.getByRole("radiogroup", { name: "대상" }).getByRole("radio", { name: "기존 세션" })).toHaveAttribute("aria-checked", "true");
    await expect(fromMenu.getByRole("combobox", { name: "세션 선택" })).toHaveValue(second.key);
    const secondName = `${second.version} 세션 메뉴 예약`;
    await fillAndSave(fromMenu, second, secondName, time);
    await page.getByRole("button", { name: "검색어 지우기" }).click();
    await expect(filter).toHaveValue("");
    const two = card(secondName);
    await expect(two).toBeVisible({ timeout: 15_000 });
    await expect(field(two, "repeat")).toHaveText(`매일 ${time}`);
    await expect(field(two, "target")).toHaveText(`세션 · ${second.title}`);
    await expect(list.getByRole("listitem")).toHaveCount(2);

    // A phone: one column, nothing wider than the screen.
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.getByRole("heading", { name: "예약", exact: true })).toBeVisible();
    await expect(list).toBeVisible();
    await noSidewaysScroll(page, list);
    for (const c of [one, two]) await withinWidth(page, c, "a schedule card");
    await shot(page, "schedule-list-mobile");
    await page.getByRole("button", { name: "예약 만들기", exact: true }).click();
    const phoneDialog = page.getByRole("dialog", { name: "예약 만들기" });
    await expect(phoneDialog).toBeVisible();
    await withinScreen(page, phoneDialog, "the dialog");
    const dialogOverflow = await phoneDialog.evaluate((node) => ({
      page: document.documentElement.scrollWidth - window.innerWidth,
      // The dialog and every scroller in it.
      dialog: Math.max(
        node.scrollWidth - node.clientWidth,
        ...[...node.querySelectorAll<HTMLElement>("*")]
          .filter((el) => ["auto", "scroll"].includes(getComputedStyle(el).overflowX))
          .map((el) => el.scrollWidth - el.clientWidth),
      ),
    }));
    expect(dialogOverflow.page, "the page does not scroll sideways with the dialog open").toBeLessThanOrEqual(0);
    expect(dialogOverflow.dialog, "the dialog does not scroll sideways").toBeLessThanOrEqual(0);
    await shot(page, "schedule-dialog-mobile");
    await phoneDialog.getByRole("button", { name: "취소", exact: true }).click();
    await expect(phoneDialog).toHaveCount(0);

    // Delete both through the confirm dialog: the empty state again.
    for (const name of [firstName, secondName]) {
      await card(name).getByRole("button", { name: "삭제", exact: true }).click();
      const confirm = page.getByRole("dialog", { name: "예약 삭제" });
      await expect(confirm).toBeVisible();
      await expect(confirm).toContainText(name);
      await confirm.getByRole("button", { name: "삭제", exact: true }).click();
      await expect(confirm).toHaveCount(0, { timeout: 15_000 });
      await expect(card(name)).toHaveCount(0, { timeout: 15_000 });
    }
    await expect(page.getByText("예약이 없습니다", { exact: true })).toBeVisible({ timeout: 15_000 });
    const left = (await (await page.request.get(`${base}/api/schedules`)).json()) as { schedules: unknown[] };
    expect(left.schedules).toEqual([]);

    // The edit dialog for a schedule whose Provider is not online. No Provider is stopped here:
    // the list answer gets one more schedule, naming a Provider the Daemon does not run, and
    // nothing is saved, so the Daemon still holds no schedules.
    const orphanName = "Provider 없는 예약";
    const orphan = {
      id: "sch_00000000deadbeef",
      project: first.project,
      workspace: first.workspace,
      session: "",
      provider: "retired-provider",
      agent: "build",
      model: "retired/model",
      title: orphanName,
      text: "화면 확인용 예약",
      repeat: "daily",
      days: 0,
      minute: 12 * 60,
      at: 0,
      enabled: false,
      next: 0,
      created: 1,
      updated: 1,
      lastAt: 0,
      lastStatus: "",
      lastDetail: "",
      lastSession: "",
    };
    const withOrphan = async (route: Route) => {
      if (route.request().method() !== "GET") return route.fallback();
      const res = await route.fetch();
      const body = (await res.json()) as { schedules: unknown[] };
      return route.fulfill({ response: res, json: { ...body, schedules: [...body.schedules, orphan] } });
    };
    const isList = (url: URL) => url.pathname === "/api/schedules";
    await page.route(isList, withOrphan);
    try {
      for (const [size, label] of [
        [{ width: 1440, height: 900 }, "desktop"],
        [{ width: 390, height: 844 }, "mobile"],
      ] as const) {
        await page.setViewportSize(size);
        await page.getByRole("button", { name: "새로고침", exact: true }).click();
        await expect(card(orphanName)).toBeVisible({ timeout: 15_000 });
        await card(orphanName).getByRole("button", { name: "편집", exact: true }).click();
        const stale = page.getByRole("dialog", { name: "예약 편집" });
        await expect(stale).toBeVisible();
        // Each choice of a new session has a label on screen, and that label is its name.
        for (const name of ["프로젝트", "작업 경로", "Provider", "모델", "에이전트 모드"]) {
          const choice = stale.getByRole("combobox", { name, exact: true });
          await expect(choice, `${label}: the ${name} choice is named by its label`).toBeVisible();
          const shown = stale.locator("label", { has: page.getByRole("combobox", { name, exact: true }) }).getByText(name, { exact: true });
          await expect(shown, `${label}: the ${name} label is shown`).toBeVisible();
          const [box, text] = [await choice.boundingBox(), await shown.boundingBox()];
          expect(text!.y + text!.height, `${label}: the ${name} label sits above its box`).toBeLessThanOrEqual(box!.y + 1);
        }
        const provider = stale.getByRole("combobox", { name: "Provider", exact: true });
        await expect(provider).toHaveValue("retired-provider");
        await expect(provider.locator("option:checked")).toHaveText("retired-provider (지금 사용할 수 없음)");
        await expect(stale.getByRole("combobox", { name: "모델", exact: true })).toHaveValue("retired/model");
        await expect(stale.getByRole("combobox", { name: "에이전트 모드", exact: true })).toHaveValue("build");
        const note = stale.getByRole("note");
        await expect(note).toContainText("이 예약의 Provider가 지금 실행 중이 아닙니다");
        await withinScreen(page, stale, "the dialog");
        await withinWidth(page, note, "the notice");
        if (label === "mobile") {
          const sideways = await stale.evaluate((node) => document.documentElement.scrollWidth - window.innerWidth + Math.max(0, node.scrollWidth - node.clientWidth));
          expect(sideways, "nothing scrolls sideways in the dialog").toBeLessThanOrEqual(0);
        }
        await shot(page, `schedule-edit-unavailable-${label}`);
        // The notice makes the dialog taller than a phone screen: its buttons are reached by scrolling it.
        const save = stale.getByRole("button", { name: "저장", exact: true });
        await save.scrollIntoViewIfNeeded();
        await expect(save).toBeInViewport({ ratio: 1 });
        await save.click({ trial: true });
        await stale.getByRole("button", { name: "취소", exact: true }).click();
        await expect(stale).toHaveCount(0);
      }
    } finally {
      await page.unroute(isList, withOrphan);
    }
  });
});
