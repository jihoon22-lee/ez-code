import { test, expect } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

const root = join(homedir(), ".local/share/ez-code-dev");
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
    if (width < 600) {
      await page.goto("https://" + access.DNS + ":" + access.Public);
    } else {
      await page.goto(base);
      await page
        .getByLabel("페어링 코드")
        .fill(execFileSync(control, ["pair"], { encoding: "utf8" }).trim());
      await page.getByRole("button", { name: "연결하기" }).click();
    }
    await expect(
      page.getByRole("heading", { name: "demo", exact: true }),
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
    expect(args.slice(0, 2)).toEqual([resolve("../bin/ez-code"), "gateway"]);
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
    await page.locator(".session-list button").click();
    await expect(page.getByRole("heading", { name: title })).toBeVisible();
    expect(errors).toEqual([]);
  });
}
