import { afterEach, describe, expect, it, vi } from "vitest";
import type { ProgressSummary } from "../lib/types";
import { endsAreSeenWhen, progressArrived, progressOf, progressReplaced, progressSeen, useProgressStore } from "./progress";

const working = (more: Partial<ProgressSummary> = {}): ProgressSummary => ({ state: "working", started: 10, signal: 10, phase: "model", ...more });
const now = () => useProgressStore.getState();

afterEach(() => {
  endsAreSeenWhen(() => false);
  progressReplaced({});
});

describe("what each session is at", () => {
  it("lets notifications observe an outcome even with the same end time", () => {
    const row = { state: "done", started: 1, ended: 5 } as const;
    progressArrived("p~a", { ...row, outcome: "unknown" });
    const first = now().places["p~a"];
    progressArrived("p~a", { ...row, outcome: "succeeded" });
    const known = now().places["p~a"];
    expect(known).not.toBe(first);
    progressReplaced({ "p~a": { ...row, outcome: "succeeded" } });
    expect(now().places["p~a"]).toBe(known);
  });


  it("changes the groups only when a session moves, not with every call", () => {
    progressArrived("p~a", working());
    progressArrived("p~b", working({ started: 20 }));
    const { places, summaries } = now();
    progressArrived("p~a", working({ phase: "tool", calls: 1, signal: 30 }));
    expect(now().places).toBe(places);
    expect(now().summaries["p~a"].calls).toBe(1);
    expect(now().summaries["p~b"]).toBe(summaries["p~b"]);

    progressArrived("p~a", { state: "reply", since: 40 });
    expect(now().places).toEqual({ "p~a": { group: "reply", at: 40 }, "p~b": { group: "working", at: 20 } });
    progressArrived("p~a", { state: "idle" });
    expect(Object.keys(now().places)).toEqual(["p~b"]);
  });

  it("skips repeated frames and keeps a changed queue at the same signal time", () => {
    progressArrived("p~a", working({ queued: 1 }));
    const before = now();
    for (let i = 0; i < 25; i++) progressArrived("p~a", working({ queued: 1 }));
    expect(now()).toBe(before);
    progressArrived("p~a", working({ queued: 2 }));
    expect(now().summaries["p~a"].queued).toBe(2);
    expect(now().places).toBe(before.places);
  });

  it("draws nothing again for a whole state that says the same", () => {
    progressArrived("p~a", working());
    progressArrived("p~b", { state: "idle", ended: 5 });
    const before = now();
    const changed = vi.fn();
    const stop = useProgressStore.subscribe(changed);
    progressReplaced({ "p~a": working(), "p~b": { state: "idle", ended: 5 } });
    expect(changed).not.toHaveBeenCalled();

    // A later call of one session, and one that is no longer told of.
    progressReplaced({ "p~a": working({ calls: 3 }) });
    stop();
    expect(changed).toHaveBeenCalledTimes(1);
    expect(now().summaries).toEqual({ "p~a": working({ calls: 3 }) });
    expect(now().places).toBe(before.places);
    expect(progressOf("p~b")).toEqual({ state: "idle" });
  });

  it("never shows an end as news that the user is looking at, whichever way it comes", () => {
    const ended = vi.fn((key: string, _ended: number) => key === "p~open");
    endsAreSeenWhen(ended);
    progressArrived("p~open", { state: "done", ended: 50, files: 2 });
    progressArrived("p~other", { state: "done", ended: 50 });
    expect(progressOf("p~open")).toEqual({ state: "idle", ended: 50, files: 2 });
    expect(Object.keys(now().places)).toEqual(["p~other"]);
    expect(ended).toHaveBeenCalledWith("p~open", 50);

    progressReplaced({ "p~open": { state: "failed", ended: 60 }, "p~other": { state: "done", ended: 50 } });
    expect(progressOf("p~open").state).toBe("idle");
    expect(progressOf("p~other").state).toBe("done");
  });

  it("keeps a preparation that failed until the user decides, however often they look at it", () => {
    const failed: ProgressSummary = { state: "failed", since: 70, ended: 50, queued: 1, wait: { kind: "prepare", text: "준비" } };
    endsAreSeenWhen(() => true);
    progressArrived("p~a", failed);
    progressSeen(["p~a"]);
    expect(progressOf("p~a")).toEqual(failed);
    expect(now().places["p~a"].group).toBe("failed");
  });

  it("takes an end out of the news once it was looked at, and leaves work alone", () => {
    progressArrived("p~a", { state: "failed", ended: 50 });
    progressArrived("p~b", working());
    progressSeen(["p~a", "p~b", "p~unknown"]);
    expect(progressOf("p~a").state).toBe("idle");
    expect(progressOf("p~b").state).toBe("working");
    expect(Object.keys(now().summaries).sort()).toEqual(["p~a", "p~b"]);
  });
});
