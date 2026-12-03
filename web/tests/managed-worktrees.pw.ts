import { workspacePanel } from "./shell-controls";
import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project } from "../src/state";

test("관리 Worktree에서 충돌 뒤 다시 검토하고 보관할 작업 경로를 확인한다", async ({ page }) => {
  const instance = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!instance || realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")) throw Error("Use a disposable instance");
  const root = realpathSync(instance);
  const { Local, Public } = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  expect(Public).toBe(0);
  const base = "http://localhost:" + Local;
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  const directory = mkdtempSync(join(root, "test-workspaces", "managed-worktree-"));
  const registration = await page.request.post(base + "/api/projects", { headers: { Origin: base }, data: { directory } });
  expect(registration.ok()).toBeTruthy();
  const project: Project = await registration.json();
  const source = project.workspaces[0];
  const api = "/api/workspaces/" + encodeURIComponent(source.id) + "/managed-worktrees";
  const item = {
    id: "managed-fixture", workspace: "child-fixture", source: source.id, project: project.id,
    base: "b".repeat(40), branch: "fixture/isolated", directory: join(root, "managed-worktrees", "managed-fixture"), status: "ready",
  };
  const patch = (text: string) => "diff --git a/fixture.txt b/fixture.txt\n--- a/fixture.txt\n+++ b/fixture.txt\n@@ -1 +1 @@\n-old\n+" + text;
  let state: typeof item | undefined;
  const prior = { ...item, id: "e".repeat(32), branch: "fixture/recoverable", status: "creating" };
  let recoveries = 0;
  let changed = false;
  let apply = 0;
  let create = 0;
  await page.route("**" + api, (route) => {
    if (route.request().method() === "POST") {
      const { requestId } = route.request().postDataJSON();
      expect(requestId).toMatch(/^[0-9a-f]{32}$/);
      if (requestId === prior.id) {
        recoveries++;
        prior.status = "ready";
        return route.fulfill({ json: prior });
      }
      create++;
      state = item;
      return route.fulfill({ json: item });
    }
    return route.fulfill({ json: { items: state ? [state, prior] : [prior] } });
  });
  await page.route("**" + api + "/" + item.id + "/review", (route) => route.fulfill({ json: {
    revision: (changed ? "2" : "1").repeat(64), patch: patch(changed ? "rechecked-new" : "first-change"), applicable: true,
  } }));
  await page.route("**" + api + "/" + item.id + "/apply", (route) => {
    const { revision } = route.request().postDataJSON();
    expect(revision).toBe((changed ? "2" : "1").repeat(64));
    apply++;
    if (!changed) {
      changed = true;
      return route.fulfill({ status: 409, body: "원본 작업 경로에 검토 이후 변경이 있습니다." });
    }
    state = { ...item, status: "applied" };
    return route.fulfill({ json: state });
  });
  await page.route("**" + api + "/" + item.id + "/reclaim", (route) => {
    expect(route.request().postDataJSON()).toEqual({ revision: "2".repeat(64) });
    state = { ...item, status: "archived", directory: join(root, "archived-worktrees", item.id) };
    return route.fulfill({ json: state });
  });
  await page.getByRole("button", { name: project.name + " 프로젝트 열기" }).click();
  await page.getByRole("button", { name: "작업 경로 도구", exact: true }).click();
  const dialog = workspacePanel(page);
  await dialog.getByRole("button", { name: "관리 Worktree", exact: true }).click();
  await expect(dialog.getByRole("heading", { name: prior.branch + " · 생성 중" })).toBeVisible();
  await dialog.getByRole("button", { name: "Worktree 생성 재시도" }).click();
  await expect(dialog.getByRole("heading", { name: prior.branch + " · 준비됨" })).toBeVisible();
  expect(recoveries).toBe(1);
  await dialog.getByRole("button", { name: "관리 Worktree 생성" }).click();
  await expect(dialog.getByRole("heading", { name: item.branch + " · 준비됨" })).toBeVisible();
  await dialog.getByRole("article").filter({ hasText: item.branch }).getByRole("button", { name: "변경 검토" }).click();
  await expect(dialog.getByLabel("적용할 패치")).toContainText("first-change");
  await dialog.getByRole("button", { name: "변경 적용 준비" }).click();
  expect(apply).toBe(0);
  await dialog.getByRole("button", { name: "패치 적용 확인" }).click();
  await expect(dialog.getByText("다시 검토해 주세요.", { exact: false })).toBeVisible();
  await expect(dialog.getByRole("heading", { name: item.branch + " · 준비됨" })).toBeVisible();
  await expect(dialog.getByLabel("적용할 패치")).toHaveCount(0);
  await dialog.getByRole("article").filter({ hasText: item.branch }).getByRole("button", { name: "변경 검토" }).click();
  await expect(dialog.getByLabel("적용할 패치")).toContainText("rechecked-new");
  await dialog.getByRole("button", { name: "변경 적용 준비" }).click();
  await dialog.getByRole("button", { name: "패치 적용 확인" }).click();
  await expect(dialog.getByRole("heading", { name: item.branch + " · 적용됨" })).toBeVisible();
  await dialog.getByRole("article").filter({ hasText: item.branch }).getByRole("button", { name: "변경 검토" }).click();
  await dialog.getByRole("button", { name: "Worktree 보관 준비" }).click();
  await expect(dialog.getByText("추적하지 않거나 무시된 파일도 보존됩니다.", { exact: false })).toBeVisible();
  await dialog.getByRole("button", { name: "보관 확인" }).click();
  await expect(dialog.getByRole("heading", { name: item.branch + " · 보관됨" })).toBeVisible();
  expect(create).toBe(1);
  expect(apply).toBe(2);
});
