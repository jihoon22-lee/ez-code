// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending } from "../../../tests/component-fixture";
import { answer, flowOf, forgetFlows, pullOf } from "../../../tests/flow-fixture";
import type { WorkspaceFlow } from "../../lib/flow";
import { pullsArrived, workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { FlowCard } from "./FlowCard";
import { FlowDialogs } from "./FlowDialogs";

let flow = flowOf();
let there = answer();
/** The next read of it, while that is on its way. */
let reading: Promise<WorkspaceFlow> | undefined;
const { render, get, button, click } = componentFixture(({ method, url }) => {
  if (method === "POST") return (there = answer(pullOf(url.includes("/merge") ? { state: "merged" } : { checks: "running" })));
  if (url === "/api/pulls") return [];
  if (url.endsWith("/flow")) return reading ?? flow;
  if (url.endsWith("/git")) return { available: true, staged: [], unstaged: [] };
  if (url.includes("/pull")) return there;
});
/** As the page has them: there while one is open. */
function Dialogs() {
  return useUI((s) => s.flowDialog !== null) && <FlowDialogs />;
}
const title = () => document.querySelector("[role=dialog] h2")?.textContent;
const press = async (label: string) => {
  const at = [...document.querySelectorAll<HTMLButtonElement>("button")].filter((b) => b.textContent?.trim() === label).at(-1)!;
  at.focus();
  await click(at);
};
const focused = (selector: string) => vi.waitFor(() => expect(document.activeElement).toBe(get(selector)));

beforeEach(async () => {
  forgetFlows();
  useUI.setState({ flowDialog: null, flowTarget: null });
  flow = flowOf({ changed: { files: 1 }, ahead: 1, unpushed: 1, commits: [{ hash: "a1", subject: "fix: 만료 처리" }] });
  there = answer();
  reading = undefined;
  await workspaceFlow.reload("w"); // or it would begin with what the test before has read
  await act(async () => pullsArrived(there));
});

it("goes from the review to the pull request and to its CI, in the card it began in", async () => {
  await render(<><FlowCard workspace="w" task="t1" /><Dialogs /></>);
  await press("검토");
  await vi.waitFor(() => expect(title()).toBe("변경 검토"));
  await act(async () => get("[role=radiogroup][aria-label=비교] [aria-checked=false]").click());
  await press("PR 만들기");
  expect(title()).toBe("PR 만들기");
  await press("PR 만들기");
  await vi.waitFor(() => expect(get("[role=dialog] [role=status]").textContent).toContain("PR을 만들었습니다."));
  flow = { ...flow, unpushed: 0 };
  await press("CI 보기");
  await focused('[data-flow-row="CI"]');
  expect(useUI.getState()).toMatchObject({ flowDialog: null, flowTarget: null });
});

it("waits for the CI of a pull request that was just made, which comes with the read that follows", async () => {
  // Without the connection to GitHub, which the pull request turns on, there is no such row.
  const before = (flow = { ...flow, login: false });
  await act(() => workspaceFlow.reload("w"));
  await render(<><FlowCard workspace="w" /><Dialogs /></>);
  for (const after of [{ ...before, login: true }, before]) {
    flow = before;
    await act(async () => { await workspaceFlow.reload("w"); pullsArrived(answer()); });
    await press("PR 만들기");
    const { promise, resolve } = pending<WorkspaceFlow>();
    reading = promise;
    await press("PR 만들기");
    await vi.waitFor(() => button("CI 보기"));
    await press("CI 보기");
    await vi.waitFor(() => expect(title()).toBeUndefined());
    expect(document.querySelector("[data-found]")).toBeNull();
    flow = after;
    reading = undefined;
    await act(async () => resolve(after));
    const row = after.login ? "CI" : "PR";
    await focused(`[data-flow-row="${row}"]`);
    expect(get("[data-found]").dataset.flowRow).toBe(row);
    get("[data-found]").removeAttribute("data-found");
    expect(useUI.getState().flowTarget).toBeNull();
  }
});

it("gives the focus back to what opened the first, or to the row whose button is gone", async () => {
  await render(<><FlowCard workspace="w" /><Dialogs /></>);
  await press("검토");
  await vi.waitFor(() => expect(title()).toBe("변경 검토"));
  const review = button("검토");
  await click(get("[role=dialog] button[aria-label=닫기]"));
  await vi.waitFor(() => expect(document.activeElement).toBe(review));
  await press("검토");
  await vi.waitFor(() => expect(title()).toBe("변경 검토"));
  await act(async () => get("[role=radiogroup][aria-label=비교] [aria-checked=false]").click());
  await press("PR 만들기");
  await press("취소");
  await vi.waitFor(() => expect(document.activeElement).toBe(review));
  await press("PR 만들기");
  await press("PR 만들기");
  await vi.waitFor(() => button("CI 보기"));
  await press("닫기");
  await focused('[data-flow-row="PR"]');
});
