import { expect, type Locator } from "@playwright/test";

export async function scanFileTree(list: Locator, last: string) {
  const target = list.getByRole("button", { name: last, exact: true });
  const observed = await list.evaluate(async (element, name) => {
    function numRows() { return element.querySelectorAll(".workspace-tree button").length; }
    function displayed() {
      const target = [...element.querySelectorAll<HTMLElement>(".workspace-tree button")].find((button) => button.textContent?.trim() === name);
      const viewport = element.getBoundingClientRect();
      const rect = target?.getBoundingClientRect();
      return !!rect && rect.bottom > viewport.top && rect.top < viewport.bottom;
    }
    const next = () => new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
    const start = performance.now();
    element.scrollTop = 0;
    await next();
    let maxFileButtons = 0;
    let maxFileTreeElements = 0;
    let found = false;
    let hops = 0;
    const frames: number[] = [];
    while (hops < 160) {
      maxFileButtons = Math.max(maxFileButtons, numRows());
      maxFileTreeElements = Math.max(maxFileTreeElements, element.querySelectorAll("*").length);
      if (displayed()) { found = true; break; }
      const before = element.scrollTop;
      const started = performance.now();
      element.scrollTop += Math.max(1, element.clientHeight - 32);
      await next();
      await next();
      frames.push(performance.now() - started);
      hops++;
      if (element.scrollTop === before) break;
    }
    return { reachable: found, maxFileButtons, maxFileTreeElements, steps: hops,
      scrollMs: performance.now() - start, frames };
  }, last);
  expect(observed.reachable).toBe(true);
  await expect(target).toBeInViewport();
  return observed;
}
