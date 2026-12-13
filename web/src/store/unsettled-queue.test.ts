import { describe, expect, it } from "vitest";
import type { QueueAddOutcome } from "../lib/queue-state";
import { safeStorage } from "../lib/safe-storage";
import { createUnsettledAdds, UNSETTLED_PER_SESSION, UNSETTLED_STORAGE_KEY, UNSETTLED_TOTAL, type KeyValueStorage } from "./unsettled-queue";

function memory(): KeyValueStorage & { data: Map<string, string> } {
  const data = new Map<string, string>();
  return { data, getItem: (k) => data.get(k) ?? null, setItem: (k, v) => { data.set(k, v); } };
}

describe("unsettled queue adds", () => {
  it("survive a reload (persisted per session)", () => {
    const storage = memory();
    const a = createUnsettledAdds(storage);
    a.add("p~s", { id: "q1", text: "계속", at: 1 });
    expect(storage.data.has(UNSETTLED_STORAGE_KEY)).toBe(true);
    const reloaded = createUnsettledAdds(storage);
    expect(reloaded.list("p~s")).toEqual([{ id: "q1", text: "계속", at: 1 }]);
    expect(reloaded.sessions()).toEqual(["p~s"]);
  });

  it("ignores unreadable storage", () => {
    const storage = memory();
    storage.data.set(UNSETTLED_STORAGE_KEY, "{not json");
    expect(createUnsettledAdds(storage).list("p~s")).toEqual([]);
  });

  it("returns an absent add's text exactly once, even when settled concurrently", async () => {
    const a = createUnsettledAdds(memory());
    a.add("p~s", { id: "q1", text: "계속", at: 1 });
    let release!: () => void;
    const gate = new Promise<void>((r) => { release = r; });
    const returned: string[] = [];
    const resolve = async (): Promise<QueueAddOutcome> => { await gate; return "absent"; };
    const first = a.settle("p~s", resolve, (add) => returned.push(add.text));
    const second = a.settle("p~s", resolve, (add) => returned.push(add.text));
    release();
    await Promise.all([first, second]);
    expect(returned).toEqual(["계속"]);
    expect(a.list("p~s")).toEqual([]);
  });

  it("keeps an add while its outcome stays unknown, and can be dismissed", async () => {
    const a = createUnsettledAdds(memory());
    a.add("p~s", { id: "q1", text: "계속", at: 1 });
    await a.settle("p~s", async () => "unknown", () => { throw new Error("not settled"); });
    expect(a.list("p~s")).toHaveLength(1);
    a.remove("p~s", "q1");
    expect(a.list("p~s")).toEqual([]);
  });

  it("refuses a new add at the per-session bound instead of evicting older text", () => {
    const a = createUnsettledAdds(memory());
    for (let i = 0; i < UNSETTLED_PER_SESSION; i++) expect(a.add("p~s", { id: `q${i}`, text: `t${i}`, at: i })).toBe(true);
    expect(a.add("p~s", { id: "late", text: "late", at: 99 })).toBe(false);
    expect(a.list("p~s")).toHaveLength(UNSETTLED_PER_SESSION);
    expect(a.list("p~s")[0].text).toBe("t0");
  });

  it("refuses a new add at the total bound", () => {
    const a = createUnsettledAdds(memory());
    for (let i = 0; i < UNSETTLED_TOTAL; i++) expect(a.add(`s${i % 8}`, { id: `q${i}`, text: "x", at: i })).toBe(true);
    expect(a.add("other", { id: "late", text: "late", at: 99 })).toBe(false);
    expect(a.list("other")).toEqual([]);
  });

  it("two tabs never erase or resurrect each other's entries", () => {
    const storage = memory();
    const tabA = createUnsettledAdds(storage);
    const tabB = createUnsettledAdds(storage);
    tabA.add("p~s", { id: "x", text: "from A", at: 1 });
    tabB.add("p~s", { id: "y", text: "from B", at: 2 });
    tabA.add("p~t", { id: "z", text: "A again", at: 3 });
    tabB.remove("p~s", "y");
    tabA.remove("p~t", "z");
    const reloaded = createUnsettledAdds(storage);
    expect(reloaded.list("p~s").map((a) => a.id)).toEqual(["x"]);
    expect(reloaded.list("p~t")).toEqual([]);
    // A stale copy in tab B still writes on top of the current list.
    tabB.add("p~u", { id: "w", text: "B later", at: 4 });
    expect(createUnsettledAdds(storage).list("p~s").map((a) => a.id)).toEqual(["x"]);
    expect(createUnsettledAdds(storage).list("p~t")).toEqual([]);
  });

  it("picks up another tab's change through the storage notification", () => {
    const storage = memory();
    let notify = () => {};
    const tabA = createUnsettledAdds(storage, (fn) => { notify = fn; });
    const tabB = createUnsettledAdds(storage);
    let seen = 0;
    tabA.subscribe(() => { seen++; });
    tabB.add("p~s", { id: "y", text: "from B", at: 1 });
    notify();
    expect(tabA.list("p~s").map((a) => a.id)).toEqual(["y"]);
    expect(seen).toBe(1);
  });

  it("returns an absent text to only one tab when both settle it", async () => {
    const storage = memory();
    const tabA = createUnsettledAdds(storage);
    tabA.add("p~s", { id: "x", text: "계속", at: 1 });
    const tabB = createUnsettledAdds(storage);
    let release!: () => void;
    const gate = new Promise<void>((r) => { release = r; });
    const resolve = async (): Promise<QueueAddOutcome> => { await gate; return "absent"; };
    const returned: string[] = [];
    const both = Promise.all([
      tabA.settle("p~s", resolve, (add) => returned.push("A:" + add.text)),
      tabB.settle("p~s", resolve, (add) => returned.push("B:" + add.text)),
    ]);
    release();
    await both;
    expect(returned).toHaveLength(1);
  });

  it("drops the entries of one session when told, and nothing for a session it holds nothing for", () => {
    const a = createUnsettledAdds(memory());
    a.add("p~s", { id: "x", text: "kept", at: 1 });
    a.add("p~gone", { id: "y", text: "gone", at: 2 });
    a.dropSession("p~other");
    expect(a.sessions().sort()).toEqual(["p~gone", "p~s"]);
    a.dropSession("p~gone");
    expect(a.sessions()).toEqual(["p~s"]);
    expect(a.list("p~gone")).toEqual([]);
  });
});

describe("unsettled queue adds without browser storage", () => {
  it("keep their text in memory when the storage property throws (cookies blocked)", () => {
    const blocked = { get localStorage(): never { throw new DOMException("insecure", "SecurityError"); } };
    const a = createUnsettledAdds(safeStorage(blocked as never));
    expect(a.add("p~s", { id: "q1", text: "계속", at: 1 })).toBe(true);
    expect(a.list("p~s")).toEqual([{ id: "q1", text: "계속", at: 1 }]);
  });
});
