// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { CommandPalette } from "./CommandPalette";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import type { Project, Provider, Session } from "../../lib/types";

let container: HTMLDivElement;
let root: Root;

const projects: Project[] = [
  { id: "p1", name: "Alpha", repository: "/repo/a", directory: "/repo/a", order: 0, favorite: false, workspaces: [{ id: "w1", host: "local", directory: "/repo/a", branch: "main" }] },
  { id: "p2", name: "Beta", repository: "/repo/b", directory: "/repo/b", order: 1, favorite: false, workspaces: [{ id: "w2", host: "local", directory: "/repo/b", branch: "main" }] },
];
const providers: Provider[] = [
  { id: "oc", name: "OpenCode", protocol: "v2", lifecycle: "running", epoch: "e1", models: [], agents: [] } as unknown as Provider,
  { id: "cl", name: "Claude", protocol: "claude", lifecycle: "running", epoch: "e2", models: [], agents: [] } as unknown as Provider,
];
const sessions: Session[] = [
  {
    key: "oc~s1",
    native: "s1",
    project: "p1",
    workspace: "w1",
    provider: "oc",
    title: "Long Session",
    status: "idle",
    agent: "",
    updated: Date.now(),
    attention: { known: true, permissions: 0, questions: 0 },
  },
];

function setValue(el: HTMLInputElement | HTMLSelectElement, value: string) {
  const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
  Object.getOwnPropertyDescriptor(proto, "value")?.set?.call(el, value);
  el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }));
}

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  vi.useFakeTimers();
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
  useAppStore.setState({ projects, providers, sessions, listed: sessions, sessionsByKey: { "oc~s1": sessions[0] } });
  useUI.setState({ ...useUI.getInitialState(), commandPaletteOpen: true });
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("CommandPalette search-v2 filters & message jump", () => {
  it("passes search filters, displays chunked coverage, and jumps to messageId on click", async () => {
    const urls: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      urls.push(url);
      if (url.startsWith("/api/search?")) {
        return new Response(
          JSON.stringify({
            items: [],
            messages: [
              {
                session: "oc~s1",
                project: "p1",
                provider: "oc",
                messageId: "msg_deep_42",
                title: "Long Session",
                snippet: "…found deep_needle_marker in chunk 2…",
                updated: Date.now(),
              },
            ],
            messageCoverage: { complete: 1, sessions: 1, characters: 4000, maxBytes: 131072, chunked: true },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({ matches: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    });

    await act(async () => {
      root.render(<CommandPalette />);
    });

    const inputEl = document.querySelector("input[cmdk-input]") as HTMLInputElement;
    await act(async () => {
      setValue(inputEl, "deep_needle");
      await vi.advanceTimersByTimeAsync(220);
    });

    expect(document.body.textContent).toContain("메시지당 최대 128KB 본문");

    const projectSelect = document.querySelector('select[aria-label="프로젝트 필터"]') as HTMLSelectElement;
    const providerSelect = document.querySelector('select[aria-label="Provider 필터"]') as HTMLSelectElement;
    const periodSelect = document.querySelector('select[aria-label="기간 필터"]') as HTMLSelectElement;
    await act(async () => {
      setValue(projectSelect, "p1");
      setValue(providerSelect, "oc");
      setValue(periodSelect, "7d");
      await vi.advanceTimersByTimeAsync(220);
    });

    const lastSearch = urls.filter((u) => u.startsWith("/api/search?")).at(-1) ?? "";
    expect(lastSearch).toContain("project=p1");
    expect(lastSearch).toContain("provider=oc");
    expect(lastSearch).toContain("from=");

    const hitRow = Array.from(document.querySelectorAll("[cmdk-item]")).find((el) =>
      el.textContent?.includes("deep_needle_marker"),
    ) as HTMLElement;
    expect(hitRow).toBeTruthy();
    await act(async () => {
      hitRow.click();
    });

    expect(useUI.getState().messageTarget).toMatchObject({
      sessionKey: "oc~s1",
      messageId: "msg_deep_42",
      query: "deep_needle",
    });
  });
});
