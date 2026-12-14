import { describe, expect, it } from "vitest";
import type { StorageLike } from "../lib/safe-storage";
import { createWithheldQueueTexts, WITHHELD_QUEUE_TEXT_LIMIT, WITHHELD_QUEUE_TEXTS_STORAGE_KEY } from "./withheld-queue-texts";

function memoryStorage(): StorageLike & { data: Map<string, string> } {
  const data = new Map<string, string>();
  return { data, getItem: (k) => data.get(k) ?? null, setItem: (k, v) => void data.set(k, v) };
}

describe("text held back after an unfollowed queue add", () => {
  it("is held while the draft is exactly it, and released by any change", () => {
    const storage = memoryStorage();
    const held = createWithheldQueueTexts(() => storage);
    held.hold("s1", "대기열 글");
    expect(held.withheld("s1", "대기열 글")).toBe(true);
    expect(held.withheld("s1", "대기열 글!")).toBe(false);
    expect(held.withheld("s2", "대기열 글")).toBe(false);
    held.draftChanged("s1", "대기열 글");
    expect(held.withheld("s1", "대기열 글")).toBe(true);
    held.draftChanged("s1", "");
    expect(held.withheld("s1", "대기열 글")).toBe(false);
    expect(JSON.parse(storage.data.get(WITHHELD_QUEUE_TEXTS_STORAGE_KEY) ?? "{}")).toEqual({});
  });

  it("is shared by the tabs of this browser, and kept for a bounded number of sessions", () => {
    const storage = memoryStorage();
    const tabA = createWithheldQueueTexts(() => storage);
    const tabB = createWithheldQueueTexts(() => storage);
    tabA.hold("s0", "글");
    expect(tabB.withheld("s0", "글")).toBe(true);
    for (let i = 1; i <= WITHHELD_QUEUE_TEXT_LIMIT; i++) tabA.hold(`s${i}`, "글");
    expect(tabB.withheld("s0", "글")).toBe(false);
    expect(tabB.withheld(`s${WITHHELD_QUEUE_TEXT_LIMIT}`, "글")).toBe(true);
  });

  it("is held by the page itself where storage is missing, and reads nothing out of what it cannot parse", () => {
    const held = createWithheldQueueTexts(() => null);
    held.hold("s1", "글");
    expect(held.withheld("s1", "글")).toBe(true);
    const broken = memoryStorage();
    broken.data.set(WITHHELD_QUEUE_TEXTS_STORAGE_KEY, "[not json");
    expect(createWithheldQueueTexts(() => broken).withheld("s1", "글")).toBe(false);
    broken.data.set(WITHHELD_QUEUE_TEXTS_STORAGE_KEY, JSON.stringify({ s1: 3, s2: "글" }));
    expect(createWithheldQueueTexts(() => broken).withheld("s2", "글")).toBe(true);
  });
});
