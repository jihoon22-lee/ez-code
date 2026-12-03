import { workspacePanel } from "./shell-controls";
import { devices, expect, test, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, symlinkSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Project } from "../src/state";
import { scanFileTree } from "./file-tree-probe";

function isolated() {
  const directory = process.env.EZ_CODE_INSTANCE_ROOT;
  if (!directory || realpathSync(directory) === join(homedir(), ".local/share/ez-code-dev")) throw Error("Use a disposable instance");
  const root = realpathSync(directory);
  const { Local, Public } = JSON.parse(readFileSync(join(root, "access.json"), "utf8"));
  expect(Public).toBe(0);
  mkdirSync(join(root, "test-workspaces"), { recursive: true });
  return { root, base: "http://localhost:" + Local };
}
async function openFilePanel(page: Page, base: string, directory: string) {
  await page.goto(base);
  await page.getByLabel("페어링 코드").fill(execFileSync(resolve("../scripts/dev"), ["pair"], { encoding: "utf8" }).trim());
  await page.getByRole("button", { name: "연결하기" }).click();
  await expect(page.getByRole("heading", { name: "전체 프로젝트", exact: true })).toBeVisible();
  const registration = await page.request.post(base + "/api/projects", {
    headers: { Origin: base }, data: { directory },
  });
  expect(registration.ok()).toBeTruthy();
  const project: Project = await registration.json();
  await page.getByRole("button", { name: project.name + " 프로젝트 열기" }).click();
  await page.getByRole("button", { name: "작업 경로 도구", exact: true }).click();
  return workspacePanel(page).locator(".workspace-list");
}

async function nextPage(page: Page, list: ReturnType<Page["locator"]>) {
  const response = page.waitForResponse((response) => {
    const url = new URL(response.url());
    return url.pathname.endsWith("/tree") && url.searchParams.has("cursor") && url.searchParams.get("path") === "";
  });
  await list.getByRole("button", { name: "항목 더 보기", exact: true }).click();
  const received = await response;
  expect(received.ok()).toBeTruthy();
  return (await received.json()).entries as Array<{ name: string; kind: string }>;
}

test("모바일 대형 파일 트리에서 하위 폴더, 키보드 이동 및 마지막 파일을 연다", async ({ browser }) => {
  const { root, base } = isolated();
  const directory = mkdtempSync(join(root, "test-workspaces", "tree-mobile-"));
  mkdirSync(join(directory, "00-nested"));
  writeFileSync(join(directory, "00-nested", "inside.txt"), "nested fixture");
  symlinkSync("00-nested/inside.txt", join(directory, "01-link"));
  for (let index = 0; index < 270; index++) {
    writeFileSync(join(directory, "entry-" + String(index).padStart(4, "0") + ".md"), "file " + index);
  }
  const context = await browser.newContext(devices["Pixel 7"]);
  try {
    const page = await context.newPage();
    const list = await openFilePanel(page, base, directory);
    await nextPage(page, list);
    const loaded = await nextPage(page, list);
    await expect(list.getByRole("button", { name: "항목 더 보기", exact: true })).toHaveCount(0);
    await scanFileTree(list, "00-nested");
    const folder = list.getByRole("button", { name: "00-nested", exact: true });
    await folder.focus();
    await folder.press("ArrowRight");
    await expect(list.getByRole("button", { name: "inside.txt", exact: true })).toBeVisible();
    await folder.press("ArrowDown");
    const child = list.getByRole("button", { name: "inside.txt", exact: true });
    await expect(child).toBeFocused();
    await child.press("ArrowLeft");
    await expect(folder).toBeFocused();
    await folder.press("ArrowLeft");
    await expect(child).toHaveCount(0);
    await folder.press("End");
    const lastAction = loaded.findLast(({ kind }) => kind === "file" || kind === "directory")!;
    await expect(list.getByRole("button", { name: lastAction.name, exact: true })).toBeFocused();
    const lastFile = loaded.findLast(({ kind }) => kind === "file")!.name;
    if (lastAction.name !== lastFile) await page.keyboard.press("ArrowUp");
    const last = list.getByRole("button", { name: lastFile, exact: true });
    await expect(last).toBeFocused();
    await last.press("Enter");
    await expect(last).toHaveAttribute("aria-pressed", "true");
    await expect(workspacePanel(page).getByText("file " + Number(lastFile.slice(6, 10)), { exact: true })).toBeVisible();
    expect(await list.getByRole("button").count()).toBeLessThan(60);
  } finally {
    await context.close();
  }
});

test("실제 작업 경로에서 1100개 파일의 렌더 수와 마지막 파일 스크롤을 측정한다", async ({ page }) => {
  test.skip(process.env.EZ_CODE_PERF_FILE_TREE !== "1", "Opt-in short file-tree benchmark");
  const { root, base } = isolated();
  await page.setViewportSize({ width: 1600, height: 1000 });
  const directory = mkdtempSync(join(root, "test-workspaces", "tree-perf-"));
  for (let index = 0; index < 1100; index++) {
    writeFileSync(join(directory, "entry-" + String(index).padStart(4, "0") + ".md"), "file " + index);
  }
  const started = performance.now();
  const list = await openFilePanel(page, base, directory);
  let lastFile = "";
  for (let index = 0; index < 8; index++) {
    const entries = await nextPage(page, list);
    lastFile = entries.at(-1)!.name;
  }
  await expect(list.getByRole("button", { name: "항목 더 보기", exact: true })).toHaveCount(0);
  const pagesReadyMs = performance.now() - started;
  const stats = await scanFileTree(list, lastFile);
  const last = list.getByRole("button", { name: lastFile, exact: true });
  const openStart = performance.now();
  await last.click();
  await expect(workspacePanel(page).getByText("file " + Number(lastFile.slice(6, 10)), { exact: true })).toBeVisible();
  const fileOpenMs = performance.now() - openStart;
  const report = { files: 1100, pages: 9, pagesReadyMs, fileOpenMs, ...stats };
  if (process.env.EZ_CODE_PERF_TREE_EXPECT_BOUNDED === "1") expect(report.maxFileButtons).toBeLessThan(60);
  writeFileSync(join(root, "file-tree-performance.json"), JSON.stringify(report, null, 2) + "\n", { mode: 0o600 });
  console.log(JSON.stringify({ ...report, frames: undefined }));
});
