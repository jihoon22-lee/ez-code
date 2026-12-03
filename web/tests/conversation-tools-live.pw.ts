import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, Snapshot } from "../src/state";

test("두 Native 세션의 모델·Agent 설정과 대기열을 브라우저 종료 후에도 유지한다", async ({
  page,
}) => {
  test.skip(
    process.env.EZ_EXPERIENCE_TEST !== "1",
    "Run scripts/test-stack experience",
  );
  test.setTimeout(120000);
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const { Local, Public } = JSON.parse(
    readFileSync(join(root, "access.json"), "utf8"),
  );
  if (root === join(homedir(), ".local/share/ez-code-dev") || Public !== 0)
    throw Error("Private instance required");
  const base = "http://localhost:" + Local,
    headers = { Origin: base };
  const barrier = (op: string) =>
    execFileSync("curl", [
      "-fsS",
      "-X",
      "POST",
      "--unix-socket",
      join(root, "daemon.sock"),
      "http://daemon/ipc/test-model/" + op,
    ]);
  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(
      execFileSync(resolve("../scripts/dev"), ["pair"], {
        encoding: "utf8",
      }).trim(),
    );
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(
    page.getByRole("heading", { name: "전체 프로젝트", exact: true }),
  ).toBeVisible();
  const dir = mkdtempSync(join(root, "test-workspaces/conversation-"));
  const registered = await page.request.post(base + "/api/projects", {
    headers,
    data: { directory: dir },
  });
  expect(registered.ok()).toBeTruthy();
  const project: Project = await registered.json();
  const state: Snapshot = await (
    await page.request.get(base + "/api/state")
  ).json();
  for (const p of state.providers) {
    const title = "대화 검토 " + p.version;
    const created = await page.request.post(base + "/api/sessions", {
      headers,
      data: {
        project: project.id,
        workspace: project.workspaces[0].id,
        provider: p.id,
        agent: "build",
        model: "demo/demo",
        title,
      },
    });
    expect(created.ok()).toBeTruthy();
    const { key } = await created.json();
    const url = base + "/api/sessions/" + encodeURIComponent(key);
    await page.locator("button.session").filter({ hasText: title }).click();
    const chat = page
      .locator(".conversation")
      .filter({ has: page.getByRole("heading", { name: title, exact: true }) });
    await chat.getByRole("button", { name: "모델·모드" }).click();
    const options = chat.getByLabel("Agent 모드", { exact: true });
    const switched = page.waitForResponse(
      (r) => r.url() === url + "/composer" && r.request().method() === "PATCH",
    );
    await options.selectOption("plan");
    expect((await switched).status()).toBe(204);
    await expect(options).toHaveValue("plan");
    barrier("hold");
    try {
      const input = chat.getByRole("textbox", { name: "메시지", exact: true });
      await input.fill("변경 사항을 점검해 주세요.");
      await input.press("Enter");
      await expect(chat.getByTestId("status-surface")).toHaveText("실행 중");
      const list = chat.getByRole("list", { name: "프롬프트 대기열" });
      for (const text of ["첫 번째 확인", "두 번째 확인", "취소할 항목"]) {
        await input.fill(text);
        await chat.getByRole("button", { name: "대기열에 추가" }).click();
        await expect(list).toContainText(text);
      }
      await list
        .locator("li")
        .nth(2)
        .getByRole("button", { name: "삭제" })
        .click();
      await list
        .locator("li")
        .nth(1)
        .getByRole("button", { name: "앞으로 이동" })
        .click();
      await expect(list.locator("li").first()).toContainText("두 번째 확인");
      await list
        .locator("li")
        .first()
        .getByRole("button", { name: "편집" })
        .click();
      await list.getByLabel("대기 메시지 편집").fill("수정한 두 번째 확인");
      await list.getByRole("button", { name: "저장" }).click();
      await expect(list.locator("li").first()).toContainText(
        "수정한 두 번째 확인",
      );
      if (process.env.EZ_EXPERIENCE_SHOTS) {
        mkdirSync(process.env.EZ_EXPERIENCE_SHOTS, { recursive: true });
        await page.screenshot({
          path: join(
            process.env.EZ_EXPERIENCE_SHOTS,
            "m2-queue-" + p.id + ".png",
          ),
        });
      }
      await page.goto("about:blank");
    } finally {
      barrier("release");
    }
    await expect
      .poll(
        async () =>
          (await (await page.request.get(url + "/queue")).json()).length,
        { timeout: 45000 },
      )
      .toBe(0);
    await expect
      .poll(
        async () => {
          const msgs = (
            await (await page.request.get(url + "/messages")).json()
          ).messages;
          return msgs
            .filter((m: { role: string }) => m.role === "user")
            .map((m: { text: string }) => m.text);
        },
        { timeout: 20000 },
      )
      .toEqual([
        "변경 사항을 점검해 주세요.",
        "수정한 두 번째 확인",
        "첫 번째 확인",
      ]);
    await page.goto(base);
    await expect(chat.getByRole("heading", { name: title })).toBeVisible();
  }
});
