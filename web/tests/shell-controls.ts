import type { Locator, Page } from "@playwright/test";

export function workspacePanel(page: Page) {
  return page.getByRole("region", { name: "작업 경로 도구", exact: true })
    .or(page.getByRole("dialog", { name: "작업 경로 도구", exact: true }));
}

export async function openActivity(pane: Locator) {
  const summary = pane.locator(".session-details > summary");
  await summary.waitFor();
  if (!(await pane.locator(".session-details").evaluate((node) => (node as HTMLDetailsElement).open))) {
    await summary.click();
  }
}
