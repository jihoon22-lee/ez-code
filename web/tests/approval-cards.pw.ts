import { expect, test, type Locator, type Page } from "@playwright/test";
import type { AttentionItem, ProjectAccess } from "../src/lib/types";
import { screenWorld, type ScreenWorld } from "./screen-fixture";
import { openScreen } from "./screen-page";
import { daemonFeatures } from "./session-list-fixture";

// The cards that ask for another Project and the list where a permission is
// taken back, in the built app: with names and commands as long as they get,
// on a phone, and with the keyboard alone.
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

for (const phone of [false, true]) {
  test(`a project is allowed once and taken back ${phone ? "on a phone" : "with the keyboard"}`, async ({ browser }) => {
    const sent: { method: string; path: string; body: unknown }[] = [];
    let list = settings;
    const { context, page, unanswered, shot } = await openScreen(browser, uses(), {
      phone, ready: "허용하고 기억",
      reply: (request, { pathname }) => {
        if (pathname === "/api/projects/pay/access") return list;
        if (request.method() === "GET") return undefined;
        sent.push({ method: request.method(), path: decodeURIComponent(pathname), body: request.postDataJSON() });
        return {};
      },
    });
    const card = page.locator("[data-approval-card]");
    await fits(page, card);
    if (phone) {
      // A finger that lands a little above or below a button still hits it.
      const missed = await card.locator("button").evaluateAll((all) => all.filter((b) => {
        const { left, width, top, height } = b.getBoundingClientRect();
        return [-21, 21].some((off) => !b.contains(document.elementFromPoint(left + width / 2, top + height / 2 + off)));
      }).map((b) => b.textContent));
      expect(missed).toEqual([]);
    }
    await shot("approval-project");
    const press = async (button: Locator) => {
      if (phone) return button.tap();
      await button.focus();
      await page.keyboard.press("Enter");
    };
    await press(card.getByRole("button", { name: "허용하고 기억" }));
    await expect.poll(() => sent).toHaveLength(1);
    expect(sent[0]).toMatchObject({ method: "POST", path: expect.stringMatching(/\/attention\/permission\/per_1$/), body: { action: "access" } });

    await press(page.getByRole("button", { name: "프로젝트 설정", exact: true }).last());
    const section = page.locator("[data-project-access]");
    await expect(section.locator("[data-access]")).toHaveCount(4);
    // The settings open where the permission is taken back.
    await expect(section).toBeFocused();
    await expect(section.locator("[data-access]").first()).toBeInViewport();
    await fits(page, section);
    await shot("project-access");
    list = { ...settings, access: settings.access.slice(1) };
    await press(section.getByRole("button", { name: `${LONG} 허락 취소` }));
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
}
