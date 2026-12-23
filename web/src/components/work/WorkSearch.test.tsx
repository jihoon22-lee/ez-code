// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, key } from "../../../tests/component-fixture";
import type { WorkHit } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { reloadWork } from "../../store/work";
import { WorkSearch } from "./WorkSearch";
import { WorkView } from "./WorkView";

let answer: (query: string, signal: AbortSignal | null | undefined) => unknown;
const { calls, get, render, click } = componentFixture(({ url, signal }) => {
  if (url.startsWith("/api/work/search")) return answer(new URL(url, "http://x").searchParams.get("q") ?? "", signal);
  if (url.startsWith("/api/work")) return { projects: [] };
});
const hit = (id: string, over: Partial<WorkHit> = {}): WorkHit => ({ project: "p", kind: "task", id, number: 3, title: `로그인 ${id}`, status: "todo", ...over });
const searches = () => calls.filter((c) => c.url.includes("/search"));
const wait = (ms: number) => act(async () => vi.advanceTimersByTimeAsync(ms));
const text = () => document.body.textContent ?? "";

beforeEach(async () => {
  useAppStore.setState({ authState: "authenticated" });
  await act(async () => reloadWork());
  vi.useFakeTimers();
});

it("asks once the typing pauses and drops the answer to words that were changed since", async () => {
  const late: { resolve?: (r: unknown) => void } = {};
  answer = (query) => (query === "로그" ? new Promise((resolve) => (late.resolve = resolve)) : { hits: [hit("b", { excerpt: "만료된 로그인" })] });
  await render(<WorkSearch query="로" project="" />);
  await wait(200);
  await render(<WorkSearch query="로그" project="" />);
  await wait(250);
  expect(searches().map((c) => decodeURIComponent(c.url))).toEqual(["/api/work/search?q=로그"]);
  await render(<WorkSearch query="로그인" project="" />);
  await wait(250);
  expect(Array.from(document.querySelectorAll("mark"), (m) => m.textContent)).toEqual(["로그인", "로그인"]);
  await act(async () => late.resolve?.({ hits: [hit("a")] }));
  expect(document.querySelector('[data-work-hit="a"]')).toBeNull();
});

it("says why it failed, tries again, and says when nothing is found", async () => {
  answer = () => new Response("검색어는 200자까지 쓸 수 있습니다.", { status: 400 });
  await render(<WorkSearch query="로그인" project="p" />);
  await wait(250);
  expect(text()).toContain("검색어는 200자까지 쓸 수 있습니다.");
  answer = () => ({ hits: [] });
  await click("다시 시도");
  await wait(250);
  expect(text()).toContain("찾은 작업과 메모가 없습니다");
});

it("goes from the search box into the results and back with the arrow keys, and opens beside", async () => {
  answer = () => ({ hits: [hit("a"), hit("n", { kind: "note", number: undefined, status: undefined })] });
  await render(<WorkView />);
  const box = get<HTMLInputElement>("[data-work-search]");
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(box, "로그인");
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await wait(250);
  box.focus();
  await key(box, "ArrowDown");
  expect(document.activeElement).toBe(get('[data-work-hit="a"]'));
  await key(document.activeElement!, "ArrowDown");
  expect(document.activeElement).toBe(get('[data-work-hit="n"]'));
  await click(get('[data-work-hit="n"]'));
  expect(useUI.getState().workItem).toEqual({ kind: "note", project: "p", id: "n" });
  expect(get('[data-work-hit="n"]').getAttribute("aria-current")).toBe("true");
  get('[data-work-hit="a"]').focus();
  await key(document.activeElement!, "ArrowUp");
  expect(document.activeElement).toBe(box);
});
