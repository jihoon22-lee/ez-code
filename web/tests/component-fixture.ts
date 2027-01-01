// Minimal DOM and network boundary for mounted Vitest scenarios. The stores,
// request conversion and React components all run as in the application.
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, vi } from "vitest";
import type { Project, Provider, Session } from "../src/lib/types";
import { useAppStore } from "../src/store/app-store";
import { useProgressStore } from "../src/store/progress";
import { selectSessionStores } from "../src/store/session-storage";
import { sessionRemoved } from "../src/store/session-lifecycle";
import { useToasts } from "../src/store/toast-store";
import { useUI } from "../src/store/ui-store";
import { flushDrafts } from "../src/store/ui/drafts";
import { baseProvider } from "../src/lib/wire-fixtures";
import { sessionState } from "./session-state";

export const project: Project = {
  id: "p", name: "팀 노트", directory: "/fixture", configTrusted: true, order: 0, favorite: false,
  workspaces: [{ id: "w", host: "h", directory: "/fixture", branch: "main" }],
};
export const provider: Provider = {
  ...baseProvider, id: "fixture", protocol: "v2", name: "Local", version: "2.6.3", epoch: "ep",
  capabilities: { ...baseProvider.capabilities, automations: true, sessionAssets: true, audioGeneration: true },
  models: ["mock/one", "mock/two"], agents: ["build", "plan"], lifecycle: "running", health: { process: true, api: true, stream: false },
  variants: { "mock/one": ["low", "high"] },
};
export const session: Session = {
  key: "fixture~ses_1", native: "ses_1", title: "일정 점검", project: "p", workspace: "w", provider: "fixture",
  model: "mock/one", agent: "build", updated: 100, status: "idle", attention: { known: true, permissions: 0, questions: 0 },
};
export interface Call {
  url: string;
  method: string;
  body: Record<string, unknown>;
  headers: Headers;
  signal: AbortSignal | null | undefined;
}
export function pending<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

export function componentFixture(handle: (req: Call) => unknown = () => undefined) {
  let root: Root;
  let host: HTMLElement;
  const app = useAppStore.getState();
  const ui = useUI.getState();
  const calls: Call[] = [];
  beforeEach(() => {
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    calls.length = 0;
    useToasts.setState({ items: [] });
    selectSessionStores([provider]);
    useAppStore.setState({
      generation: "gen", projects: [project], providers: [provider], ...sessionState([session]), features: [], attention: [],
    });
    useProgressStore.setState({ summaries: {}, places: {} });
    vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
      const req = {
        url, method: init.method ?? "GET", signal: init.signal,
        headers: new Headers(init.headers), body: JSON.parse(String(init.body ?? "{}")),
      };
      calls.push(req);
      const answer = await handle(req);
      if (answer instanceof Response) return answer;
      if (answer !== undefined) return Response.json(answer);
      if (url.endsWith("/queue") || url.endsWith("/native-choices")) return Response.json({});
      return new Response("unhandled fixture request", { status: 404 });
    });
  });
  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    sessionRemoved(session.key);
    selectSessionStores([provider]);
    flushDrafts();
    localStorage.clear();
    sessionStorage.clear();
    useAppStore.setState(app, true);
    useUI.setState(ui, true);
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  function get<T extends HTMLElement = HTMLElement>(selector: string) {
    const node = document.querySelector<T>(selector);
    expect(node, selector).toBeTruthy();
    return node!;
  }
  function button(label: string, parent: ParentNode = document) {
    const node = Array.from(parent.querySelectorAll("button")).find((b) =>
      (b.getAttribute("aria-label") || b.title || b.textContent?.trim()) === label);
    expect(node, label).toBeTruthy();
    return node!;
  }
  return {
    get, button, calls,
    writes: () => calls.filter(({ method }) => method !== "GET"),
    render: async (element: ReactNode) => act(async () => root.render(element)),
    click: async (target: HTMLElement | string) => act(async () => {
      (typeof target === "string" ? button(target) : target).click();
    }),
  };
}

export async function input(field: HTMLInputElement | HTMLTextAreaElement, value: string) {
  await act(async () => {
    // Set the native value so React observes a user edit, including the cursor.
    const proto = field instanceof HTMLInputElement ? HTMLInputElement.prototype : HTMLTextAreaElement.prototype;
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(field, value);
    if (field.selectionStart !== null) field.setSelectionRange(value.length, value.length);
    field.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

/** Opens the menu of a button and tells its entries. */
export async function openMenu(trigger: HTMLElement): Promise<HTMLElement[]> {
  await act(async () => {
    trigger.focus();
    trigger.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, cancelable: true, button: 0 }));
  });
  return Array.from(document.querySelectorAll<HTMLElement>("[role^=menuitem]"));
}

/** Closes the menu that is open, and waits until the focus has come to rest. */
export async function closeMenu() {
  await key(document.querySelector("[role=menu]")!, "Escape");
  await act(async () => { await new Promise((done) => setTimeout(done, 30)); });
}

/** Chooses the entry whose name begins with `label`, and waits until the focus has come to rest. */
export async function choose(trigger: HTMLElement, label: string) {
  const entry = (await openMenu(trigger)).find((el) => el.textContent?.startsWith(label));
  expect(entry, label).toBeTruthy();
  await act(async () => { entry!.click(); });
  // The menu gives the focus back to its button, and what was chosen may move it on.
  await act(async () => { await new Promise((done) => setTimeout(done, 30)); });
}

export async function key(field: EventTarget, key: string, init?: KeyboardEventInit) {
  const event = new KeyboardEvent("keydown", { bubbles: true, cancelable: true, key, ...init });
  await act(async () => { field.dispatchEvent(event); });
  return event;
}
