// @vitest-environment happy-dom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { AskedCard, CardSights } from "../lib/card-sights";
import type { ProgressSummary, Session } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { useProgressStore } from "../store/progress";
import { useUI } from "../store/ui-store";
import { RequestJump } from "./RequestJump";

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const openSession = useUI.getState().openSession;
const session = { key: "oc~parent", provider: "oc" };
const permission: AskedCard = { id: "attention:p", kind: "permission", message: "m" };
const question: AskedCard = { id: "attention:q", kind: "question" };

let el: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
let sight: boolean | undefined;
let listeners: Set<() => void>;
const sights = {
  subscribe: (listener: () => void) => { listeners.add(listener); return () => listeners.delete(listener); },
  inSight: () => sight,
} as unknown as CardSights;
const go = vi.fn();
const opened = vi.fn();

const render = (cards: AskedCard[]) => act(() => root.render(<RequestJump session={session} cards={cards} sights={sights} go={go} />));
const see = (next: boolean | undefined) => act(() => { sight = next; listeners.forEach((listener) => listener()); });
const pass = (ms: number) => act(() => { vi.advanceTimersByTime(ms); });
const text = () => el.textContent;

beforeEach(() => {
  vi.useFakeTimers();
  el = document.body.appendChild(document.createElement("div"));
  root = createRoot(el);
  sight = undefined;
  listeners = new Set();
  useUI.setState({ openSession: opened });
});
afterEach(() => {
  act(() => root.unmount());
  el.remove();
  vi.useRealTimers();
  vi.clearAllMocks();
  useUI.setState({ openSession });
  useAppStore.setState({ sessionsByKey: {} });
  useProgressStore.setState({ summaries: {} });
});

it("leads to the card that waits longest, while none is in sight", () => {
  render([permission, question]);
  pass(1000);
  expect(text()).toBe(""); // nobody has told yet
  see(false);
  expect(text()).toBe("");
  pass(200);
  expect(text()).toBe("승인 요청으로 이동2");
  act(() => el.querySelector("button")!.click());
  expect(go).toHaveBeenCalledExactlyOnceWith(permission);

  see(true);
  expect(text()).toBe("");
  // Out of sight for a moment only, as when the card is drawn at its message.
  see(false);
  pass(100);
  see(true);
  pass(1000);
  expect(text()).toBe("");

  see(false);
  pass(200);
  render([question]);
  expect(text()).toBe("질문으로 이동");
  render([{ ...question, kind: "form" }]);
  expect(text()).toBe("입력 양식으로 이동");
  render([]);
  expect(text()).toBe("");
});

it("opens the conversation of an agent that asks", () => {
  const ask = (ask: ProgressSummary["ask"], asks?: number) =>
    act(() => useProgressStore.setState({ summaries: { [session.key]: { state: "reply", since: 1, ask, asks } as ProgressSummary } }));
  render([]);
  ask({ kind: "permission", agent: "child" });
  pass(200);
  expect(text()).toBe(""); // a conversation nobody knows cannot be opened
  act(() => useAppStore.setState({ sessionsByKey: { "oc~child": { key: "oc~child" } as Session } }));
  pass(200);
  expect(text()).toBe("승인 요청으로 이동");
  act(() => el.querySelector("button")!.click());
  expect(opened).toHaveBeenCalledExactlyOnceWith("oc~child");
  ask({ kind: "question", agent: "child" }, 3);
  expect(text()).toBe("질문으로 이동3");

  // What the session asks itself comes first, and the line above the input tells of the other.
  see(true);
  render([permission]);
  pass(200);
  expect(text()).toBe("");
  render([]);
  // The content that goes to another project is confirmed elsewhere.
  ask({ kind: "transfer", agent: "child" });
  pass(200);
  expect(text()).toBe("");
  ask({ kind: "permission" });
  pass(200);
  expect(text()).toBe("");
});
