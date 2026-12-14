import { expect, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

/** How many Providers the instance registered (providers.json): a live suite runs on every one. */
export function registeredProviders(root: string): number {
  return (JSON.parse(readFileSync(join(root, "providers.json"), "utf8")) as unknown[]).length;
}

export async function openPrivateBrowser(page: Page) {
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const { Local, Public } = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  if (root === join(homedir(), ".local/share/ez-code-dev") || Public !== 0) throw Error("Private instance required");
  const base = "http://localhost:" + Local;
  await page.goto(base);
  await page.locator("#pair-code").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  const headers = { Origin: base };
  const post = async (path: string, data: object) => {
    const res = await page.request.post(base + path, { headers, data });
    expect(res.ok()).toBeTruthy();
    return res.json();
  };
  return { root, base, headers, post };
}
