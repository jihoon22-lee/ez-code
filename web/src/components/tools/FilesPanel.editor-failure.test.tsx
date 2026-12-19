// @vitest-environment happy-dom
// The Files panel in a DOM: a file is opened, and the editor's code chunk
// cannot be fetched (what a browser reports after an update removed it). The
// panel shows why, in place of an empty editor.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// What reading the editor's module gives: the browser's error for a chunk an
// update removed, a lost connection, or the module itself.
const load = vi.hoisted(() => ({ mode: "ok" as "chunk" | "network" | "ok" }));

vi.mock("@codemirror/view", async (importOriginal) => {
  const real = await importOriginal<typeof import("@codemirror/view")>();
  return {
    ...real,
    get EditorView() {
      if (load.mode === "chunk") throw new TypeError("Failed to fetch dynamically imported module: http://127.0.0.1/assets/view-1a2b3c.js");
      if (load.mode === "network") throw new TypeError("Failed to fetch");
      return real.EditorView;
    },
  };
});

vi.mock("../../lib/api", async (importOriginal) => {
  const real = await importOriginal<typeof import("../../lib/api")>();
  return {
    ...real,
    api: vi.fn(async (url: string) => {
      if (url.includes("/tree?")) return { entries: [{ name: "main.go", path: "main.go", type: "file" }], nextCursor: "" };
      if (url.includes("/file?")) return { path: "main.go", content: "package main\n", size: 13, etag: "e1" };
      return {};
    }),
  };
});

const { FilesPanel } = await import("./FilesPanel");
const { useUI } = await import("../../store/ui-store");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

// The lazy CodeMirror import can take several event loop turns on a busy
// runner. Wait for the actual render while flushing React's pending updates.
async function waitForEditor(selector: string) {
  const deadline = performance.now() + 3000;
  while (!host.querySelector(selector) && performance.now() < deadline) {
    await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
  }
  expect(host.querySelector(selector)).not.toBeNull();
}

const buttonsOf = (el: Element) => [...el.querySelectorAll("button")].map((b) => b.textContent);

describe("FilesPanel editor load failure", () => {
  it("shows that the editor could not be loaded and asks for a reload when its chunk is gone", async () => {
    load.mode = "chunk";
    await act(async () => root.render(<FilesPanel workspaceId="w1" />));
    await act(async () => useUI.getState().jumpToFile("w1", "main.go"));
    await waitForEditor('[role="alert"]');
    const alert = host.querySelector('[role="alert"]');
    expect(alert).not.toBeNull();
    expect(alert!.textContent).toContain("편집기를 불러오지 못했습니다");
    expect(alert!.textContent).toContain("페이지를 새로고침하세요");
    expect(buttonsOf(alert!)).toEqual(["새로고침"]);
    expect(host.querySelector(".cm-editor")).toBeNull();
  });

  it("offers 다시 시도 after a lost connection, and the retry mounts the editor", async () => {
    load.mode = "network";
    await act(async () => root.render(<FilesPanel workspaceId="w2" />));
    await act(async () => useUI.getState().jumpToFile("w2", "main.go"));
    await waitForEditor('[role="alert"]');
    const alert = host.querySelector('[role="alert"]');
    expect(alert!.textContent).toContain("네트워크 상태를 확인한 뒤 다시 시도하세요");
    expect(buttonsOf(alert!)).toEqual(["다시 시도", "새로고침"]);

    load.mode = "ok";
    const retry = [...alert!.querySelectorAll("button")].find((b) => b.textContent === "다시 시도")!;
    await act(async () => retry.click());
    await waitForEditor(".cm-editor");
    expect(host.querySelector('[role="alert"]')).toBeNull();
    expect(host.querySelector(".cm-editor")?.textContent).toContain("package main");
  });
});
