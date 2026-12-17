import { expect, test, type Page } from "@playwright/test";
import { mkdtempSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Project, StateSnapshot } from "../src/lib/types";
import { openPrivateBrowser } from "./private-browser";

// Two browsers of one user, a desktop and a phone, against one Daemon: what
// is typed or pinned on one is on the other without a reload, a prompt sent
// from one empties the other's composer, and what was typed without a
// connection goes out once there is one.

function streamComplaints(page: Page): string[] {
  const seen: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" && message.text().includes("event stream")) seen.push(message.text());
  });
  return seen;
}

test("데스크톱과 휴대폰이 초안과 고정을 새로고침 없이 공유하고, 한쪽에서 보낸 글은 다른 쪽 입력란에서도 비워진다", async ({ page, browser }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  test.setTimeout(180_000);
  const shots = process.env.EZ_EXPERIENCE_SHOTS;

  // The desktop.
  await page.setViewportSize({ width: 1440, height: 900 });
  const complaints = streamComplaints(page);
  const { base, root, headers } = await openPrivateBrowser(page);
  const dir = mkdtempSync(join(root, "test-workspaces/shared-"));
  const registered = await page.request.post(base + "/api/projects", { headers, data: { directory: dir, trust: true } });
  expect(registered.ok()).toBeTruthy();
  const project: Project = await registered.json();
  const state: StateSnapshot = await (await page.request.get(base + "/api/state")).json();
  expect(state.features).toContain("shared-state-v1");
  expect(state.features).toContain("shared-state-v2");
  const sessionFor = async (title: string) => {
    const created = await page.request.post(base + "/api/sessions", {
      headers,
      data: { project: project.id, workspace: project.workspaces[0].id, provider: state.providers[0].id, agent: "build", model: "demo/demo", title },
    });
    expect(created.ok()).toBeTruthy();
    return ((await created.json()) as { key: string }).key;
  };
  const first = await sessionFor("공유 초안 하나");
  const second = await sessionFor("공유 초안 둘");
  const shared = async () =>
    (await (await page.request.get(base + "/api/shared")).json()) as {
      drafts: { session: string; text: string; revision: number }[];
      pins: { session: string; pinned: boolean; revision: number }[];
    };

  // The phone: its own storage and cookies, paired on its own.
  const phoneContext = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
  const phone = await phoneContext.newPage();
  const phoneComplaints = streamComplaints(phone);
  await openPrivateBrowser(phone);

  const composerOf = (on: Page, key: string) => on.locator(`[data-session-key="${key}"]`).locator('textarea[placeholder*="메시지"]');
  // A session's own link, as a notification opens it.
  const open = async (on: Page, key: string) => {
    await on.goto(base + "/?session=" + encodeURIComponent(key));
    await expect(composerOf(on, key)).toBeVisible();
  };
  const pinnedOnDaemon = async () => (await shared()).pins.filter((p) => p.pinned).map((p) => p.session);

  // Pinned on the desktop, pinned on the phone.
  // The status card lists a session just created, under the same title, until
  // its requests are known; its rows open the session and have no menu.
  await page.locator("section:not([data-status-surface])").getByText("공유 초안 둘", { exact: true }).first().click({ button: "right" });
  await page.getByRole("menuitem", { name: "상단 고정" }).click();
  await expect.poll(pinnedOnDaemon).toEqual([second]);
  const sessionsTab = phone.getByRole("navigation", { name: "모바일 하단 탐색" }).getByRole("button", { name: "세션", exact: true });
  await sessionsTab.click();
  const drawer = phone.getByRole("dialog", { name: "프로젝트와 세션" });
  await expect(drawer.getByRole("button", { name: /고정됨/ })).toContainText("1", { timeout: 15_000 });
  if (shots) await phone.screenshot({ path: join(shots, "mobile-shared-pin.png") });
  await phone.keyboard.press("Escape");
  await expect(drawer).toBeHidden();

  await open(page, first);
  await open(phone, first);
  const desk1 = composerOf(page, first);
  const phone1 = composerOf(phone, first);
  await expect(desk1).toBeVisible();
  await expect(phone1).toBeVisible();

  // Typed on the desktop, read on the phone.
  await desk1.fill("책상에서 쓰기 시작한 요청");
  await expect(phone1).toHaveValue("책상에서 쓰기 시작한 요청", { timeout: 15_000 });
  // Continued on the phone, read on the desktop.
  await phone1.fill("책상에서 쓰기 시작한 요청을 휴대폰에서 마무리");
  await expect(desk1).toHaveValue("책상에서 쓰기 시작한 요청을 휴대폰에서 마무리", { timeout: 15_000 });
  if (shots) {
    await page.screenshot({ path: join(shots, "desktop-shared-draft.png") });
    await phone.screenshot({ path: join(shots, "mobile-shared-draft.png") });
  }

  // Sent from the desktop: the phone's composer is emptied too, so the
  // same request cannot be sent a second time from there. The prompt itself
  // clears the Daemon's draft and the event carries the cleared row: no
  // browser sends or reads anything more for it (shared-state-v2).
  const extra: string[] = [];
  const count = (label: string) => (r: { method(): string; url(): string }) => {
    if ((r.method() === "PUT" && r.url().endsWith("/draft")) || r.url().includes("/api/shared")) extra.push(`${label} ${r.method()} ${r.url()}`);
  };
  page.on("request", count("desktop"));
  phone.on("request", count("phone"));
  await page.locator(`[data-session-key="${first}"]`).getByRole("button", { name: "메시지 전송" }).click();
  await expect(desk1).toHaveValue("");
  await expect(phone1).toHaveValue("", { timeout: 15_000 });
  // Past the pause of an unsent edit (4 s), so a late write would be seen.
  await page.waitForTimeout(5_000);
  expect(extra).toEqual([]);
  page.removeAllListeners("request");
  phone.removeAllListeners("request");
  await expect.poll(async () => (await shared()).drafts.find((d) => d.session === first)?.text).toBe("");
  const { messages } = await (await page.request.get(base + "/api/sessions/" + encodeURIComponent(first) + "/messages")).json();
  expect(messages.filter((m: { role: string }) => m.role === "user").map((m: { text: string }) => m.text)).toEqual([
    "책상에서 쓰기 시작한 요청을 휴대폰에서 마무리",
  ]);

  // Typed on the phone without a connection: it stays there, and reaches
  // the desktop once the phone is back.
  await open(phone, second);
  await open(page, second);
  const phone2 = composerOf(phone, second);
  const desk2 = composerOf(page, second);
  await phoneContext.setOffline(true);
  await phone2.fill("연결 없이 휴대폰에서 쓴 글 draft-mark-phone");
  await phone.waitForTimeout(4_000);
  await expect(desk2).toHaveValue("");
  await expect(phone2).toHaveValue("연결 없이 휴대폰에서 쓴 글 draft-mark-phone");
  await phoneContext.setOffline(false);
  await expect(desk2).toHaveValue("연결 없이 휴대폰에서 쓴 글 draft-mark-phone", { timeout: 60_000 });

  // A reload of the phone shows what the Daemon holds, not an older copy.
  await desk2.fill("책상에서 고친 글 draft-mark-desk");
  await expect(phone2).toHaveValue("책상에서 고친 글 draft-mark-desk", { timeout: 15_000 });
  await phone.reload();
  await expect(composerOf(phone, second)).toHaveValue("책상에서 고친 글 draft-mark-desk", { timeout: 15_000 });
  // The Daemon holds the marked text now (the logs are read for it at the end).
  expect(JSON.stringify(await shared())).toContain("draft-mark-desk");

  // A send whose answer is lost: the desktop gets its text back next to the
  // failed request, which it can resend under the same ID. The phone must
  // not hold that text as a plain draft, to be sent a second time.
  await page.route("**/api/sessions/" + encodeURIComponent(second) + "/prompt", (route) => route.abort());
  await page.locator(`[data-session-key="${second}"]`).getByRole("button", { name: "메시지 전송" }).click();
  await expect(desk2).toHaveValue("책상에서 고친 글 draft-mark-desk", { timeout: 15_000 });
  await expect.poll(async () => (await shared()).drafts.find((d) => d.session === second)?.text, { timeout: 15_000 }).toBe("");
  await expect(composerOf(phone, second)).toHaveValue("", { timeout: 15_000 });
  await page.waitForTimeout(6_000);
  await expect(desk2).toHaveValue("책상에서 고친 글 draft-mark-desk");
  expect((await shared()).drafts.find((d) => d.session === second)?.text).toBe("");
  // The pin made at the start is still the only one.
  expect(await pinnedOnDaemon()).toEqual([second]);

  // A draft is text nobody has sent. The two marked ones went to the Daemon
  // through the Gateway, were held there, and never left as a prompt:
  // neither role's log has them.
  for (const name of ["gateway.log", "daemon.log"]) {
    const log = readFileSync(join(root, name), "utf8");
    expect(log.length, `${name} is where the role writes`).toBeGreaterThan(0);
    expect(log.includes("draft-mark"), `${name} holds a draft`).toBe(false);
  }

  expect(complaints, "the desktop's stream").toEqual([]);
  expect(phoneComplaints.filter((text) => !text.includes("unreadable")), "the phone's stream").toEqual([]);
  await phoneContext.close();
});

test("다른 탭의 저장 알림을 아직 받지 못한 탭이 저장해도 그 탭이 바꾼 것을 덮지 않는다", async ({ page, context }) => {
  test.skip(process.env.EZ_EXPERIENCE_TEST !== "1", "Run scripts/test-stack experience");
  await page.setViewportSize({ width: 1440, height: 900 });
  const { base, root, headers } = await openPrivateBrowser(page);
  const register = async () => {
    const dir = mkdtempSync(join(root, "test-workspaces/tabs-"));
    const res = await page.request.post(base + "/api/projects", { headers, data: { directory: dir, trust: true } });
    expect(res.ok()).toBeTruthy();
    return (await res.json()) as Project;
  };
  const one = await register();
  const two = await register();

  // A second tab of the same browser (one storage) that never hears the
  // first one: its storage, focus and visibility events are held back, as
  // they are for the moment between another tab's write and its event.
  const late = await context.newPage();
  await late.setViewportSize({ width: 1440, height: 900 });
  await late.addInitScript(() => {
    const hold = (e: Event) => e.stopImmediatePropagation();
    window.addEventListener("storage", hold, true);
    window.addEventListener("focus", hold, true);
    document.addEventListener("visibilitychange", hold, true);
  });
  await late.goto(base);
  // The specs before this one leave a long, virtualized sidebar: each tab
  // narrows its own (the filter is not shared) to the two Projects.
  const narrow = (on: Page) => on.getByPlaceholder("프로젝트·세션 필터").fill("tabs-");
  const header = (on: Page, project: Project) =>
    on.getByRole("button", { name: project.name, exact: true }).and(on.locator("[aria-expanded]"));
  await narrow(late);
  await expect(header(late, two)).toHaveAttribute("aria-expanded", "true");
  await page.reload();
  await narrow(page);
  await expect(header(page, one)).toHaveAttribute("aria-expanded", "true");

  await header(page, one).click();
  await expect(header(page, one)).toHaveAttribute("aria-expanded", "false");
  // The late tab still shows the first Project open, and stores a change of its own.
  await expect(header(late, one)).toHaveAttribute("aria-expanded", "true");
  await header(late, two).click();

  const stored = async () =>
    Object.keys(
      (JSON.parse((await page.evaluate(() => localStorage.getItem("ez-code-ui-v5"))) ?? "{}").state?.collapsedProjects ?? {}) as Record<string, boolean>,
    ).sort();
  await expect.poll(stored).toEqual([one.id, two.id].sort());
  // Each tab shows both: the late one took over what it kept.
  await expect(header(late, one)).toHaveAttribute("aria-expanded", "false");
  await expect(header(page, two)).toHaveAttribute("aria-expanded", "false");
  await late.close();
});
