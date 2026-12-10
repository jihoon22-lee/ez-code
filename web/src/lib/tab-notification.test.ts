import { describe, expect, it, vi } from "vitest";
import { showTabNotification, type TabNotificationEnv } from "./tab-notification";

const OPTIONS: NotificationOptions = { body: "본문", tag: "ez-att-1" };

function setup(opts: { throws?: boolean; registration?: "none" | "ok" | "rejects" | "getThrows" } = {}) {
  const constructed: [string, NotificationOptions | undefined][] = [];
  const show = vi.fn(async (_t: string, _o?: NotificationOptions) => {
    if (opts.registration === "rejects") throw new Error("denied");
  });
  const getRegistration = vi.fn(async () => (opts.registration === "none" || !opts.registration ? undefined : { showNotification: show }));
  class Fake {
    constructor(title: string, options?: NotificationOptions) {
      if (opts.throws) throw new TypeError("Illegal constructor");
      constructed.push([title, options]);
    }
  }
  const env: TabNotificationEnv = {
    Notification: Fake,
    serviceWorker: opts.registration === "getThrows" ? { getRegistration: () => { throw new Error("boom"); } } : { getRegistration },
  };
  return { env, constructed, show, getRegistration };
}

// vitest runs in Node: an unhandled rejection surfaces on its process.
const proc = (globalThis as unknown as { process: { on(e: string, f: () => void): void; off(e: string, f: () => void): void } }).process;

const flush = () => new Promise((r) => setTimeout(r, 0));

describe("showTabNotification", () => {
  it("uses the constructor once and leaves the service worker alone", async () => {
    const s = setup({ registration: "ok" });
    showTabNotification("제목", OPTIONS, s.env);
    await flush();
    expect(s.constructed).toEqual([["제목", OPTIONS]]);
    expect(s.getRegistration).not.toHaveBeenCalled();
    expect(s.show).not.toHaveBeenCalled();
  });

  it("falls back to the registration when the constructor throws", async () => {
    const s = setup({ throws: true, registration: "ok" });
    expect(() => showTabNotification("제목", OPTIONS, s.env)).not.toThrow();
    await flush();
    expect(s.constructed).toEqual([]);
    expect(s.show).toHaveBeenCalledTimes(1);
    expect(s.show).toHaveBeenCalledWith("제목", OPTIONS);
  });

  it("does nothing, and does not throw, when it throws and there is no registration", async () => {
    const s = setup({ throws: true, registration: "none" });
    expect(() => showTabNotification("제목", OPTIONS, s.env)).not.toThrow();
    await flush();
    expect(s.show).not.toHaveBeenCalled();
  });

  it("does not throw when getRegistration itself throws, or there is no service worker", async () => {
    const s = setup({ throws: true, registration: "getThrows" });
    expect(() => showTabNotification("제목", OPTIONS, s.env)).not.toThrow();
    expect(() => showTabNotification("제목", OPTIONS, { ...s.env, serviceWorker: undefined })).not.toThrow();
  });

  it("leaves no unhandled rejection when showNotification rejects", async () => {
    const unhandled = vi.fn();
    proc.on("unhandledRejection", unhandled);
    try {
      const s = setup({ throws: true, registration: "rejects" });
      showTabNotification("제목", OPTIONS, s.env);
      await flush();
      await flush();
      expect(s.show).toHaveBeenCalledTimes(1);
      expect(unhandled).not.toHaveBeenCalled();
    } finally {
      proc.off("unhandledRejection", unhandled);
    }
  });

  it("does nothing without the Notification API", async () => {
    const s = setup({ registration: "ok" });
    showTabNotification("제목", OPTIONS, { ...s.env, Notification: undefined });
    await flush();
    expect(s.getRegistration).not.toHaveBeenCalled();
    expect(s.show).not.toHaveBeenCalled();
  });
});
