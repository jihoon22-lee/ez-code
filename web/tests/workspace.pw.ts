import { test, expect } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

const root = process.env.EZ_CODE_INSTANCE_ROOT;
if (!root || resolve(root) === join(homedir(), ".local/share/ez-code-dev"))
  throw new Error("Run make smoke to use an isolated instance");
const control = resolve("../scripts/dev");
const access = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
const base = "http://localhost:" + access.Local;
for (const [kind, width, provider] of [
  ["데스크톱", 1360, "provider-v1"],
  ["모바일", 390, "provider-v2"],
] as const) {
  test(kind + "에서 실제 세션 생성, 스트리밍, 재연결", async ({ page }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));
    await page.setViewportSize({ width, height: 860 });
    if (width < 600 && access.Public) {
      await page.goto("https://" + access.DNS + ":" + access.Public);
    } else {
      await page.goto(base);
      await page
        .getByLabel("페어링 코드")
        .fill(execFileSync(control, ["pair"], { encoding: "utf8" }).trim());
      await page.getByRole("button", { name: "연결하기" }).click();
    }
    await expect(
      page.getByRole("heading", { name: "전체 프로젝트", exact: true }),
    ).toBeVisible();
    await page.getByRole("button", { name: "새 세션", exact: true }).click();
    const dialog = page.getByRole("dialog");
    const title = kind + " 화면 검증 " + Date.now().toString().slice(-5);
    await dialog.getByLabel("세션 이름").fill(title);
    await dialog.getByLabel("Provider").selectOption(provider);
    await dialog.getByLabel("Agent 모드").selectOption("plan");
    await dialog.getByRole("button", { name: "세션 만들기" }).click();
    await expect(page.getByRole("heading", { name: title })).toBeVisible();
    await expect(page.getByTestId("status-surface")).toHaveText("대기");
    await page
      .getByRole("textbox", { name: "메시지", exact: true })
      .fill("데모 작업을 확인해 줘.");
    await page.getByRole("button", { name: "메시지 보내기" }).click();
    await expect(page.getByTestId("status-surface")).toHaveText("실행 중");
    await expect(
      page.locator("article").filter({ hasText: "데모 작업을 시작했습니다." }),
    ).toBeVisible();
    const meta = JSON.parse(readFileSync(join(root, "gateway.pid"), "utf8"));
    const stat = readFileSync("/proc/" + meta.pid + "/stat", "utf8")
      .split(") ")
      .at(-1)!
      .split(" ");
    const args = readFileSync("/proc/" + meta.pid + "/cmdline", "utf8").split(
      "\0",
    );
    expect(args.slice(0, 2)).toEqual([join(root, "build/ez-code"), "gateway"]);
    expect(stat[19]).toBe(meta.start);
    process.kill(meta.pid, "SIGKILL");
    try {
      await expect(
        page.getByText("다시 연결 중", { exact: true }),
      ).toBeVisible();
    } finally {
      execFileSync(control, ["restart"]);
    }
    await expect(page.getByText("Daemon 연결됨", { exact: true })).toBeVisible({
      timeout: 15000,
    });
    await expect(
      page
        .locator("article")
        .filter({ hasText: "로컬 모델 응답을 완료했습니다." }),
    ).toBeVisible();
    await expect(page.getByTestId("status-surface")).toHaveText(
      provider.endsWith("2") ? "완료" : "대기",
    );
    await page.reload();
    await expect(page.getByRole("heading", { name: title })).toBeVisible();
    await expect(
      page
        .locator("article")
        .filter({ hasText: "로컬 모델 응답을 완료했습니다." }),
    ).toHaveCount(1);
    if (width < 600)
      await page.getByRole("button", { name: "세션 목록 열기" }).click();
    await page.getByRole("textbox", { name: "세션 검색" }).fill(title);
    await page.locator(".session-list button.session").click();
    await expect(page.getByRole("heading", { name: title })).toBeVisible();
    expect(errors).toEqual([]);
  });
}

test("로컬 폴더와 GitHub 복제를 등록하고 프로젝트·상태로 세션을 찾는다", async ({
  page,
}) => {
  test.setTimeout(180000);
  const { mkdirSync } = await import("node:fs");
  const local = join(root!, "test-workspaces", "로컬 프로젝트 100%");
  mkdirSync(local, { recursive: true });
  execFileSync("git", ["-C", local, "init", "-q"]);
  execFileSync("git", [
    "-C",
    local,
    "-c",
    "user.name=Test",
    "-c",
    "user.email=test@localhost",
    "commit",
    "--allow-empty",
    "-qm",
    "demo",
  ]);
  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(execFileSync(control, ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await page
    .getByRole("button", { name: "프로젝트 등록", exact: true })
    .click();
  await page.getByLabel("WSL 프로젝트 경로").fill(local);
  await page.getByRole("button", { name: "폴더 등록" }).click();
  await expect(
    page.getByRole("heading", { name: "로컬 프로젝트 100%", exact: true }),
  ).toBeVisible();
  async function create(title: string, provider: string) {
    await page.getByRole("button", { name: "새 세션", exact: true }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("세션 이름").fill(title);
    await dialog.getByLabel("Provider").selectOption(provider);
    await dialog.getByRole("button", { name: "세션 만들기" }).click();
    await expect(page.getByRole("heading", { name: title })).toBeVisible();
  }
  await create("로컬 프로젝트 대화", "provider-v1");
  await page
    .getByRole("button", { name: "프로젝트 등록", exact: true })
    .click();
  await page.getByRole("button", { name: "GitHub 복제", exact: true }).click();
  await page
    .getByLabel("GitHub 저장소")
    .fill("https://github.com/octocat/Hello-World");
  await expect(page.locator(".destination")).toContainText(
    "octocat/hello-world",
  );
  await page.getByRole("button", { name: "복제 후 등록" }).click();
  await expect(
    page.getByRole("heading", { name: "hello-world", exact: true }),
  ).toBeVisible({ timeout: 35000 });
  const remote = execFileSync(
    "git",
    [
      "-C",
      join(root!, "projects/octocat/hello-world"),
      "remote",
      "get-url",
      "origin",
    ],
    { encoding: "utf8" },
  ).trim();
  expect(remote).toBe("https://github.com/octocat/hello-world.git");
  await create("복제 프로젝트 대화", "provider-v2");
  const scope = page.getByLabel("프로젝트 필터");
  await scope.selectOption("");
  await expect(page.locator(".session-list")).toContainText(
    "로컬 프로젝트 대화",
  );
  await expect(page.locator(".session-list")).toContainText(
    "복제 프로젝트 대화",
  );
  await page.getByRole("textbox", { name: "세션 검색" }).fill("프로젝트 대화");
  await page.getByLabel("세션 상태 필터").selectOption("running");
  await expect(page.locator(".session-list button.session")).toHaveCount(0);
  await page.getByLabel("세션 목록 보기").selectOption("status");
  await page.getByLabel("세션 상태 필터").selectOption("idle");
  await expect(page.locator(".session-group")).toContainText("대기");
  await expect(page.locator(".session-list button.session")).toHaveCount(2);
  const selected = await scope
    .locator("option")
    .filter({ hasText: "로컬 프로젝트 100%" })
    .getAttribute("value");
  await scope.selectOption(selected!);
  await expect(page.locator(".session-list button.session")).toHaveCount(1);
  await expect(page.locator(".session-list button.session")).toContainText(
    "로컬 프로젝트 대화",
  );
  execFileSync(control, ["stop-daemon"]);
  execFileSync(control, ["start"], { timeout: 110000 });
  await page.reload();
  await expect(
    page.getByRole("heading", { name: "로컬 프로젝트 100%", exact: true }),
  ).toBeVisible();
  await expect(page.locator(".session-list button.session")).toContainText(
    "로컬 프로젝트 대화",
  );
  await scope.selectOption("");
  await expect(page.locator(".session-list")).toContainText(
    "복제 프로젝트 대화",
  );
});
