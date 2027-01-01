import { expect, test, type Locator, type Page } from "@playwright/test";
import type { TransferApproval, TransferPart } from "../src/lib/project-boundary";
import type { AttentionItem, ProjectAccess, ProjectAuto } from "../src/lib/types";
import { screenWorld, type ScreenWorld } from "./screen-fixture";
import { openScreen } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

// The cards that ask for a permission, the one above the composer about what a
// message takes along, the question before a Project goes on without asking, and
// the settings where all that is taken back, in the built app: with names and
// commands as long as they get, on a phone, and with the keyboard alone.
//
// EZ_CODE_SCREEN_SHOTS    a folder for a picture of each screen

const LONG = "여러 팀이 함께 쓰는 아주 긴 이름의 공용 문서와 디자인 자산 저장소 (2026년 하반기 개편판, 보관용 사본 포함) v2";
const UNBROKEN = "shared-documentation-and-design-assets-monorepo-archive-2026h2";
const COMMAND = `cp /work/${UNBROKEN}/${"components/".repeat(8)}button.css . && grep -rn "${"결제 재시도 간격 ".repeat(6)}" /work/docs`;
const settings: ProjectAccess = {
  access: [
    { target: "docs", name: LONG, kind: "use", created: Date.UTC(2026, 11, 28) },
    { target: "auth", name: UNBROKEN, kind: "send", created: Date.UTC(2026, 11, 30) },
  ],
  unknown: Date.UTC(2026, 11, 30),
  earlier: {
    projects: [{ id: "g", project: "pay", provider: "oc", target: "data", targetName: "데이터 파이프라인", workspace: "data-w0",
      directory: `/work/${UNBROKEN}/${UNBROKEN}`, files: true, shell: true, created: Date.UTC(2026, 9, 2) }],
    sessions: [],
  },
  checks: [{ provider: "oc", active: 3, basic: 0, pending: 0 }, { provider: "ext", active: 0, basic: 3, pending: 0 }],
};

function world(change: Partial<AttentionItem>): ScreenWorld {
  const made = screenWorld(Date.now(), daemonFeatures());
  Object.assign(made.inbox[0], { title: "shell", resources: [COMMAND], saveResources: undefined, boundary: "project" }, change);
  return made;
}
const uses = () => world({
  boundaryTargets: [{ id: "docs", name: LONG }, { id: "auth", name: UNBROKEN }], decisions: ["access", "once", "session", "project", "reject"],
});
const unknown = () => world({ boundaryUnknown: true, boundaryExpression: `$${"OUTPUT_DIRECTORY_".repeat(5)}ROOT`, decisions: ["unknown", "once", "reject"] });

const part = (target: string, targetName: string, value: string, bytes: number, more: Partial<TransferPart> = {}): TransferPart =>
  ({ kind: "file", value, sourceWorkspace: `${target}-w0`, target, targetName, bytes, included: bytes, ...more });
const attached = [
  part("docs", LONG, `guide/${UNBROKEN}/${"components/".repeat(6)}api.md`, 12 * 1024),
  part("auth", UNBROKEN, "README.md", 3 * 1024),
  part("auth", UNBROKEN, "cc~ses_011", 400 * 1024, { kind: "session", sourceName: `${"검색 색인 재구성 ".repeat(8)}결과`, included: 256 * 1024, partial: true }),
];
/** The session has nothing to do, so that a message goes out at once. */
function rested(): ScreenWorld {
  const made = screenWorld(Date.now(), daemonFeatures());
  Object.assign(made.snapshot.sessions.find((s) => s.key === made.focus)!, { status: "idle", attention: { known: true, permissions: 0, questions: 0 } });
  delete made.snapshot.progress[made.focus];
  made.inbox = made.inbox.filter((item) => item.session !== made.focus);
  return made;
}

/** Nothing of a part of the screen is cut off or pushed out at its sides. */
async function fits(page: Page, part: Locator) {
  await part.scrollIntoViewIfNeeded();
  const out = await part.evaluate((root) => {
    const frame = root.getBoundingClientRect();
    const wide = [...root.querySelectorAll("*")].filter((el) => {
      const { left, right, width } = el.getBoundingClientRect();
      return width > 0 && (left < frame.left - 1 || right > frame.right + 1 || right > innerWidth + 1);
    });
    if (root.scrollWidth > root.clientWidth + 1) wide.push(root);
    return wide.map((el) => `${el.tagName} ${el.textContent?.slice(0, 40)}`);
  });
  expect(out, "wider than the part they stand in").toEqual([]);
  expect(await page.evaluate(() => document.scrollingElement!.scrollWidth - innerWidth), "the page scrolls sideways").toBeLessThanOrEqual(0);
}

/** A finger that lands a little above or below a button still hits it. */
async function touchable(part: Locator) {
  const missed = await part.locator("button").evaluateAll((all) => all.filter((b) => {
    const { left, width, top, height } = b.getBoundingClientRect();
    return [-21, 21].some((off) => !b.contains(document.elementFromPoint(left + width / 2, top + height / 2 + off)));
  }).map((b) => b.textContent));
  expect(missed).toEqual([]);
}

/** Presses a button the way this device does. */
async function press(button: Locator, phone: boolean) {
  if (phone) return button.tap();
  await button.focus();
  await button.page().keyboard.press("Enter");
}

for (const phone of [false, true]) {
  test(`a project goes on without asking once the user says so ${phone ? "on a phone" : "with the keyboard"}`, async ({ browser }) => {
    const lets: ProjectAuto = {
      on: false, unknown: false, allowed: [{ id: "docs", name: LONG }, { id: "auth", name: UNBROKEN }], waiting: 2, waitingUnknown: 1,
      silent: [{ name: "Codex", protocol: "codex-app-server" }],
    };
    const sent: unknown[] = [];
    const made = world({ boundary: undefined, decisions: ["once", "reject"] });
    made.snapshot.projects[0].name = `${LONG} ${UNBROKEN}`;
    const { context, page, unanswered, shot } = await openScreen(browser, made, {
      phone, ready: "이번만 허용",
      reply: (request, { pathname }) => {
        if (pathname === "/api/projects/pay/auto") return lets;
        if (pathname !== "/api/projects/pay" || request.method() !== "PATCH") return undefined;
        sent.push(request.postDataJSON());
        return {};
      },
    });
    const more = page.locator("[data-approval-card]").getByRole("button", { name: "다른 선택" });
    const dialog = page.getByRole("dialog");
    const ask = async () => {
      await press(more, phone);
      await press(page.getByRole("menuitem", { name: "이 프로젝트에서 묻지 않고 진행…" }), phone);
      await expect(dialog).toContainText("지금 기다리는 승인 3건도 함께 허용합니다.");
    };
    await ask();
    await fits(page, dialog);
    await expect(dialog.getByRole("button", { name: "켜기" })).toBeInViewport();
    if (phone) await touchable(dialog);
    await shot("auto-question");
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(more).toBeFocused();
    await ask();
    const unknown = dialog.getByRole("checkbox", { name: "어느 폴더를 쓰는지 알 수 없는 명령도 묻지 않기" });
    await expect(unknown).toBeChecked();
    if (phone) await unknown.tap();
    else await unknown.press("Space");
    await expect(dialog).toContainText("지금 기다리는 승인 2건도");
    await press(dialog.getByRole("button", { name: "켜기" }), phone);
    await expect(dialog).toHaveCount(0);
    expect(sent).toEqual([{ auto: true }]);
    expect([...unanswered], "reads that nobody answers").toEqual([]);
    await context.close();
  });

  test(`it shows where nothing is asked, and is turned off there ${phone ? "on a phone" : "with the keyboard"}`, async ({ browser }) => {
    const sent: unknown[] = [];
    const made = uses();
    made.snapshot.projects[0].auto = true;
    made.snapshot.providers[0].askingAgents = ["plan"];
    for (const message of made.messages) for (const part of message.parts ?? []) if (part.status === "completed" && part.kind === "tool") part.auto = "auto";
    const { context, page, shot } = await openScreen(browser, made, {
      phone, ready: "허용하고 기억",
      reply: (request, { pathname }) => {
        if (pathname === "/api/projects/pay/access") return { ...settings, unknown: 0 };
        if (request.method() !== "PATCH") return undefined;
        sent.push(request.postDataJSON());
        return {};
      },
    });
    const card = page.locator("[data-approval-card]");
    await expect(card).toContainText("‘묻지 않고 진행’을 켠 프로젝트라");
    await fits(page, card);
    await shot("auto-on");
    // The agent works, and its mode stays as it is; the switch does not have to wait for that.
    const mode = page.getByRole("button", { name: "build · 묻지 않음" });
    await press(mode, phone);
    await expect(page.getByRole("menuitem", { name: "plan" })).toBeDisabled();
    const entry = page.getByRole("menuitemcheckbox", { name: /^묻지 않고 진행/ });
    await expect(entry).toBeChecked();
    await shot("auto-mode-menu");
    await press(entry, phone);
    await expect.poll(() => sent).toEqual([{ auto: false }]);
    await context.close();
  });

  test(`a project is allowed once and taken back ${phone ? "on a phone" : "with the keyboard"}`, async ({ browser }) => {
    const sent: { method: string; path: string; body: unknown }[] = [];
    let list = settings;
    const { context, page, unanswered, shot } = await openScreen(browser, uses(), {
      phone, ready: "허용하고 기억",
      reply: (request, { pathname }) => {
        if (pathname === "/api/projects/pay/access") return list;
        if (pathname === "/api/projects/pay/saved-answers") return { saved: [], removed: [], unread: [] };
        if (request.method() === "GET") return undefined;
        sent.push({ method: request.method(), path: decodeURIComponent(pathname), body: request.postDataJSON() });
        return {};
      },
    });
    const card = page.locator("[data-approval-card]");
    await fits(page, card);
    if (phone) await touchable(card);
    await shot("approval-project");
    await press(card.getByRole("button", { name: "허용하고 기억" }), phone);
    await expect.poll(() => sent).toHaveLength(1);
    expect(sent[0]).toMatchObject({ method: "POST", path: expect.stringMatching(/\/attention\/permission\/per_1$/), body: { action: "access" } });

    await press(page.getByRole("button", { name: "프로젝트 설정", exact: true }).last(), phone);
    const section = page.locator('[data-settings="access"]');
    await expect(section.locator("[data-access]")).toHaveCount(4);
    // The settings open where the permission is taken back.
    await expect(section.getByRole("heading", { level: 1 })).toBeFocused();
    await expect(section.getByRole("switch", { name: "묻지 않고 진행" })).toBeInViewport();
    await expect(section.locator("[data-access]").first()).toBeInViewport();
    await fits(page, section);
    await shot("project-access");
    list = { ...settings, access: settings.access.slice(1) };
    await press(section.getByRole("button", { name: `${LONG} 허락 취소` }), phone);
    await expect(section.locator("[data-access]")).toHaveCount(3);
    expect(sent.at(-1)).toMatchObject({ method: "DELETE", path: "/api/projects/pay/access/use/docs" });
    expect([...unanswered], "reads that nobody answers").toEqual([]);
    await context.close();
  });

  test(`a command with an unknown folder fits ${phone ? "a phone" : "the desktop"}`, async ({ browser }) => {
    const { context, page, shot } = await openScreen(browser, unknown(), { phone, ready: "앞으로 묻지 않기" });
    await fits(page, page.locator("[data-approval-card]"));
    await shot("approval-unknown");
    await context.close();
  });

  test(`a command is allowed for good with the whole range in view ${phone ? "on a phone" : "with the keyboard"}`, async ({ browser }) => {
    const sent: unknown[] = [];
    const range = [`cp /work/${UNBROKEN}/${"components/".repeat(6)}* *`, "grep -rn *"];
    const { context, page, shot } = await openScreen(browser, world({ boundary: undefined, saveResources: range, decisions: ["once", "always", "reject"] }), {
      phone, ready: "계속 허용…",
      reply: (request, { pathname }) => {
        if (request.method() !== "POST" || !pathname.includes("/attention/permission/")) return undefined;
        sent.push(request.postDataJSON());
        return {};
      },
    });
    const card = page.locator("[data-approval-card]");
    await expect(card).toContainText("이 명령을 실행할까요?");
    await fits(page, card);
    if (phone) await touchable(card);
    await shot("approval-command");
    await press(card.getByRole("button", { name: "다른 선택" }), phone);
    await expect(page.getByRole("menuitem", { name: "승인 설정" })).toBeVisible();
    await page.keyboard.press("Escape");

    // The first press shows how far it goes, in the place of the answers.
    await press(card.getByRole("button", { name: "계속 허용…" }), phone);
    const confirm = card.getByRole("group", { name: "계속 허용 확인" });
    for (const line of range) await expect(confirm.getByText(line, { exact: true })).toBeVisible();
    const allow = confirm.getByRole("button", { name: "계속 허용", exact: true });
    await expect(allow).toBeFocused();
    await expect(card.getByRole("button", { name: "이번만 허용" })).toHaveCount(0);
    await fits(page, card);
    if (phone) await touchable(card);
    for (const seen of [allow, confirm.getByRole("button", { name: "취소" })]) await expect(seen).toBeInViewport({ ratio: 1 });
    await shot("approval-command-range");
    await page.keyboard.press("Escape");
    await expect(confirm).toHaveCount(0);
    await expect(card.getByRole("button", { name: "계속 허용…" })).toBeFocused();
    expect(sent).toEqual([]);
    await press(card.getByRole("button", { name: "계속 허용…" }), phone);
    await expect(allow).not.toHaveAttribute("aria-disabled");
    await press(allow, phone);
    await expect.poll(() => sent).toHaveLength(1);
    expect(sent[0]).toMatchObject({ action: "always" });
    await context.close();
  });

  test(`a message asks once about what it takes along ${phone ? "on a phone" : "on the desktop"}`, async ({ browser }) => {
    const made = rested();
    const question: TransferApproval = { id: "bt_1", session: made.focus, status: "pending", preview: "이 문서대로 고쳐 주세요", ...attached[0], items: attached };
    const messages: Record<string, unknown>[] = [];
    const { context, page, shot } = await openScreen(browser, made, {
      phone, ready: "메시지 보내기",
      reply: (request, { pathname }) => {
        if (pathname.endsWith("/boundary/bt_1")) return question;
        if (pathname === "/api/workspaces/docs-w0/files") return { entries: [{ kind: "file", path: "guide/api.md", size: 12 * 1024 }] };
        if (request.method() === "GET") return undefined;
        if (!pathname.endsWith("/prompt")) return {};
        if (messages.push(request.postDataJSON()) > 1) return { state: "accepted", messageID: "msg_1" };
        return new Response(JSON.stringify({ error: "확인" }), { status: 409, headers: { "Ez-Error": "project-boundary", "Ez-Approval": "bt_1" } });
      },
    });
    await page.getByRole("button", { name: "메시지에 추가" }).click();
    await page.locator('[data-menu-id="reference"]').click();
    const picker = page.locator('[data-boundary="picker"]');
    await picker.locator("select").selectOption("docs-w0");
    await picker.getByRole("button", { name: "guide/api.md", exact: true }).click();
    await picker.getByRole("button", { name: "선택한 1개 추가" }).click();
    const text = page.locator(`[data-session-key="${made.focus}"] textarea`);
    await text.fill("이 문서대로 고쳐 주세요. ".repeat(12).trim());
    await page.getByRole("button", { name: "메시지 보내기" }).click();
    const card = page.locator("[data-transfer-prompt]");
    const send = card.getByRole("button", { name: "허용하고 보내기" });
    await expect(send).toBeVisible();
    await fits(page, card);
    // All there is to answer is on the screen, together with the composer.
    for (const seen of [card.getByRole("alert"), send, card.getByRole("button", { name: "취소" }), text]) await expect(seen).toBeInViewport({ ratio: 1 });
    if (phone) await touchable(card);
    await shot("transfer");
    await text.fill("다음에 쓸 말");
    if (phone) await send.tap(); else await send.click();
    await expect(card).toHaveCount(0);
    expect(messages).toHaveLength(2);
    expect(messages[1]).toMatchObject({
      requestId: messages[0].requestId, text: messages[0].text,
      native: { references: [{ kind: "file", value: "guide/api.md", workspace: "docs-w0" }], grants: ["bt_1"], consent: "remember" },
    });
    await expect(text).toHaveValue("다음에 쓸 말");
    await context.close();
  });
}
