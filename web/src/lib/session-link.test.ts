import { describe, expect, it, vi } from "vitest";
import { listenForLinks, OPEN_SESSION_MESSAGE, routeOfMessage } from "./session-link";

const message = (over: object) => ({ type: OPEN_SESSION_MESSAGE, session: "", url: "/", ...over });

describe("messages from the service worker", () => {
  it("lead to the screen of their address", () => {
    expect(routeOfMessage(message({ session: "oc~a", url: "/?session=oc~a" }))).toEqual({ view: "session", session: "oc~a" });
    expect(routeOfMessage(message({ url: "/?view=providers&provider=oc" }))).toEqual({ view: "providers", provider: "oc" });
  });

  it("lead to their session where the address says nothing: a worker from before v0.15.0 sends none", () => {
    expect(routeOfMessage({ type: OPEN_SESSION_MESSAGE, session: " oc~a " })).toEqual({ view: "session", session: "oc~a" });
    expect(routeOfMessage(message({ session: "oc~a", url: "/?view=later" }))).toEqual({ view: "session", session: "oc~a" });
  });

  it("lead nowhere when they name nothing, as a test push, or are not about this", () => {
    for (const data of [message({}), message({ session: 5, url: 5 }), { type: OPEN_SESSION_MESSAGE }, { type: "other", session: "x", url: "/?session=x" }, OPEN_SESSION_MESSAGE, null]) {
      expect(routeOfMessage(data)).toBeNull();
    }
  });

  it("are heard while listening, and not after", () => {
    const container = new EventTarget();
    const open = vi.fn();
    const post = (data: unknown) => container.dispatchEvent(new MessageEvent("message", { data }));
    const stop = listenForLinks(container, open);
    post(message({ url: "/?session=oc~a" }));
    // A test push: the window is only brought forward.
    post(message({}));
    expect(open.mock.calls).toEqual([[{ view: "session", session: "oc~a" }]]);
    stop();
    post(message({ url: "/?session=oc~b" }));
    expect(open).toHaveBeenCalledTimes(1);
  });

  it("are not listened for where there is no service worker API (an insecure page)", () => {
    const open = vi.fn();
    expect(() => listenForLinks(undefined, open)()).not.toThrow();
    expect(() => listenForLinks(null, open)()).not.toThrow();
  });
});
