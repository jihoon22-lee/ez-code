import { expect, test } from "@playwright/test";
import { openPrivateBrowser } from "./private-browser";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import type { AttentionItem, Provider } from "../src/lib/types";

test("양쪽 Native 버전의 승인과 질문을 해당 세션에서 한 번만 처리한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_TEST_ATTENTION !== "1", "Run scripts/test-stack attention");
  test.setTimeout(120_000);
  const { root, base, post, headers } = await openPrivateBrowser(page);
  const { providers }: { providers: Provider[] } = await (await page.request.get(base + "/api/state")).json();
  expect(providers).toHaveLength(2);
  for (const provider of providers) {
    const project = await post("/api/projects", { directory: join(root, "attention-" + provider.id) });
    for (const scenario of ["permission-once", "question-answer"]) {
      const title = provider.version + " " + scenario;
      const session = await post("/api/sessions", { project: project.id, workspace: project.workspaces[0].id,
        provider: provider.id, model: "fixture/local", agent: "build", title });
      await page.getByText(title, { exact: true }).first().click();
      const pane = page.locator(`[data-session-key="${session.key}"]`);
      await pane.locator("textarea").fill(`ez attention fixture ${provider.id} ${scenario}`);
      await pane.getByRole("button", { name: "메시지 전송" }).click();
      const answer = pane.getByRole("button", { name: scenario === "permission-once" ? /이번만 허용/ : /답변 보내기/ }).first();
      await expect(answer).toBeVisible({ timeout: 18000 });
      const { items }: { items: AttentionItem[] } = await (await page.request.get(base + "/api/attention")).json();
      expect(items.filter(i => i.session === session.key)).toHaveLength(1);
      expect((await page.request.delete(base + "/api/projects/" + project.id, { headers })).status()).toBe(409);
      if (scenario === "question-answer") await pane.getByRole("button", { name: /Blue/ }).first().click();
      await answer.click();
      await expect(answer).toBeHidden();
      await expect.poll(() => readFileSync(join(root, "attention-model.ndjson"), "utf8").split("\n")
        .filter(Boolean).map(s => JSON.parse(s)).filter(row => row.protocol === provider.id && row.scenario === scenario &&
          row.observation === "tool-result" && (scenario === "permission-once" ? row.read : row.blue)).length).toBe(1);
    }
  }
});
