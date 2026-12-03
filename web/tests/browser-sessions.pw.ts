import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

const root = process.env.EZ_CODE_INSTANCE_ROOT;
if (!root || realpathSync(root) === join(homedir(), ".local/share/ez-code-dev"))
  throw Error("Requires a private instance");
const cfg = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
if (cfg.Public) throw Error("Requires a loopback Gateway");
const base = "http://localhost:" + cfg.Local;
const control = resolve("../scripts/dev");

async function pair(page: Page, name: string) {
  await page.goto(base);
  await page
    .getByLabel("페어링 코드")
    .fill(execFileSync(control, ["pair"], { encoding: "utf8" }).trim());
  await page.getByLabel("브라우저 이름 (선택)").fill(name);
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByText("Daemon 연결됨", { exact: true })).toBeVisible();
}

test("PC 브라우저 한 대를 해제하면 열린 스트림이 닫히고 다른 브라우저는 Gateway 재시작 후에도 연결된다", async ({
  browser,
}) => {
  const first = await browser.newContext();
  const second = await browser.newContext();
  try {
    const a = await first.newPage();
    const b = await second.newPage();
    await pair(a, "검토 PC A");
    await pair(b, "검토 PC B");
    await b.getByRole("button", { name: "설정", exact: true }).click();
    await b
      .getByRole("button", { name: "로컬 브라우저 연결", exact: true })
      .click();
    const panel = b.getByRole("region", { name: "로컬 브라우저 연결" });
    const aRow = panel
      .locator("div")
      .filter({ has: b.getByText("검토 PC A", { exact: true }) })
      .first();
    await aRow.getByRole("button", { name: "연결 해제" }).click();
    await aRow.getByRole("button", { name: "해제 확인" }).click();
    await expect(a.getByLabel("페어링 코드")).toBeVisible();
    expect((await a.request.get(base + "/api/state")).status()).toBe(401);
    execFileSync(control, ["restart"]);
    await b.reload();
    await expect(b.getByText("Daemon 연결됨", { exact: true })).toBeVisible();
    await b.getByRole("button", { name: "설정", exact: true }).click();
    await b
      .getByRole("button", { name: "로컬 브라우저 연결", exact: true })
      .click();
    await expect(panel.getByText("검토 PC A", { exact: true })).toHaveCount(0);
    await panel.getByRole("button", { name: "로그아웃", exact: true }).click();
    await panel.getByRole("button", { name: "해제 확인" }).click();
    await expect(b.getByLabel("페어링 코드")).toBeVisible();
    expect((await b.request.get(base + "/api/state")).status()).toBe(401);
  } finally {
    await Promise.all([first.close(), second.close()]);
  }
});
