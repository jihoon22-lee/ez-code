import { afterEach, describe, expect, test, vi } from "vitest";
import { newSessionDraftKey, writeDraft } from "./new-session-draft";

describe("newSessionDraftKey", () => {
  test("never names a session: session keys are provider~native", () => {
    expect(newSessionDraftKey("p1")).not.toContain("~");
    expect(newSessionDraftKey("p1")).not.toBe(newSessionDraftKey("p2"));
    // Opened from 전체 프로젝트 without a Project.
    expect(newSessionDraftKey("")).not.toBe("");
  });
});

// The new-session text and the session composers are stored through the
// same drafts store. A full or disabled storage must cost persistence only:
// typing, clearing and the save on leaving the page never throw.
type Listener = (event: unknown) => void;

function stubWindow(storage: { getItem(k: string): string | null; setItem(k: string, v: string): void; removeItem(k: string): void }) {
  const listeners = new Map<string, Listener[]>();
  (globalThis as { window?: unknown }).window = {
    localStorage: storage,
    setTimeout: globalThis.setTimeout,
    clearTimeout: globalThis.clearTimeout,
    addEventListener: (type: string, fn: Listener) => void listeners.set(type, [...(listeners.get(type) ?? []), fn]),
    removeEventListener: () => {},
  };
  return (type: string) => {
    for (const fn of listeners.get(type) ?? []) fn({});
  };
}

async function freshStore() {
  vi.resetModules();
  return (await import("../store/ui-store")).useUI;
}

describe("new-session text in the drafts store", () => {
  afterEach(() => {
    vi.useRealTimers();
    delete (globalThis as { window?: unknown }).window;
  });

  test("is stored under its own key and read back after a reload", async () => {
    vi.useFakeTimers();
    const data = new Map<string, string>();
    const storage = {
      getItem: (k: string) => data.get(k) ?? null,
      setItem: (k: string, v: string) => void data.set(k, v),
      removeItem: (k: string) => void data.delete(k),
    };
    const fire = stubWindow(storage);
    let ui = await freshStore();
    writeDraft(ui, newSessionDraftKey("p1"), "첫 요청");
    fire("pagehide");
    stubWindow(storage);
    ui = await freshStore();
    expect(ui.getState().drafts[newSessionDraftKey("p1")]).toBe("첫 요청");
    writeDraft(ui, newSessionDraftKey("p1"), "");
    vi.advanceTimersByTime(400);
    expect(ui.getState().drafts[newSessionDraftKey("p1")]).toBeUndefined();
  });

  test("a full storage does not throw into typing or the save on leaving", async () => {
    vi.useFakeTimers();
    const fire = stubWindow({
      getItem: () => null,
      setItem: () => { throw new DOMException("quota", "QuotaExceededError"); },
      removeItem: () => {},
    });
    const ui = await freshStore();
    expect(() => writeDraft(ui, newSessionDraftKey("p1"), "첫 요청")).not.toThrow();
    expect(() => vi.advanceTimersByTime(400)).not.toThrow();
    expect(() => fire("pagehide")).not.toThrow();
    // The text is still on screen.
    expect(ui.getState().drafts[newSessionDraftKey("p1")]).toBe("첫 요청");
    expect(() => writeDraft(ui, newSessionDraftKey("p1"), "")).not.toThrow();
    expect(ui.getState().drafts[newSessionDraftKey("p1")]).toBeUndefined();
  });

  test("a disabled storage does not throw on load, typing or leaving", async () => {
    vi.useFakeTimers();
    const denied = () => { throw new DOMException("denied", "SecurityError"); };
    const fire = stubWindow({ getItem: denied, setItem: denied, removeItem: denied });
    const ui = await freshStore();
    expect(() => writeDraft(ui, newSessionDraftKey(""), "첫 요청")).not.toThrow();
    expect(() => vi.advanceTimersByTime(400)).not.toThrow();
    expect(() => fire("pagehide")).not.toThrow();
    expect(ui.getState().drafts[newSessionDraftKey("")]).toBe("첫 요청");
  });
});
