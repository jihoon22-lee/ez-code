import { openActivity } from "./shell-controls";
import { expect, test } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project, Session, Snapshot } from "../src/state";

test("병렬 워크플로에서 선행 작업, 읽기 전용 검토, 후속 승인 및 취소를 확인한다", async ({ page }) => {
  page.setDefaultTimeout(12000);
  const instance = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!instance || realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")) throw Error("Use a disposable instance");
  const root = realpathSync(instance);
  const { Local, Public } = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  expect(Public).toBe(0);
  const base = "http://localhost:" + Local;
  const headers = { Origin: base };
  const provider = "provider-v2";
  const model = "demo/demo";
  const agent = "build";
  const title = "DAG 원본 세션";
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  await expect.poll(async () => {
    const response = await page.request.get(base + "/api/state");
    return response.ok() && (await response.json() as Snapshot).providers.some((row) =>
      row.id === provider && row.health.api && row.lifecycle === "running");
  }, { timeout: 30000 }).toBe(true);
  const directory = mkdtempSync(join(root, "test-workspaces", "workflow-dag-"));
  const created = await page.request.post(base + "/api/projects", { headers, data: { directory } });
  expect(created.ok()).toBeTruthy();
  const project: Project = await created.json();
  const workspace = project.workspaces[0].id;
  const response = await page.request.post(base + "/api/sessions", {
    headers, data: { title, project: project.id, workspace, provider, model, agent },
  });
  expect(response.ok(), await response.text()).toBeTruthy();
  const session: Session = await response.json();
  const source = { session: session.key, project: project.id, workspace, provider, title };
  const target = { workspace, provider, model, agent };
  const checked = { ...target, project: project.id, directory, crossProject: false, returnRequiresApproval: false, usesPreviousResult: false };
  const first = { ...checked, index: 0, key: "step-1", mode: "write", after: [] };
  const second = { ...checked, index: 1, key: "step-2", mode: "review", after: ["step-1"],
    delegates: [{ ...target, alias: "target-1", node: "step-2", destination: checked }] };
  const third = { ...checked, index: 2, key: "follow-up-1", mode: "write", after: ["step-2"] };
  const goal = "쓰기 후 검토";
  const proposal = { id: "proposal-1", task: "review", goal: "추가 확인 <img src='https://untrusted.invalid/extra'>", destination: third, approved: false };
  const preview = { preview: "dag-preview", expiresAt: Date.now() + 120000, crossProject: false,
    scope: { source, goal, summary: "", files: [], steps: [first, second] } };
  let createdWorkflow = false;
  let proposalApproved = false;
  let cancelled = false;
  const workflow = () => ({ id: "dag-fixture", source, goal, parallel: true,
    status: cancelled ? "cancelled" : proposalApproved ? "running" : "succeeded", created: 1, updated: 2,
    tasks: [
      { id: "write", index: 0, destination: first, status: "succeeded" },
      { id: "review", index: 1, destination: second, status: "succeeded" },
      ...(proposalApproved ? [{ id: "followup", index: 2, destination: third, status: cancelled ? "cancelled" : "running" }] : []),
    ],
    composed: [{ task: "review", key: "step-2", status: "succeeded", result: { id: "result", role: "assistant", text: "검토 근거" } }],
    proposals: [{ ...proposal, approved: proposalApproved }],
  });
  await page.route("**/api/workflows/preview", (route) => {
    expect(route.request().postDataJSON()).toEqual({
      source: session.key, goal, summary: "", files: [], dag: [
        { ...target, key: "step-1", mode: "write", after: [], delegates: [] },
        { ...target, key: "step-2", mode: "review", after: ["step-1"], delegates: [{ ...target, alias: "target-1" }] },
      ],
    });
    return route.fulfill({ json: preview });
  });
  await page.route(/\/api\/workflows(?:\?session=[^&]+)?$/, (route) => {
    if (route.request().method() === "POST") {
      expect(route.request().postDataJSON()).toEqual({ preview: "dag-preview", allowCrossProject: false });
      createdWorkflow = true;
      return route.fulfill({ status: 201, json: { workflow: workflow() } });
    }
    return route.fulfill({ json: { workflows: createdWorkflow ? [workflow()] : [] } });
  });
  await page.route("**/api/workflows/dag-fixture/proposals/proposal-1/preview", (route) =>
    route.fulfill({ json: { ...preview, preview: "proposal-token", scope: {
      source, goal: proposal.goal, summary: "명시적인 후속 맥락", files: [], steps: [third],
    } } }),
  );
  await page.route("**/api/workflows/dag-fixture/proposals/proposal-1/approve", (route) => {
    expect(route.request().postDataJSON()).toEqual({ preview: "proposal-token" });
    proposalApproved = true;
    return route.fulfill({ json: { workflow: workflow() } });
  });
  await page.route("**/api/workflows/dag-fixture/cancel", (route) => {
    cancelled = true;
    return route.fulfill({ json: { workflow: workflow() } });
  });

  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog", { name: "명령 팔레트" });
  await palette.getByRole("combobox").fill(session.key);
  await palette.getByRole("option").filter({ hasText: title }).first().click();
  const pane = page.locator("[data-session-key]").filter({ hasText: title });
  await openActivity(pane);
  await pane.getByRole("button", { name: "워크플로 위임", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "워크플로 위임" });
  await dialog.getByLabel("목표", { exact: true }).fill(goal);
  await dialog.getByLabel("실행 구성").selectOption("parallel");
  async function setDestination(group: ReturnType<typeof page.getByRole>) {
    await group.getByRole("combobox", { name: "대상 작업 경로", exact: true }).first().selectOption(workspace);
    await group.getByRole("combobox", { name: "대상 Provider", exact: true }).first().selectOption(provider);
    await group.getByRole("combobox", { name: "대상 모델", exact: true }).first().selectOption(model);
    await group.getByRole("combobox", { name: "대상 모드", exact: true }).first().selectOption(agent);
  }
  await setDestination(dialog.getByRole("group", { name: "작업 1", exact: true }));
  await dialog.getByRole("button", { name: "병렬 작업 추가" }).click();
  const review = dialog.getByRole("group", { name: "작업 2", exact: true });
  await review.getByLabel("작업 방식").selectOption("review");
  await review.getByRole("checkbox", { name: "작업 1" }).check();
  await setDestination(review);
  await review.getByRole("button", { name: "위임 대상 추가" }).click();
  await setDestination(review.getByRole("group", { name: "위임 대상 1", exact: true }));
  await dialog.getByRole("button", { name: "전송 내용 미리보기" }).click();
  await expect(dialog.getByText("전송 미리보기", { exact: true })).toBeVisible();
  await expect(dialog.getByText("읽기 전용 검토", { exact: true })).toBeVisible();
  await expect(dialog.getByText("선행 작업 · 1", { exact: true })).toBeVisible();
  await expect(dialog.getByText("위임 제안 대상 · target-1", { exact: false })).toBeVisible();
  await dialog.getByRole("button", { name: "승인하고 위임" }).click();
  await expect(dialog).toHaveCount(0);
  const region = pane.getByRole("region", { name: "워크플로 위임 현황" });
  await region.getByText("병렬 작업 결과 모아보기").click();
  await expect(region.getByText("검토 근거", { exact: true })).toBeVisible();

  await region.getByRole("button", { name: "위임 제안 미리보기" }).click();
  const proposalDialog = page.getByRole("dialog", { name: "후속 위임 전송 미리보기" });
  await expect(proposalDialog.getByText(proposal.goal)).toBeVisible();
  await expect(proposalDialog.locator("img")).toHaveCount(0);
  expect(proposalApproved).toBe(false);
  await proposalDialog.getByRole("button", { name: "제안 승인하고 실행" }).click();
  await expect(region.getByText("승인됨", { exact: true })).toBeVisible();
  await region.getByRole("button", { name: "위임 취소", exact: true }).click();
  expect(cancelled).toBe(false);
  await region.getByRole("button", { name: "위임 취소 확인", exact: true }).click();
  await expect(region.getByText(goal + " · 취소됨")).toBeVisible();
});

test("먼저 실행할 쓰기 작업 없이 읽기 전용 검토 두 개를 미리본다", async ({ page }) => {
  page.setDefaultTimeout(12000);
  const instance = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!instance || realpathSync(instance) === join(homedir(), ".local/share/ez-code-dev")) throw Error("Use a disposable instance");
  const root = realpathSync(instance);
  const { Local, Public } = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  expect(Public).toBe(0);
  const base = "http://localhost:" + Local;
  const headers = { Origin: base };
  const title = "독립 검토 원본";
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  let provider = "";
  await expect.poll(async () => {
    const response = await page.request.get(base + "/api/state");
    if (!response.ok()) return false;
    const available = (await response.json() as Snapshot).providers.find((row) =>
      row.capabilities?.scopedReview?.available && row.lifecycle === "running" && row.health.api);
    provider = available?.id ?? "";
    return !!provider;
  }, { timeout: 30000 }).toBe(true);
  const directory = mkdtempSync(join(root, "test-workspaces", "workflow-review-pair-"));
  const registration = await page.request.post(base + "/api/projects", { headers, data: { directory } });
  expect(registration.ok()).toBeTruthy();
  const project: Project = await registration.json();
  const workspace = project.workspaces[0].id;
  const response = await page.request.post(base + "/api/sessions", {
    headers, data: { title, project: project.id, workspace, provider, model: "demo/demo", agent: "build" },
  });
  expect(response.ok(), await response.text()).toBeTruthy();
  const session: Session = await response.json();
  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog", { name: "명령 팔레트" });
  await palette.getByRole("combobox").fill(session.key);
  await palette.getByRole("option").filter({ hasText: title }).first().click();
  await openActivity(page.locator("[data-session-key]"));
  await page.locator("[data-session-key]").getByRole("button", { name: "워크플로 위임", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "워크플로 위임" });
  await dialog.getByLabel("목표", { exact: true }).fill("독립 검토 두 개");
  await dialog.getByLabel("실행 구성").selectOption("parallel");
  await dialog.getByRole("button", { name: "병렬 작업 추가" }).click();
  for (const index of [1, 2]) {
    const node = dialog.getByRole("group", { name: "작업 " + index, exact: true });
    await node.getByRole("combobox", { name: "작업 방식" }).selectOption("review");
    await node.getByRole("combobox", { name: "대상 작업 경로" }).selectOption(workspace);
    await node.getByRole("combobox", { name: "대상 Provider" }).selectOption(provider);
    await node.getByRole("combobox", { name: "대상 모델" }).selectOption("demo/demo");
    await node.getByRole("combobox", { name: "대상 모드" }).selectOption("build");
  }
  await expect(dialog.getByRole("checkbox", { name: "작업 1" })).not.toBeChecked();
  const preview = page.waitForResponse((response) => response.url() === base + "/api/workflows/preview");
  await dialog.getByRole("button", { name: "전송 내용 미리보기" }).click();
  const result = await preview;
  expect(result.status(), await result.text()).toBe(200);
  expect(result.request().postDataJSON().dag.map(({ mode, after }: { mode: string; after: string[] }) => ({ mode, after }))).toEqual([
    { mode: "review", after: [] }, { mode: "review", after: [] },
  ]);
  await expect(dialog.getByText("전송 미리보기", { exact: true })).toBeVisible();
  await expect(dialog.getByText("읽기 전용 검토", { exact: true })).toHaveCount(2);
});
