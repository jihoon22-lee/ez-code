// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { SnippetManagerModal } from "./SnippetManagerModal";
import { reloadSnippets } from "../../store/snippets";
import { useUI } from "../../store/ui-store";
import type { PromptSnippet } from "../../lib/snippets";

let container: HTMLDivElement;
let root: Root;

function setInput(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
  const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value")?.set;
  setter?.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
  useUI.setState({ snippetsOpen: true });
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.restoreAllMocks();
});

describe("SnippetManagerModal", () => {
  it("lists, creates, edits, and deletes prompt snippets", async () => {
    let store: PromptSnippet[] = [
      { id: "snp_1", shortcut: "review", title: "리뷰 체크", body: "회귀와 테스트 점검", revision: 1, updated: 100 },
    ];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/snippets") && method === "GET") {
        return new Response(JSON.stringify(store), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      if (url.endsWith("/api/snippets") && method === "POST") {
        const body = JSON.parse(String(init?.body ?? "{}")) as { shortcut: string; title: string; body: string };
        const created: PromptSnippet = { id: "snp_2", ...body, revision: 1, updated: 200 };
        store = [...store, created];
        return new Response(JSON.stringify(created), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      if (url.includes("/api/snippets/snp_1") && method === "PUT") {
        const body = JSON.parse(String(init?.body ?? "{}")) as { shortcut: string; title: string; body: string; revision: number };
        const updated: PromptSnippet = { id: "snp_1", shortcut: body.shortcut, title: body.title, body: body.body, revision: body.revision + 1, updated: 300 };
        store = store.map((s) => (s.id === "snp_1" ? updated : s));
        return new Response(JSON.stringify(updated), { status: 200, headers: { "Content-Type": "application/json" } });
      }
      if (url.includes("/api/snippets/snp_1") && method === "DELETE") {
        store = store.filter((s) => s.id !== "snp_1");
        return new Response(null, { status: 204 });
      }
      return new Response("not found", { status: 404 });
    });

    await act(async () => {
      root.render(<SnippetManagerModal />);
    });
    await act(async () => {
      await reloadSnippets();
    });
    expect(document.body.textContent).toContain("/review");
    expect(document.body.textContent).toContain("리뷰 체크");

    // Create a new snippet
    const shortcutEl = document.getElementById("snippet-shortcut") as HTMLInputElement;
    const titleEl = document.getElementById("snippet-title") as HTMLInputElement;
    const bodyEl = document.getElementById("snippet-body") as HTMLTextAreaElement;
    await act(async () => {
      setInput(shortcutEl, "/plan");
      setInput(titleEl, "실행 계획");
      setInput(bodyEl, "단계별로 계획을 작성해 주세요.");
    });
    const submitBtn = Array.from(document.querySelectorAll("button")).find((b) => b.textContent?.includes("스니펫 저장"))!;
    await act(async () => {
      submitBtn.click();
    });
    expect(store.some((s) => s.shortcut === "plan")).toBe(true);

    // Edit existing snippet
    const editBtn = document.querySelector('button[aria-label="review 편집"]') as HTMLButtonElement;
    await act(async () => {
      editBtn.click();
    });
    await act(async () => {
      setInput(titleEl, "리뷰 체크 수정");
    });
    const updateBtn = Array.from(document.querySelectorAll("button")).find((b) => b.textContent?.includes("수정 저장"))!;
    await act(async () => {
      updateBtn.click();
    });
    expect(store.find((s) => s.id === "snp_1")?.title).toBe("리뷰 체크 수정");

    // Delete snippet
    const deleteBtn = document.querySelector('button[aria-label="review 삭제"]') as HTMLButtonElement;
    await act(async () => {
      deleteBtn.click();
    });
    expect(store.some((s) => s.id === "snp_1")).toBe(false);
  });
});
