import { afterEach, describe, expect, it } from "vitest";
import { applyHistoryHead } from "../lib/conversation-state";
import type { Message } from "../lib/types";
import {
  deleteCachedSessionDetail,
  getCachedSessionDetail,
  getSessionCacheStats,
  SESSION_CACHE_INACTIVE_MESSAGES,
  SESSION_CACHE_MAX_BYTES,
  setCachedSessionDetail,
  trimInactiveSessionDetails,
} from "./app-store";

function makeMessages(prefix: string, count: number, padLen = 64): Message[] {
  const pad = "x".repeat(padLen);
  return Array.from({ length: count }, (_, i) => ({
    id: `${prefix}-${i + 1}`,
    role: i % 2 === 0 ? "user" : "assistant",
    text: `msg ${i + 1} ${pad}`,
  }));
}

const createdKeys: string[] = [];
function track(key: string) {
  createdKeys.push(key);
  return key;
}

afterEach(() => {
  while (createdKeys.length > 0) {
    deleteCachedSessionDetail(createdKeys.pop()!);
  }
});

describe("bounded session detail cache", () => {
  it("trims inactive cached sessions to the recent tail while preserving active ones", () => {
    const activeKey = track("p~active");
    const bgKey = track("p~bg");
    setCachedSessionDetail(activeKey, { messages: makeMessages("a", 160), olderCursor: "cur-a" }, "");
    setCachedSessionDetail(bgKey, { messages: makeMessages("b", 160), olderCursor: "cur-b" }, "");

    trimInactiveSessionDetails([activeKey]);

    const active = getCachedSessionDetail(activeKey);
    const bg = getCachedSessionDetail(bgKey);
    expect(active?.messages).toHaveLength(160);
    expect(active?.olderCursor).toBe("cur-a");
    expect(active?.trimmed).toBe(false);
    expect(bg?.messages).toHaveLength(SESSION_CACHE_INACTIVE_MESSAGES);
    expect(bg?.messages[0].id).toBe("b-61");
    expect(bg?.olderCursor).toBe("");
    expect(bg?.trimmed).toBe(true);
  });

  it("replaces trimmed cache tail cleanly with the authoritative head page and cursor", () => {
    const prev = { messages: makeMessages("b", 100), olderCursor: "", trimmed: true };
    const next = applyHistoryHead(prev, {
      messages: makeMessages("b", 60).map((m, i) => ({ ...m, id: `b-${41 + i}` })),
      older: "real-cursor-40",
    });
    expect(next.messages).toHaveLength(60);
    expect(next.messages[0].id).toBe("b-41");
    expect(next.olderCursor).toBe("real-cursor-40");
  });

  it("evicts oldest cached sessions when total estimated bytes exceed the 16 MiB budget", () => {
    // Each session ~1.4 MiB (140 messages * 5000 chars * 2 bytes/UTF-16)
    for (let i = 0; i < 18; i++) {
      const key = track(`p~heavy-${i}`);
      setCachedSessionDetail(key, { messages: makeMessages(`h${i}`, 140, 5_000), olderCursor: "" }, "");
    }
    const stats = getSessionCacheStats();
    expect(stats.bytes).toBeLessThanOrEqual(SESSION_CACHE_MAX_BYTES);
    expect(stats.count).toBeLessThan(18);
    expect(getCachedSessionDetail("p~heavy-0")).toBeUndefined();
    expect(getCachedSessionDetail("p~heavy-17")).toBeDefined();
  });

  it("trims a single oversized session before storing it", () => {
    const key = track("p~giant");
    // > 8 MiB single entry (SESSION_CACHE_MAX_BYTES / 2)
    setCachedSessionDetail(key, { messages: makeMessages("g", 180, 26_000), olderCursor: "cur-g" }, "");
    const entry = getCachedSessionDetail(key);
    expect(entry?.messages).toHaveLength(SESSION_CACHE_INACTIVE_MESSAGES);
    expect(entry?.trimmed).toBe(true);
    expect(entry?.olderCursor).toBe("");
  });
});
