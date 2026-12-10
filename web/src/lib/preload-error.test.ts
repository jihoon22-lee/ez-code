import { describe, expect, it, vi } from "vitest";
import { PRELOAD_RELOAD_KEY, PRELOAD_RELOAD_WINDOW_MS, installPreloadErrorHandler, preloadErrorAction } from "./preload-error";

function memory(initial: Record<string, string> = {}) {
  const data = new Map(Object.entries(initial));
  return { getItem: (k: string) => data.get(k) ?? null, setItem: (k: string, v: string) => void data.set(k, v), removeItem: (k: string) => void data.delete(k) };
}

describe("preloadErrorAction", () => {
  it("reloads on the first failure of a page load, unless there are unsaved edits", () => {
    expect(preloadErrorAction({ reloadedBefore: false, unsavedEdits: false })).toBe("reload");
    expect(preloadErrorAction({ reloadedBefore: false, unsavedEdits: true })).toBe("offer");
  });

  it("only offers a reload once one was already tried, so a bad deploy cannot loop", () => {
    expect(preloadErrorAction({ reloadedBefore: true, unsavedEdits: false })).toBe("offer");
  });
});

describe("installPreloadErrorHandler", () => {
  function setup(session: ReturnType<typeof memory> | null, unsavedEdits = false, now = () => 1_000_000) {
    const listeners = new Map<string, (e: { preventDefault: () => void }) => void>();
    const reload = vi.fn();
    const offer = vi.fn();
    installPreloadErrorHandler({
      target: { addEventListener: (t: string, fn: (e: { preventDefault: () => void }) => void) => void listeners.set(t, fn) },
      storage: session,
      hasUnsavedEdits: () => unsavedEdits,
      reload,
      offer,
      now,
    });
    const fire = () => {
      const event = { preventDefault: vi.fn() };
      listeners.get("vite:preloadError")!(event);
      return event;
    };
    return { fire, reload, offer };
  }

  it("claims the event and reloads once, remembering it", () => {
    const session = memory();
    const t = setup(session);
    const event = t.fire();
    expect(event.preventDefault).toHaveBeenCalled();
    expect(t.reload).toHaveBeenCalledTimes(1);
    expect(session.getItem(PRELOAD_RELOAD_KEY)).not.toBeNull();
    t.fire();
    expect(t.reload).toHaveBeenCalledTimes(1);
    expect(t.offer).toHaveBeenCalledTimes(1);
  });

  it("leaves the event uncancelled when it only offers a reload, so the failed import still rejects", () => {
    // A cancelled event makes Vite resolve the import to undefined; the lazy
    // panel or the editor would then fail with a TypeError instead of a chunk
    // load error and show the wrong message.
    const session = memory();
    const t = setup(session);
    t.fire();
    const again = t.fire();
    expect(t.offer).toHaveBeenCalledTimes(1);
    expect(again.preventDefault).not.toHaveBeenCalled();
    expect(setup(null).fire().preventDefault).not.toHaveBeenCalled();
    expect(setup(memory(), true).fire().preventDefault).not.toHaveBeenCalled();
  });

  it("reloads again for a later deploy: only a reload within the last minute counts as just tried", () => {
    const session = memory({ [PRELOAD_RELOAD_KEY]: "1000000" });
    const t = setup(session, false, () => 1_000_000 + PRELOAD_RELOAD_WINDOW_MS);
    t.fire();
    expect(t.reload).toHaveBeenCalledTimes(1);
  });

  it("offers instead of reloading when storage cannot remember a reload", () => {
    const t = setup(null);
    t.fire();
    expect(t.reload).not.toHaveBeenCalled();
    expect(t.offer).toHaveBeenCalledTimes(1);
  });

  it("offers instead of reloading over unsaved edits", () => {
    const t = setup(memory(), true);
    t.fire();
    expect(t.reload).not.toHaveBeenCalled();
    expect(t.offer).toHaveBeenCalledTimes(1);
  });
});
