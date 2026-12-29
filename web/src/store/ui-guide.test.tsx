// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, session, type Call } from "../../tests/component-fixture";
import { streamBus, useAppStore } from "./app-store";
import { useToasts } from "./toast-store";
import { useUIGuide } from "./ui-guide";

let global = true;
let sessions: Record<string, boolean> = {};
let answer: (req: Call) => unknown;
const { render, click, button, writes } = componentFixture((req) => {
  const override = answer(req);
  if (override !== undefined) return override;
  if (req.method === "PUT") {
    if (req.body.sessionKey) sessions[String(req.body.sessionKey)] = Boolean(req.body.enabled);
    else global = Boolean(req.body.enabled);
  }
  return { enabled: global, sessions };
});
let seq = 0;
beforeEach(() => {
  answer = () => undefined;
  sessions = {};
  global = true;
  useAppStore.setState({ features: ["a2ui-rich-v2"], generation: "guide-" + ++seq });
});

function Probe({ owner, label }: { owner?: string; label: string }) {
  const guide = useUIGuide(owner);
  return <button aria-label={label} aria-pressed={guide.ready ? guide.enabled : undefined} disabled={guide.busy}
    onClick={() => guide.failed ? guide.retry() : void guide.set(!guide.enabled)}>{guide.failed ? "retry" : "change"}</button>;
}
const show = () => render(<><Probe label="global" /><Probe label="session" owner={session.key} /><Probe label="mirror" owner={session.key} /></>);
const pressed = (label: string) => button(label).getAttribute("aria-pressed");
const last = () => useToasts.getState().items.at(-1)?.kind;

it("waits for the Daemon and updates both views only after a successful write", async () => {
  await show();
  expect(pressed("session")).toBe("true");
  const wait = pending<unknown>();
  answer = (req) => req.method === "PUT" ? wait.promise : undefined;
  await click("session");
  expect(pressed("session")).toBe("true");
  expect(writes()[0].headers.get("X-Ez-Session-Store")).toBe("v1:");
  await act(async () => {
    sessions[session.key] = false;
    wait.resolve({ enabled: global, sessions });
  });
  expect(pressed("global")).toBe("true");
  expect(pressed("session")).toBe("false");
  expect(pressed("mirror")).toBe("false");
  expect(last()).toBe("success");
  expect(useToasts.getState().items.at(-1)?.title).toBe("이 세션의 리치 UI 가이드를 껐습니다");
});

it.each(["global", "session"])("keeps both views synchronized after a refused %s change", async (label) => {
  await show();
  answer = (req) => req.method === "PUT" ? new Response("not saved", { status: 503 }) : undefined;
  await click(label);
  expect(last()).toBe("error");
  for (const view of ["global", "session", "mirror"]) expect(pressed(view)).toBe("true");
  answer = () => undefined;
  await click("global");
  expect(pressed("mirror")).toBe("false");
  expect(last()).toBe("success");
});

it("rechecks an unknown outcome without repeating the write and offers a read retry", async () => {
  await show();
  answer = (req) => {
    if (req.method === "PUT") {
      global = false;
      throw new Error("lost");
    }
    return new Response("network unavailable", { status: 503 });
  };
  await click("global");
  expect(last()).toBe("error");
  expect(button("mirror").textContent).toBe("retry");
  answer = () => undefined;
  await click("mirror");
  expect(pressed("session")).toBe("false");
  expect(writes()).toHaveLength(1);
});

it("reloads after another browser changes the guide", async () => {
  await show();
  vi.useFakeTimers();
  global = false;
  const { connectEventStream, disconnectEventStream } = await import("./app-store");
  const all = new Map<string, (event: MessageEvent) => void>();
  class FakeEvents {
    addEventListener(key: string, fn: (event: MessageEvent) => void) { all.set(key, fn); }
    close() {}
  }
  vi.stubGlobal("EventSource", FakeEvents);
  try {
    connectEventStream([]);
    expect(typeof streamBus.onGuideChange).toBe("function");
    await act(async () => {
      all.get("ui-guide")?.(new MessageEvent("ui-guide", { data: "{}" }));
      await vi.advanceTimersByTimeAsync(200);
    });
    expect(pressed("global")).toBe("false");
  } finally {
    disconnectEventStream();
  }
});
