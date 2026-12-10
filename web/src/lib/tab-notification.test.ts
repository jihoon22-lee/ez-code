import { describe, expect, it, vi } from "vitest";
import { showTabNotification, type TabNotificationEnv } from "./tab-notification";

const OPTIONS: NotificationOptions = { body: "본문", tag: "ez-att-1" };

function setup(opts: { throws?: boolean; registration?: "none" | "ok" | "rejects" | "getThrows" | "getRejects" } = {}) {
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
    serviceWorker:
      opts.registration === "getThrows"
        ? { getRegistration: () => { throw new Error("boom"); } }
        : opts.registration === "getRejects"
          ? { getRegistration: () => Promise.reject(new Error("SecurityError")) }
          : { getRegistration },
  };
  return { env, constructed, show, getRegistration };
}

// vitest runs in Node: an unhandled rejection surfaces on its process.
const proc = (globalThis as unknown as { process: { on(e: string, f: () => void): void; off(e: string, f: () => void): void } }).process;

const flush = () => new Promise((r) => setTimeout(r, 0));

describe("showTabNotification", () => {
  it("goes through the registration, so it merges with a push and carries its data", async () => {
    const s = setup({ registration: "ok" });
    const options = { ...OPTIONS, data: { url: "/?session=a", session: "a" } };
    showTabNotification("제목", options, s.env);
    await flush();
    expect(s.show).toHaveBeenCalledTimes(1);
    expect(s.show).toHaveBeenCalledWith("제목", options);
    expect(s.constructed).toEqual([]);
  });

  it("uses the constructor when there is no registration", async () => {
    const s = setup({ registration: "none" });
    showTabNotification("제목", OPTIONS, s.env);
    await flush();
    expect(s.constructed).toEqual([["제목", OPTIONS]]);
    expect(s.show).not.toHaveBeenCalled();
  });

  it("uses the constructor when there is no service worker API, or getRegistration throws", async () => {
    const s = setup({ registration: "getThrows" });
    expect(() => showTabNotification("제목", OPTIONS, s.env)).not.toThrow();
    expect(() => showTabNotification("제목", OPTIONS, { ...s.env, serviceWorker: undefined })).not.toThrow();
    await flush();
    expect(s.constructed).toEqual([["제목", OPTIONS], ["제목", OPTIONS]]);
  });

  it("uses the constructor when getRegistration rejects", async () => {
    const s = setup({ registration: "getRejects" });
    expect(() => showTabNotification("제목", OPTIONS, s.env)).not.toThrow();
    await flush();
    expect(s.show).not.toHaveBeenCalled();
    expect(s.constructed).toEqual([["제목", OPTIONS]]);
  });

  it("falls back to the constructor when the registration rejects", async () => {
    const s = setup({ registration: "rejects" });
    expect(() => showTabNotification("제목", OPTIONS, s.env)).not.toThrow();
    await flush();
    expect(s.show).toHaveBeenCalledTimes(1);
    expect(s.constructed).toEqual([["제목", OPTIONS]]);
  });

  it("does nothing, and does not throw, when there is no registration and the constructor throws", async () => {
    const s = setup({ throws: true, registration: "none" });
    expect(() => showTabNotification("제목", OPTIONS, s.env)).not.toThrow();
    await flush();
    expect(s.show).not.toHaveBeenCalled();
    expect(s.constructed).toEqual([]);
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

  it("does nothing without the Notification API and without a registration", async () => {
    const s = setup({ registration: "none" });
    expect(() => showTabNotification("제목", OPTIONS, { ...s.env, Notification: undefined })).not.toThrow();
    await flush();
    expect(s.show).not.toHaveBeenCalled();
  });
});
