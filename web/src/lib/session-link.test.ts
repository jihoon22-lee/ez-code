import { afterEach, describe, expect, it, vi } from "vitest";
import { sessionState } from "../../tests/session-state";
import { useAppStore } from "../store/app-store";
import { useUI } from "../store/ui-store";
import {
  captureSessionLink,
  claimSessionLink,
  listenForSessionMessages,
  OPEN_SESSION_MESSAGE,
  sessionOfMessage,
  takeSessionParam,
} from "./session-link";
import type { Session } from "./types";

function address(href: string) {
  const history = { state: { idx: 3 } as unknown, replaceState: vi.fn() };
  return { location: { href }, history };
}

afterEach(() => {
  claimSessionLink();
});

describe("?session= from a notification", () => {
  it("is taken off the address, keeping the other parameters and the hash", () => {
    const { location, history } = address("https://ez.example.ts.net/?x=1&session=provider-v2~ses_abc&y=2#top");
    expect(takeSessionParam(location, history)).toBe("provider-v2~ses_abc");
    expect(history.replaceState).toHaveBeenCalledWith({ idx: 3 }, "", "/?x=1&y=2#top");
  });

  it("reads the key the Daemon URL-encoded", () => {
    const key = "provider v2~ses/1?&";
    const { location, history } = address(`http://localhost:5173/?session=${encodeURIComponent(key)}`);
    expect(takeSessionParam(location, history)).toBe(key);
    expect(history.replaceState).toHaveBeenCalledWith({ idx: 3 }, "", "/");
  });

  it("is dropped when empty, and the address is left alone without one", () => {
    const empty = address("https://ez.example.ts.net/?session=");
    expect(takeSessionParam(empty.location, empty.history)).toBe("");
    expect(empty.history.replaceState).toHaveBeenCalledWith({ idx: 3 }, "", "/");
    const none = address("https://ez.example.ts.net/?x=1");
    expect(takeSessionParam(none.location, none.history)).toBe("");
    expect(none.history.replaceState).not.toHaveBeenCalled();
  });

  it("is captured at start and claimed once", () => {
    const { location, history } = address("https://ez.example.ts.net/?session=provider-v2~ses_abc");
    captureSessionLink(location, history);
    // StrictMode and a second sign-in run the effect again: it opens nothing the second time.
    expect(claimSessionLink()).toBe("provider-v2~ses_abc");
    expect(claimSessionLink()).toBe("");
  });

  it("opens in the app once the sessions are known: a sub-agent in its root's tab", () => {
    const session = (key: string, parentNative?: string) =>
      ({ key, native: key.split("~")[1], provider: "provider-v2", parentNative, project: "p", workspace: "w", title: key, status: "idle", updated: 1 }) as Session;
    const root = session("provider-v2~ses_root");
    const child = session("provider-v2~ses_child", "ses_root");
    useAppStore.setState(sessionState([root, child]));
    useUI.setState({ mainView: "overview" });
    const { location, history } = address(`https://ez.example.ts.net/?session=${encodeURIComponent(child.key)}`);
    captureSessionLink(location, history);
    // What AppShell does with the first snapshot in.
    const linked = claimSessionLink();
    if (linked) useUI.getState().openSession(linked);
    const ui = useUI.getState();
    expect(ui.mainView).toBe("session");
    expect(ui.layout.left.tabs).toContain(root.key);
    expect(ui.layout.views[root.key]).toBe(child.key);
  });
});

describe("messages from the service worker", () => {
  it("name the session of an ez-open-session message only", () => {
    expect(sessionOfMessage({ type: OPEN_SESSION_MESSAGE, session: "provider-v2~ses_abc" })).toBe("provider-v2~ses_abc");
    expect(sessionOfMessage({ type: OPEN_SESSION_MESSAGE, session: "" })).toBe("");
    expect(sessionOfMessage({ type: OPEN_SESSION_MESSAGE })).toBe("");
    expect(sessionOfMessage({ type: OPEN_SESSION_MESSAGE, session: 5 })).toBe("");
    expect(sessionOfMessage({ type: "other", session: "x" })).toBe("");
    expect(sessionOfMessage("ez-open-session")).toBe("");
    expect(sessionOfMessage(null)).toBe("");
  });

  it("open their session while listening, and nothing after", () => {
    const container = new EventTarget();
    const open = vi.fn();
    const stop = listenForSessionMessages(container, open);
    container.dispatchEvent(new MessageEvent("message", { data: { type: OPEN_SESSION_MESSAGE, session: "provider-v2~ses_abc" } }));
    // A test push has no session: the window is only brought forward.
    container.dispatchEvent(new MessageEvent("message", { data: { type: OPEN_SESSION_MESSAGE, session: "" } }));
    container.dispatchEvent(new MessageEvent("message", { data: { type: "something-else", session: "x" } }));
    expect(open.mock.calls).toEqual([["provider-v2~ses_abc"]]);
    stop();
    container.dispatchEvent(new MessageEvent("message", { data: { type: OPEN_SESSION_MESSAGE, session: "provider-v2~ses_def" } }));
    expect(open).toHaveBeenCalledTimes(1);
  });

  it("are not listened for where there is no service worker API (an insecure page)", () => {
    const open = vi.fn();
    expect(() => listenForSessionMessages(undefined, open)()).not.toThrow();
    expect(() => listenForSessionMessages(null, open)()).not.toThrow();
  });
});
