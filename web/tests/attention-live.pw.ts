import { expect, test } from "@playwright/test";
import { openPrivateBrowser, registeredProviders } from "./private-browser";
import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { AttentionItem, Provider } from "../src/lib/types";

test("모든 고정 Native 버전의 승인과 질문을 해당 세션에서 한 번만 처리한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_ATTENTION !== "1", "Run scripts/test-stack attention");
  test.setTimeout(120_000);
  const shots = process.env.EZ_PHASE3_SHOTS;
  if (shots) mkdirSync(shots, { recursive: true });
  const { root, base, post, headers } = await openPrivateBrowser(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const { providers }: { providers: Provider[] } = await (await page.request.get(base + "/api/state")).json();
  expect(providers).toHaveLength(registeredProviders(root));
  const observed = (protocol: string, scenario: string) => readFileSync(join(root, "attention-model.ndjson"), "utf8").split("\n")
    .filter(Boolean).map(s => JSON.parse(s)).filter(row => row.protocol === protocol && row.scenario === scenario &&
      row.observation === "tool-result" && row.read).length;
  for (const provider of providers) {
    const project = await post("/api/projects", { directory: join(root, "attention-" + provider.id), trust: true });
    for (const scenario of ["permission-once", "question-answer", ...(provider === providers[0] ? ["permission-always"] : [])]) {
      const title = provider.version + " " + scenario;
      const session = await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id,
        provider: provider.id, model: "fixture/local", agent: "build", title });
      await page.getByText(title, { exact: true }).first().click();
      const pane = page.locator(`[data-session-key="${session.key}"]`);
      await pane.locator("textarea").fill(`ez attention fixture ${provider.id} ${scenario}`);
      await pane.getByRole("button", { name: "메시지 보내기" }).click();
      if (scenario === "permission-always") {
        // What the button cannot say is never granted by one click or one
        // key: both open a confirmation that names the whole scope.
        const arm = pane.getByRole("button", { name: /계속 허용…/ }).first();
        await expect(arm).toBeVisible({ timeout: 18000 });
        await arm.click();
        const inline = pane.getByRole("group", { name: "계속 허용 확인" });
        await expect(inline.locator("code").first()).toBeVisible();
        await inline.getByRole("button", { name: /취소/ }).click();
        await expect(inline).toBeHidden();
        const stillPending = async (label: string) => {
          await page.waitForTimeout(700);
          const { items: open }: { items: AttentionItem[] } = await (await page.request.get(base + "/api/attention")).json();
          expect.soft(open.filter(i => i.session === session.key), label).toHaveLength(1);
          expect.soft(observed(provider.id, scenario), label).toBe(0);
        };
        // A double-click on the arm button never lands on the grant.
        await arm.dblclick();
        await stillPending("double-click");
        if (await inline.isVisible()) await inline.getByRole("button", { name: /취소/ }).click();
        // A held Enter (auto-repeat) on the arm button never grants either.
        await arm.focus();
        await page.keyboard.down("Enter");
        await page.keyboard.down("Enter");
        await page.keyboard.down("Enter");
        await page.keyboard.up("Enter");
        await stillPending("held Enter");
        if (await inline.isVisible()) await inline.getByRole("button", { name: /취소/ }).click();
        await expect(inline).toBeHidden();
        const phase4Shots = process.env.EZ_PHASE4_SHOTS;
        if (phase4Shots) {
          // A real pending request in the header, sidebar, tab and card.
          mkdirSync(phase4Shots, { recursive: true });
          for (const theme of ["dark", "light"] as const) {
            await page.emulateMedia({ colorScheme: theme });
            for (const [name, width, height] of [["desktop", 1440, 900], ["desktop1280", 1280, 800], ["mobile", 390, 844]] as const) {
              await page.setViewportSize({ width, height });
              await page.waitForTimeout(400);
              await page.screenshot({ path: join(phase4Shots, `${name}-pending-request-${theme}.png`) });
            }
          }
          await page.emulateMedia({ colorScheme: null });
          await page.setViewportSize({ width: 1440, height: 900 });
        }
        // Keyboard triage in the inbox (its top permission card has hotkeys).
        const inbox = page.getByRole("dialog", { name: /응답 필요/ });
        await page.getByRole("button", { name: /^응답 필요 \(\d+건\)$/ }).click();
        await expect(inbox).toBeVisible();
        const confirm = inbox.getByRole("group", { name: "계속 허용 확인" });
        const save = confirm.getByRole("button", { name: /^계속 허용/ });
        await page.keyboard.press("a");
        await expect(save).toBeFocused();
        if (shots) {
          // Let the inbox finish its opening animation before the shot.
          await page.waitForTimeout(400);
          await page.screenshot({ path: join(shots, "desktop-always-confirm.png") });
        }
        // A second A never grants it; Esc cancels only the confirmation and
        // gives focus back to the arm button.
        await page.keyboard.press("a");
        await page.keyboard.press("Escape");
        await expect.soft(confirm).toBeHidden();
        await expect.soft(inbox).toBeVisible();
        await expect.soft(inbox.getByRole("button", { name: /계속 허용…/ }).first()).toBeFocused();
        if (!(await inbox.isVisible())) await page.getByRole("button", { name: /^응답 필요 \(\d+건\)$/ }).click();
        await page.waitForTimeout(500);
        const pending: { items: AttentionItem[] } = await (await page.request.get(base + "/api/attention")).json();
        expect(pending.items.filter(i => i.session === session.key)).toHaveLength(1);
        expect(observed(provider.id, scenario)).toBe(0);
        if (shots) {
          await page.setViewportSize({ width: 390, height: 844 });
          await inbox.getByRole("button", { name: /계속 허용…/ }).first().click();
          await expect(confirm).toBeVisible();
          await page.screenshot({ path: join(shots, "mobile-always-confirm.png") });
          await confirm.getByRole("button", { name: /취소/ }).click();
          await page.setViewportSize({ width: 1440, height: 900 });
          await expect(inbox).toBeVisible();
        }
        await inbox.getByRole("button", { name: /계속 허용…/ }).first().focus();
        await page.keyboard.press("a");
        await expect(save).toBeFocused();
        // A deliberate second action, not the arming gesture continuing.
        await page.waitForTimeout(500);
        await page.keyboard.press("Enter");
        await expect.poll(() => observed(provider.id, scenario)).toBe(1);
        await expect(inbox.getByRole("button", { name: /계속 허용…/ })).toHaveCount(0);
        await page.keyboard.press("Escape");
        await expect(inbox).toBeHidden();
        continue;
      }
      const answer = pane.getByRole("button", { name: scenario === "permission-once" ? /이번만 허용/ : /답변 보내기/ }).first();
      await expect(answer).toBeVisible({ timeout: 18000 });
      const { items }: { items: AttentionItem[] } = await (await page.request.get(base + "/api/attention")).json();
      expect(items.filter(i => i.session === session.key)).toHaveLength(1);
      expect((await page.request.delete(base + "/api/projects/" + project.id, { headers })).status()).toBe(409);
      if (scenario === "question-answer") {
        // The question is the title of its card, and its heading stands beside that.
        await expect(pane.getByRole("group", { name: "Pick a color", exact: true })).toContainText(/^Pick a colorColor · /);
        const chosen = pane.getByRole("button", { name: /Blue/, pressed: true });
        await pane.getByRole("button", { name: /Blue/ }).first().click();
        await expect(chosen).toHaveCount(1);
        // The card unmounts when its pane is left and mounts again on return:
        // the answer typed or chosen before must still be there, unsent.
        await page.getByRole("button", { name: "전체 프로젝트로 이동" }).click();
        await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
        await expect(pane).toHaveCount(0);
        await page.getByText(title, { exact: true }).first().click();
        await expect(answer).toBeVisible();
        await expect(chosen).toHaveCount(1);
      }
      await answer.click();
      await expect(answer).toBeHidden();
      await expect.poll(() => readFileSync(join(root, "attention-model.ndjson"), "utf8").split("\n")
        .filter(Boolean).map(s => JSON.parse(s)).filter(row => row.protocol === provider.id && row.scenario === scenario &&
          row.observation === "tool-result" && (scenario === "permission-once" ? row.read : row.blue)).length).toBe(1);
    }
  }
});

// An MCP server asks for a value while its tool runs. Native does not say
// which session's call that is; the request belongs in that one all the same,
// also while another session of the folder is running.
test("MCP 서버의 입력 요청을 그 도구를 부른 세션에서 보여 주고 답을 전달한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_ATTENTION !== "1", "Run scripts/test-stack attention");
  test.setTimeout(150_000);
  const { root, base, post } = await openPrivateBrowser(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const { providers }: { providers: Provider[] } = await (await page.request.get(base + "/api/state")).json();
  expect(providers).toHaveLength(registeredProviders(root));
  for (const provider of providers) {
    const directory = join(root, "mcp-input-" + provider.id);
    mkdirSync(directory);
    const project = await post("/api/projects", { directory, trust: true });
    const session = (title: string) => post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id,
      provider: provider.id, model: "fixture/local", agent: "build", title: `${provider.version} ${title}` });
    const prompt = (key: string, scenario: string) => post(`/api/sessions/${encodeURIComponent(key)}/prompt`,
      { text: `ez attention fixture ${provider.id} ${scenario}`, requestID: crypto.randomUUID().replaceAll("-", "") });
    const rows = () => readFileSync(join(root, "attention-model.ndjson"), "utf8").split("\n").filter(Boolean)
      .map(s => JSON.parse(s)).filter(row => row.protocol === provider.id);
    // The server starts with the folder. Until it answered, the model has no
    // tool to call, and a 2.2.5 session keeps the tools it began with.
    await expect.poll(async () => {
      if (rows().some(row => row.scenario === "mcp-ready" && row.listed)) return true;
      await prompt((await session("mcp-ready")).key, "mcp-ready");
      return false;
    }, { timeout: 40_000, intervals: [1000] }).toBe(true);
    const asking = await session("mcp-input");
    await prompt(asking.key, "mcp-input");
    const other = await session("busy beside it");
    await prompt(other.key, "question-answer");
    await expect.poll(async () => {
      const { items }: { items: AttentionItem[] } = await (await page.request.get(base + "/api/attention")).json();
      return items.map(i => [i.session === asking.key ? "asking" : i.session === other.key ? "other" : i.session, i.kind, Boolean(i.unsure)]).sort();
    }, { timeout: 20_000 }).toEqual([["asking", "form", false], ["other", "form", false]]);
    const open = async (key: string) => {
      await page.goto(`${base}/?session=${encodeURIComponent(key)}`);
      return page.locator(`[data-session-key="${key}"]`);
    };
    const pane = await open(asking.key);
    await expect(pane.getByText("MCP 서버 ‘ask.fixture’의 입력 요청")).toBeVisible();
    // The bar above the composer names the question too; this is the card's.
    await expect(pane.getByText("Which environment should it use?", { exact: true })).toBeVisible();
    await expect(pane.getByText(/어느 세션의 요청인지/)).toHaveCount(0);
    const inputShots = process.env.EZ_INPUT_SHOTS;
    if (inputShots) {
      mkdirSync(inputShots, { recursive: true });
      for (const [name, width, height] of [["desktop", 1440, 900], ["mobile", 390, 844]] as const) {
        await page.setViewportSize({ width, height });
        await page.waitForTimeout(400);
        await page.screenshot({ path: join(inputShots, `${name}-mcp-input-${provider.version}.png`) });
      }
      await page.setViewportSize({ width: 1440, height: 900 });
    }
    await pane.getByPlaceholder("답변 입력…").fill("staging");
    await pane.getByRole("button", { name: /답변 보내기/ }).click();
    await expect.poll(() => rows().filter(row => row.scenario === "mcp-input" && row.staging).length).toBe(1);
    const beside = await open(other.key);
    await beside.getByRole("button", { name: /Blue/ }).first().click();
    await beside.getByRole("button", { name: /답변 보내기/ }).click();
    await expect.poll(async () => (await (await page.request.get(base + "/api/attention")).json()).items.length).toBe(0);
  }
});
