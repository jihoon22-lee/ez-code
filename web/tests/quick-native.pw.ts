import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync, realpathSync, mkdirSync } from "node:fs";
import { join, resolve } from "node:path";
import { homedir } from "node:os";
import type { Workflow } from "../src/workflow-contract";
test("원래 세션에서 다른 Provider에게 변경 리뷰를 요청하고 결과로 이동한다", async ({
  page,
}) => {
  const fixture = process.env.EZ_QUICK_REVIEW_TEST;
  test.skip(!fixture, "Requires isolated two-Native workflow fixture");
  const { source, title } = JSON.parse(fixture!);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const { Local, Public } = JSON.parse(
    readFileSync(join(root, "access.json"), "utf8"),
  );
  expect(root).not.toEqual(join(homedir(), ".local/share/ez-code-dev"));
  expect(Public).toBe(0);
  const base = "http://localhost:" + Local;
  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(
      execFileSync(resolve("../scripts/dev"), ["pair"], {
        encoding: "utf8",
      }).trim(),
    );
  await page.getByRole("button", { name: "연결하기" }).click();
  await page
    .locator("button.session")
    .filter({ hasText: title })
    .first()
    .click();
  const pane = page
    .locator("[data-session-key]")
    .filter({ has: page.getByRole("heading", { name: title, exact: true }) });
  await pane.getByRole("button", { name: "Agent 협업", exact: true }).click();
  await page
    .getByRole("menuitem", { name: "다른 Provider에게 변경 리뷰 요청" })
    .click();
  const dialog = page.getByRole("dialog", {
    name: "다른 Provider에게 변경 리뷰 요청",
  });
  await expect(dialog.getByLabel("전달할 요약")).toHaveValue(
    /REVIEW_THIS_CHANGE/,
  );
  await dialog.getByRole("button", { name: "전송 내용 미리보기" }).click();
  await expect(
    dialog.getByText("읽기 전용 검토", { exact: true }),
  ).toBeVisible();
  await expect(
    dialog.getByText("UNSELECTED_FIXTURE_TEXT", { exact: false }),
  ).toHaveCount(0);
  const created = page.waitForResponse(
    (r) =>
      r.url() === base + "/api/workflows" && r.request().method() === "POST",
  );
  await dialog.getByRole("button", { name: "승인하고 위임" }).click();
  const result = await created;
  expect(result.status()).toBe(201);
  const { workflow } = (await result.json()) as { workflow: Workflow };
  expect(workflow.source.session).toBe(source);
  expect(workflow.tasks[0].destination.project).toBe(workflow.source.project);
  expect(workflow.tasks[0].destination.provider).not.toBe(
    workflow.source.provider,
  );
  expect(workflow.tasks[0].destination.mode).toBe("review");
  const timeline = pane
    .locator('.history [data-workflow-id="' + workflow.id + '"]')
    .last();
  await expect(timeline).toContainText("완료했습니다.", { timeout: 50000 });
  if (process.env.EZ_EXPERIENCE_SHOTS) {
    mkdirSync(process.env.EZ_EXPERIENCE_SHOTS, { recursive: true });
    await page.screenshot({
      path: join(process.env.EZ_EXPERIENCE_SHOTS, "m4-cross-review.png"),
    });
  }
  await timeline
    .getByRole("button", { name: "대상 세션 열기" })
    .first()
    .click();
  await expect(page.locator("[data-session-key]")).not.toHaveAttribute(
    "data-session-key",
    source,
  );
});
