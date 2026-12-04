import { openActivity } from "./shell-controls";
import { expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, Session, Snapshot } from "../src/state";

function loopback() {
  const instance = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!instance || realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")) throw Error("Use a disposable instance");
  const root = realpathSync(instance);
  const { Local, Public } = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  expect(Public).toBe(0);
  return { root, base: "http://localhost:" + Local };
}

async function pair(page: Page, base: string) {
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
}

async function choose(page: Page, key: string, title: string) {
  await page.keyboard.press("Control+k");
  const dialog = page.getByRole("dialog", { name: "명령 팔레트" });
  await dialog.getByRole("combobox").fill(key);
  await dialog.getByRole("option").filter({ hasText: title }).first().click();
  const pane = page.locator("[data-session-key]").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
  await expect(pane).toHaveAttribute("data-session-key", key);
  return pane;
}

const previewEndpoint = "/api/workflows/preview";
const evidence = "대상에서 확인한 결과";
const goal = "선택한 파일 검토";
const summary = "직접 입력한 최소 맥락";
const file = "fixture.txt";

test("프로젝트 간 위임은 전송과 결과 반환을 별도로 승인한다", async ({ page }) => {
  const { root, base } = loopback();
  const headers = { Origin: base };
  await pair(page, base);
  await expect.poll(async () => {
    const response = await page.request.get(base + "/api/state");
    return response.ok() && (await response.json() as Snapshot).providers.some((provider) =>
      provider.id === "provider-v2" && provider.health.api && provider.lifecycle === "running");
  }, { timeout: 30000 }).toBe(true);
  async function makeScope(prefix: string, title: string) {
    const directory = mkdtempSync(join(root, "test-workspaces", prefix));
    const registered = await page.request.post(base + "/api/projects", { headers, data: { directory } });
    expect(registered.ok()).toBeTruthy();
    const project: Project = await registered.json();
    const created = await page.request.post(base + "/api/sessions", { headers, data: {
      project: project.id, workspace: project.workspaces[0].id, provider: "provider-v2", model: "demo/demo", agent: "build", title,
    } });
    expect(created.ok(), await created.text()).toBeTruthy();
    const session: Session = await created.json();
    return { directory, session: session.key, project: project.id, workspace: project.workspaces[0].id, provider: "provider-v2", title };
  }
  const source = await makeScope("handoff-src-", "위임 원본");
  const target = await makeScope("handoff-dst-", "위임 대상");
  const destination = { index: 0, project: target.project, workspace: target.workspace, directory: target.directory,
    provider: "provider-v2", model: "demo/demo", agent: "build", crossProject: true, usesPreviousResult: false, returnRequiresApproval: true };
  const baseScope = { goal, summary, source, steps: [destination], files: [{
    project: source.project, workspace: source.workspace, path: file, size: 4, text: "file", sha256: "f".repeat(64),
  }] };
  let previews = 0;
  let approved = false;
  let returned = false;
  let rejected = 0;
  let returnCalls = 0;
  let approvals = 0;
  let loseAcknowledgement = false;
  await page.route("**" + previewEndpoint, (route) => {
    expect(route.request().postDataJSON()).toEqual({
      source: source.session, goal, summary, files: [{ workspace: source.workspace, path: file }],
      steps: [{ workspace: target.workspace, provider: "provider-v2", model: "demo/demo", agent: "build" }],
    });
    return route.fulfill({ json: { preview: "preview-" + ++previews, expiresAt: Date.now() + 60000, crossProject: true, scope: baseScope } });
  });
  await page.route("**/api/workflows/previews/*", (route) => {
    expect(route.request().method()).toBe("DELETE");
    rejected++;
    return route.fulfill({ status: 204 });
  });
  const result = { id: "fixture-result", role: "assistant", text: evidence };
  const getWorkflow = (showResult: boolean) => ({ id: "wf-fixture", source, goal, status: "succeeded", created: 1, updated: 2,
    tasks: [{ id: "task-fixture", index: 0, destination, session: target.session,
      status: "succeeded", returnRequired: true, returned, ...(showResult ? { result } : {}) }],
  });
  await page.route(/\/api\/workflows(?:\?session=[^&]+)?$/, (route) => {
    if (route.request().method() === "POST") {
      expect(route.request().postDataJSON()).toEqual({ preview: "preview-" + previews, allowCrossProject: true });
      approvals++;
      approved = true;
      if (loseAcknowledgement) return route.abort("connectionreset");
      return route.fulfill({ status: 201, json: { workflow: getWorkflow(false) } });
    }
    const session = new URL(route.request().url()).searchParams.get("session");
    return route.fulfill({ json: { workflows: approved ? [getWorkflow(returned || session === target.session)] : [] } });
  });
  await page.route("**/api/workflows/wf-fixture/tasks/task-fixture/return-preview", (route) =>
    route.fulfill({ json: { preview: "return-preview", expiresAt: Date.now() + 60000, crossProject: true,
      scope: { source: target, destination: source, result, truncated: false },
    } }),
  );
  await page.route("**/api/workflows/wf-fixture/tasks/task-fixture/return", (route) => {
    expect(route.request().postDataJSON()).toEqual({ preview: "return-preview", allowCrossProject: true });
    returnCalls++;
    returned = true;
    return route.fulfill({ json: { workflow: getWorkflow(true) } });
  });
  const pane = await choose(page, source.session, source.title);
  async function openPreview() {
    await openActivity(pane);
    await pane.getByRole("button", { name: "워크플로 위임", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "워크플로 위임" });
    await dialog.getByLabel("목표", { exact: true }).fill(goal);
    await dialog.getByLabel("전달할 요약").fill(summary);
    await dialog.getByRole("button", { name: "파일 참조 추가" }).click();
    await dialog.getByLabel("상대 파일 경로").fill(file);
    await dialog.getByLabel("대상 작업 경로").selectOption(target.workspace);
    await dialog.getByLabel("대상 Provider").selectOption("provider-v2");
    await dialog.getByLabel("대상 모델").selectOption("demo/demo");
    await dialog.getByLabel("대상 모드").selectOption("build");
    await dialog.getByRole("button", { name: "전송 내용 미리보기" }).click();
    await expect(dialog.getByText("전송 미리보기")).toBeVisible();
    await expect(dialog.getByText("file", { exact: true })).toBeVisible();
    await expect(dialog.getByText(summary)).toBeVisible();
    await expect(dialog.getByRole("button", { name: "승인하고 위임" })).toBeDisabled();
    return dialog;
  }
  let dialog = await openPreview();
  await dialog.getByRole("button", { name: "위임 거절" }).click();
  await expect(dialog).toHaveCount(0);
  expect(rejected).toBe(1);
  expect(approved).toBe(false);

  dialog = await openPreview();
  await dialog.getByRole("checkbox").check();
  await dialog.getByRole("button", { name: "승인하고 위임" }).click();
  await expect(pane.getByText(goal + " · 완료")).toBeVisible();
  await expect(pane.getByText(evidence)).toHaveCount(0);
  const sourceHistory=pane.getByRole("region",{name:"워크플로 위임 현황"});
  await sourceHistory.getByRole("button", { name: "대상 세션 열기" }).click();
  const child = page.locator("[data-session-key]").filter({ has: page.getByRole("heading", { name: target.title, exact: true }) });
  await openActivity(child);
  await child.getByRole("button", { name: "위임 내역" }).click();
  await child.getByRole("button", { name: "반환 내용 미리보기" }).click();
  const returnDialog = page.getByRole("dialog", { name: "프로젝트 간 결과 반환" });
  await expect(returnDialog.getByText(evidence, { exact: true })).toBeVisible();
  await expect(returnDialog.getByRole("button", { name: "승인하고 반환" })).toBeDisabled();
  await returnDialog.getByRole("button", { name: "반환 거절" }).click();
  expect(returnCalls).toBe(0);
  await child.getByRole("button", { name: "반환 내용 미리보기" }).click();
  await returnDialog.getByRole("checkbox").check();
  await returnDialog.getByRole("button", { name: "승인하고 반환" }).click();
  await expect(returnDialog).toHaveCount(0);
  await child.getByRole("region",{name:"워크플로 위임 현황"}).getByRole("button", { name: "원래 세션 열기" }).click();
  await openActivity(pane);
  await pane.getByRole("button", { name: "위임 내역" }).click();
  await expect(sourceHistory.getByText(evidence,{exact:true})).toBeVisible();
  await expect(pane.locator(".history").getByText(evidence,{exact:true})).toBeVisible();
  expect(returnCalls).toBe(1);
  loseAcknowledgement = true;
  dialog = await openPreview();
  await dialog.getByRole("checkbox").check();
  await dialog.getByRole("button", { name: "승인하고 위임" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("전송 결과를 확인할 수 없습니다. 이 세션의 위임 목록에서 상태를 확인해 주세요.");
  await expect(dialog.getByRole("button", { name: "승인하고 위임" })).toBeDisabled();
  expect(approvals).toBe(2);
  await dialog.getByRole("button", { name: "닫기", exact: true }).last().click();
  await page.getByRole("button", { name: "전체 프로젝트 개요" }).click();
  await page.getByText("실행 및 위임 기록", { exact: true }).click();
  const global = page.getByRole("region", { name: "워크플로 위임 현황" });
  await global.getByText(goal + " · 완료").click();
  await expect(global.getByText(evidence, { exact: true })).toBeVisible();
});
