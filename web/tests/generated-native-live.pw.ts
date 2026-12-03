import { openActivity } from "./shell-controls";
import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

const fixture = process.env.EZ_CODE_TEST_SURFACE_SESSIONS;
type Scenes = Record<"form" | "review" | "table", string>;

async function openSurface(page: Page, key: string, title: string) {
  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog", { name: "명령 팔레트" });
  await palette.getByRole("combobox").fill(key);
  await palette.getByRole("option").filter({ hasText: title }).first().click();
  const pane = page.locator("[data-session-key]").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
  await expect(pane).toHaveAttribute("data-session-key", key);
  await openActivity(pane);
  await pane.getByRole("button", { name: "세션 인사이트" }).click();
  return pane.locator(".work-surfaces");
}

test("두 고정 Native의 생성 화면을 복원하고 원래 세션의 양식에 응답한다", async ({ page }) => {
  test.skip(!fixture, "Requires prepared live Native tool sessions");
  const sessions = JSON.parse(fixture!) as Record<"v1" | "v2", Scenes>;
  const instance = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!instance || realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")) {
    throw Error("A disposable instance is required");
  }
  const { Local, Public } = JSON.parse(readFileSync(join(realpathSync(instance), "access.json"), "utf8"));
  expect(Public).toBe(0);
  const base = "http://localhost:" + Local;
  const external: string[] = [];
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.protocol.startsWith("http") && url.origin !== base) {
      external.push(url.origin);
      return route.abort();
    }
    return route.continue();
  });
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  for (const protocol of ["v1", "v2"] as const) {
    const table = await openSurface(page, sessions[protocol].table, "UI " + protocol + " table");
    await expect(table.getByRole("heading", { name: "Fixture table" })).toBeVisible();
    await expect(table.getByRole("table")).toBeVisible();
    await expect(table.getByRole("cell", { name: "A local marker." })).toBeVisible();
    const review = await openSurface(page, sessions[protocol].review, "UI " + protocol + " review");
    await expect(review.getByRole("heading", { level: 2, name: "Fixture review" })).toBeVisible();
    await expect(review.getByRole("heading", { level: 3, name: "Evidence" })).toBeVisible();
    await expect(review.locator(".work-surface-review").first()).toBeVisible();
    await expect(review.locator("img, a, script")).toHaveCount(0);
    const form = await openSurface(page, sessions[protocol].form, "UI " + protocol + " form");
    await expect(form.getByRole("heading", { name: "Pick a color" })).toBeVisible();
    await form.getByRole("textbox", { name: "Color" }).fill("sapphire");
    const response = page.waitForResponse((response) =>
      response.request().method() === "POST" &&
      new URL(response.url()).pathname.startsWith("/api/sessions/" + encodeURIComponent(sessions[protocol].form) + "/surfaces/") &&
      response.url().endsWith("/answer"),
    );
    await form.getByRole("button", { name: "보내기", exact: true }).click();
    expect((await response).status()).toBe(204);
    await expect(form.getByText("이 양식은 종료되었습니다.")).toBeVisible();
    await expect(form.getByRole("textbox")).toHaveCount(0);
  }
  expect(external).toEqual([]);
});
