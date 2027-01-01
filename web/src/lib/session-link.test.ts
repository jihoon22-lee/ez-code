import { describe, expect, it, vi } from "vitest";
import { listenForSessionMessages, OPEN_SESSION_MESSAGE, sessionOfMessage } from "./session-link";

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
