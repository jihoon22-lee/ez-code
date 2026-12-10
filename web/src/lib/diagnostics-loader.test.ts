import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import type { Diagnostics, TelemetrySettings } from "./diagnostics";
import { DiagnosticsLoader, pollDiagnostics, TelemetrySettingsLoader, type VisibilitySource } from "./diagnostics-loader";

interface Pending {
  signal: AbortSignal;
  resolve: (data: Diagnostics) => void;
  reject: (err: unknown) => void;
}

/** A fetcher whose answers the test gives, one call at a time. */
function controlled() {
  const calls: Pending[] = [];
  const fetcher = (signal: AbortSignal) =>
    new Promise<Diagnostics>((resolve, reject) => {
      calls.push({ signal, resolve, reject });
    });
  return { calls, fetcher };
}

const snapshot = (n: number): Diagnostics => ({ generatedAt: n, events: [] });
const settle = () => new Promise((r) => setTimeout(r, 0));

afterEach(() => {
  vi.useRealTimers();
});

describe("DiagnosticsLoader", () => {
  it("keeps the last data when a later load fails, and says why until one succeeds", async () => {
    const { calls, fetcher } = controlled();
    let clock = 100;
    const loader = new DiagnosticsLoader(fetcher, () => clock);
    const seen = vi.fn();
    loader.subscribe(seen);

    const first = loader.reload();
    expect(loader.getSnapshot()).toMatchObject({ loading: true, data: null });
    calls[0].resolve(snapshot(1));
    await first;
    expect(loader.getSnapshot()).toMatchObject({ data: snapshot(1), receivedAt: 100, loading: false, error: "" });

    clock = 200;
    const failed = loader.refresh();
    expect(loader.getSnapshot()).toMatchObject({ refreshing: true, loading: false });
    calls[1].reject(new ApiError(0, "서버와 연결할 수 없습니다."));
    await failed;
    expect(loader.getSnapshot()).toMatchObject({ data: snapshot(1), receivedAt: 100, refreshing: false, error: "서버와 연결할 수 없습니다.", unsupported: false });

    const again = loader.refresh();
    calls[2].resolve(snapshot(3));
    await again;
    expect(loader.getSnapshot()).toMatchObject({ data: snapshot(3), receivedAt: 200, error: "" });
    expect(seen).toHaveBeenCalled();
  });

  it("skips a refresh while a load is in flight", async () => {
    const { calls, fetcher } = controlled();
    const loader = new DiagnosticsLoader(fetcher);
    void loader.reload();
    await loader.refresh();
    expect(calls).toHaveLength(1);
    calls[0].resolve(snapshot(1));
    await settle();
    void loader.refresh();
    expect(calls).toHaveLength(2);
  });

  it("lets a reload replace the load in flight and drops the older answer", async () => {
    const { calls, fetcher } = controlled();
    const loader = new DiagnosticsLoader(fetcher);
    void loader.refresh();
    const reload = loader.reload();
    expect(calls[0].signal.aborted).toBe(true);
    calls[1].resolve(snapshot(2));
    await reload;
    // The aborted load's answer arrives late; it must not replace the newer one.
    calls[0].resolve(snapshot(1));
    await settle();
    expect(loader.getSnapshot().data).toEqual(snapshot(2));
  });

  it("marks a Daemon without the route, which answers 404", async () => {
    const { calls, fetcher } = controlled();
    const loader = new DiagnosticsLoader(fetcher);
    const load = loader.reload();
    calls[0].reject(new ApiError(404, "404 page not found"));
    await load;
    expect(loader.getSnapshot()).toMatchObject({ unsupported: true, error: "404 page not found", loading: false });
  });

  it("stops the load in flight on stop, keeping the last data for the next visit", async () => {
    const { calls, fetcher } = controlled();
    const loader = new DiagnosticsLoader(fetcher);
    const first = loader.reload();
    calls[0].resolve(snapshot(1));
    await first;
    void loader.refresh();
    loader.stop();
    expect(calls[1].signal.aborted).toBe(true);
    expect(loader.getSnapshot()).toMatchObject({ data: snapshot(1), loading: false, refreshing: false });
    calls[1].resolve(snapshot(2));
    await settle();
    expect(loader.getSnapshot().data).toEqual(snapshot(1));
  });

  it("gives up listening when unsubscribed", () => {
    const loader = new DiagnosticsLoader(controlled().fetcher);
    const seen = vi.fn();
    const off = loader.subscribe(seen);
    off();
    void loader.reload();
    expect(seen).not.toHaveBeenCalled();
  });
});

describe("pollDiagnostics", () => {
  function page(visible = true) {
    const listeners = new Set<() => void>();
    const doc = {
      visibilityState: visible ? "visible" : "hidden",
      addEventListener: (_: "visibilitychange", fn: () => void) => void listeners.add(fn),
      removeEventListener: (_: "visibilitychange", fn: () => void) => void listeners.delete(fn),
      show(state: boolean) {
        doc.visibilityState = state ? "visible" : "hidden";
        for (const fn of listeners) fn();
      },
      listeners,
    };
    return doc satisfies VisibilitySource & Record<string, unknown>;
  }

  it("loads at once, then every 5 s while the page is visible, and once when it is shown again", () => {
    vi.useFakeTimers();
    const loader = { refresh: vi.fn(), reload: vi.fn(), stop: vi.fn() };
    const doc = page();
    const stop = pollDiagnostics(loader, doc);
    expect(loader.reload).toHaveBeenCalledTimes(1);
    expect(loader.refresh).not.toHaveBeenCalled();

    vi.advanceTimersByTime(4999);
    expect(loader.refresh).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(loader.refresh).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(5000);
    expect(loader.refresh).toHaveBeenCalledTimes(2);

    // Hidden: no refresh, however long.
    doc.show(false);
    vi.advanceTimersByTime(60_000);
    expect(loader.refresh).toHaveBeenCalledTimes(2);
    // Shown again: one refresh at once, then the rhythm again.
    doc.show(true);
    expect(loader.refresh).toHaveBeenCalledTimes(3);
    vi.advanceTimersByTime(5000);
    expect(loader.refresh).toHaveBeenCalledTimes(4);

    stop();
  });

  it("stops the timer, the listener and the load in flight when the screen closes", () => {
    vi.useFakeTimers();
    const loader = { refresh: vi.fn(), reload: vi.fn(), stop: vi.fn() };
    const doc = page();
    const stop = pollDiagnostics(loader, doc);
    stop();
    expect(loader.stop).toHaveBeenCalledTimes(1);
    expect(doc.listeners.size).toBe(0);
    expect(vi.getTimerCount()).toBe(0);
    vi.advanceTimersByTime(60_000);
    expect(loader.refresh).not.toHaveBeenCalled();
  });
});

describe("TelemetrySettingsLoader", () => {
  const stored = (endpoint: string): TelemetrySettings => ({ enabled: true, endpoint, headers: ["Authorization"], since: 1 });

  function settingsFetcher() {
    const calls: { signal: AbortSignal; resolve: (s: TelemetrySettings) => void; reject: (e: unknown) => void }[] = [];
    const fetcher = (signal: AbortSignal) => new Promise<TelemetrySettings>((resolve, reject) => void calls.push({ signal, resolve, reject }));
    return { calls, fetcher };
  }

  it("loads once, says why a load failed, and keeps the settings it holds", async () => {
    const { calls, fetcher } = settingsFetcher();
    const loader = new TelemetrySettingsLoader(fetcher);
    const first = loader.load();
    expect(loader.getSnapshot()).toMatchObject({ settings: null, loading: true });
    calls[0].reject(new ApiError(0, "서버와 연결할 수 없습니다."));
    await first;
    expect(loader.getSnapshot()).toMatchObject({ settings: null, loading: false, error: "서버와 연결할 수 없습니다." });
    const again = loader.load();
    calls[1].resolve(stored("http://a:1"));
    await again;
    expect(loader.getSnapshot()).toEqual({ settings: stored("http://a:1"), loading: false, error: "" });
    const third = loader.load();
    calls[2].reject(new Error("x"));
    await third;
    expect(loader.getSnapshot().settings).toEqual(stored("http://a:1"));
  });

  it("takes the answer to a save and drops a load that is still out", async () => {
    const { calls, fetcher } = settingsFetcher();
    const loader = new TelemetrySettingsLoader(fetcher);
    const load = loader.load();
    loader.replace(stored("http://saved:1"));
    expect(calls[0].signal.aborted).toBe(true);
    calls[0].resolve(stored("http://old:1"));
    await load;
    expect(loader.getSnapshot()).toEqual({ settings: stored("http://saved:1"), loading: false, error: "" });
  });

  it("stops the load in flight without losing what it holds", async () => {
    const { calls, fetcher } = settingsFetcher();
    const loader = new TelemetrySettingsLoader(fetcher);
    const load = loader.load();
    loader.stop();
    calls[0].resolve(stored("http://late:1"));
    await load;
    expect(loader.getSnapshot()).toEqual({ settings: null, loading: false, error: "" });
  });
});
