// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const pending = vi.hoisted(() => new Map<string, { resolve: (v: unknown) => void; reject: (e: Error) => void }>());
vi.mock("../../lib/api", async (orig) => ({
  ...(await orig<typeof import("../../lib/api")>()),
  api: (path: string) => {
    if (!path.includes("/search?")) return Promise.resolve({ entries: [] });
    const url = new URL(path, "http://localhost");
    const key = [url.pathname.split("/")[3], url.searchParams.get("mode"), url.searchParams.get("q")].join("/");
    return new Promise((resolve, reject) => pending.set(key, { resolve, reject }));
  },
}));

const { FilesPanel } = await import("./FilesPanel");
const { ApiError } = await import("../../lib/api");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement;
let root: Root;
beforeEach(async () => {
  vi.useFakeTimers();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(<FilesPanel workspaceId="first" />));
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  pending.clear();
  vi.useRealTimers();
});
async function search(value: string) {
  const el = host.querySelector<HTMLInputElement>("input[placeholder*='검색']")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => vi.advanceTimersByTimeAsync(220).then(() => {}));
}

it("distinguishes an incomplete page, no results, and a failed search", async () => {
  await search("일부");
  expect(host.textContent).toContain("검색 중");
  await act(async () => pending.get("first/name/일부")!.resolve({ truncated: true, matches: [{ path: "some.md" }] }));
  expect(host.querySelector('[role="status"]')?.textContent).toContain("일부만 표시");
  await search("실패");
  expect(host.querySelector('[role="status"]')).toBeNull();
  await act(async () => pending.get("first/name/실패")!.reject(new ApiError(503, "읽기 실패")));
  expect(host.querySelector('[role="alert"]')?.textContent).toContain("읽기 실패");
  expect(host.textContent).not.toContain("결과가 없습니다");
  await search("없음");
  await act(async () => pending.get("first/name/없음")!.resolve({ matches: [] }));
  expect(host.querySelector('[role="alert"]')).toBeNull();
  expect(host.textContent).toContain("검색 결과가 없습니다");
});

it("discards a late response after a mode or workspace change, even if fetch ignored abort", async () => {
  await search("같은말");
  const content = [...host.querySelectorAll("button")].find((el) => el.textContent === "내용")!;
  await act(async () => content.click());
  await act(async () => vi.advanceTimersByTimeAsync(220).then(() => {}));
  await act(async () => root.render(<FilesPanel workspaceId="second" />));
  await act(async () => vi.advanceTimersByTimeAsync(220).then(() => {}));
  await act(async () => pending.get("second/text/같은말")!.resolve({ matches: [] }));
  await act(async () => pending.get("first/name/같은말")!.reject(new Error("stale")));
  await act(async () => pending.get("first/text/같은말")!.resolve({ truncated: true, matches: [{ path: "old.go" }] }));
  expect(host.querySelector('[role="alert"]')).toBeNull();
  expect(host.querySelector('[role="status"]')).toBeNull();
  expect(host.textContent).toContain("검색 결과가 없습니다");
  await search("");
  expect(host.textContent).not.toContain("검색 중");
});
