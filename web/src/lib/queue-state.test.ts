import { describe, expect, it } from "vitest";
import { queueAddId, queueItemView, queueNeedsPolling } from "./queue-state";
import type { QueueItem } from "./types";

function item(patch: Partial<QueueItem> = {}): QueueItem {
  return {
    id: "q1",
    session: "p~s",
    project: "prj",
    workspace: "ws",
    epoch: "ep1",
    generation: "gen1",
    text: "follow up",
    state: "waiting",
    revision: 1,
    ...patch,
  };
}

const live = { generation: "gen1", providerEpoch: "ep1", providerOnline: true };

describe("queued prompt state", () => {
  it("shows a bound waiting item as waiting, without resume", () => {
    const v = queueItemView(item(), live);
    expect(v).toMatchObject({ phase: "waiting", label: "대기 중", canResume: false, canEdit: true, canRemove: true });
    expect(v.reason).toBeUndefined();
  });

  it("stops an item queued before a Provider restart and offers resume, edit and delete", () => {
    const v = queueItemView(item({ epoch: "ep0" }), live);
    expect(v).toMatchObject({ phase: "stopped", label: "중단됨", canResume: true, canEdit: true, canRemove: true });
    expect(v.reason).toContain("Provider가 다시 시작");
  });

  it("names a Daemon restart first", () => {
    const v = queueItemView(item({ generation: "gen0", epoch: "ep0" }), live);
    expect(v.phase).toBe("stopped");
    expect(v.reason).toContain("Daemon이 다시 시작");
  });

  it("offers resume only while the Provider is online", () => {
    expect(queueItemView(item({ epoch: "ep0" }), { ...live, providerOnline: false }).canResume).toBe(false);
    expect(queueItemView(item(), { ...live, providerOnline: false }).reason).toContain("Provider 연결");
  });

  it("does not call an item stale before the state is known", () => {
    expect(queueItemView(item(), { generation: "", providerEpoch: undefined, providerOnline: true }).phase).toBe("waiting");
  });

  it("shows sending and checking items without actions", () => {
    for (const state of ["sending", "checking"]) {
      expect(queueItemView(item({ state }), live)).toMatchObject({
        phase: "sending",
        label: "보내는 중",
        canResume: false,
        canEdit: false,
        canRemove: false,
        canMove: false,
      });
    }
  });

  it("lets a blocked item be edited or deleted but not resumed", () => {
    expect(queueItemView(item({ state: "blocked" }), live)).toMatchObject({
      phase: "stopped",
      canResume: false,
      canEdit: true,
      canRemove: true,
    });
  });

  it("polls only while the Daemon may change the queue on its own", () => {
    const waiting = queueItemView(item(), live);
    const stuck = queueItemView(item({ epoch: "ep0" }), live);
    const sending = queueItemView(item({ state: "sending" }), live);
    expect(queueNeedsPolling([waiting], false)).toBe(true);
    expect(queueNeedsPolling([waiting], true)).toBe(false);
    expect(queueNeedsPolling([stuck], false)).toBe(false);
    expect(queueNeedsPolling([sending], true)).toBe(true);
  });
});

describe("queue add request ID", () => {
  it("reuses the ID of an ambiguous add of the same text", () => {
    let n = 0;
    const mint = () => `new-${++n}`;
    expect(queueAddId(null, "a", mint)).toBe("new-1");
    expect(queueAddId({ text: "a", id: "old" }, "a", mint)).toBe("old");
    expect(queueAddId({ text: "a", id: "old" }, "b", mint)).toBe("new-2");
  });
});
