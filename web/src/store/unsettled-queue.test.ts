import { describe, expect, it } from "vitest";
import type { QueueAddOutcome } from "../lib/queue-state";
import { createUnsettledAdds, UNSETTLED_PER_SESSION, UNSETTLED_STORAGE_KEY, type KeyValueStorage } from "./unsettled-queue";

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

  it("is bounded per session", () => {
    const a = createUnsettledAdds(memory());
    for (let i = 0; i < UNSETTLED_PER_SESSION + 3; i++) a.add("p~s", { id: `q${i}`, text: "x", at: i });
    expect(a.list("p~s")).toHaveLength(UNSETTLED_PER_SESSION);
    expect(a.list("p~s")[0].id).toBe("q3");
  });
});
