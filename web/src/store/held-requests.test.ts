import { beforeEach, describe, expect, test } from "vitest";
import type { HeldBubble } from "../lib/held-request";
import type { ComposerMemory, RestoredPrompt } from "./composer-memory";
import { createHeldRequests, HELD_REQUESTS_STORAGE_KEY } from "./held-requests";

const S = "p~1";
const TEXT = "첫 요청";

type Bubble = HeldBubble & { key: string };

/** One browser: storage shared by its pages. */
function browser() {
  const items = new Map<string, string>();
  return {
    items,
    storage: { getItem: (k: string) => items.get(k) ?? null, setItem: (k: string, v: string) => void items.set(k, v) },
    held: () => JSON.parse(items.get(HELD_REQUESTS_STORAGE_KEY) ?? "{}") as Record<string, unknown>,
  };
}

/** One page (tab) of that browser: its own bubbles and composer memory. */
function page(shared: ReturnType<typeof browser>, options: { storage?: null; check?: () => Promise<unknown> } = {}) {
  const bubbles: Bubble[] = [];
  const listeners = new Set<() => void>();
  const memory = new Map<string, ComposerMemory>();
  const checked: string[] = [];
  const empty: ComposerMemory = { attachments: [], references: [], restored: null };
  const held = createHeldRequests({
    storage: () => (options.storage === null ? null : shared.storage),
    pending: () => bubbles,
    onPendingChange: (_key, fn) => {
      listeners.add(fn);
      return () => void listeners.delete(fn);
    },
    restoreFailed: (_key, requestId) => {
      const key = `pending:${requestId}`;
      if (!bubbles.some((b) => b.key === key)) bubbles.push({ key, requestId, state: "failed", failure: "indeterminate" });
      return key;
    },
    check: async (_key, pendingKey) => {
      checked.push(pendingKey);
      return options.check?.();
    },
    memory: (key) => memory.get(key) ?? empty,
    remember: (key, restored: RestoredPrompt) => void memory.set(key, { ...(memory.get(key) ?? empty), restored }),
  });
  return {
    held,
    bubbles,
    memory,
    checked,
    listeners,
    /** Changes a bubble the way the pending store does, then tells its listeners. */
    change(key: string, patch: Partial<Bubble> | null) {
      const at = bubbles.findIndex((b) => b.key === key);
      if (patch === null) bubbles.splice(at, 1);
      else bubbles[at] = { ...bubbles[at], ...patch };
      for (const fn of [...listeners]) fn();
    },
  };
}

/** The first prompt failed with an unknown outcome and was put into the composer. */
function heldOpen(shared: ReturnType<typeof browser>) {
  const first = page(shared);
  first.bubbles.push({ key: "pending:r1", requestId: "r1", state: "failed", failure: "indeterminate" });
  first.held.follow(S, "pending:r1", TEXT, TEXT);
  return first;
}

describe("held first prompt across a reload", () => {
  let shared: ReturnType<typeof browser>;
  beforeEach(() => {
    shared = browser();
  });

  test("an open outcome stores the request ID with the draft", () => {
    heldOpen(shared);
    expect(shared.held()).toEqual({ [S]: { requestId: "r1", text: TEXT } });
  });

  test("a certain rejection stores nothing: sending the text again is safe", () => {
    const first = page(shared);
    first.bubbles.push({ key: "pending:r1", requestId: "r1", state: "failed", failure: "definite" });
    first.held.follow(S, "pending:r1", TEXT, TEXT);
    expect(shared.held()).toEqual({});
  });

  test("after a reload the failed bubble and its link are back, and the Daemon is asked", () => {
    heldOpen(shared);
    const reloaded = page(shared);
    reloaded.held.rehydrate(S, TEXT);
    expect(reloaded.bubbles).toEqual([{ key: "pending:r1", requestId: "r1", state: "failed", failure: "indeterminate" }]);
    expect(reloaded.memory.get(S)?.restored).toMatchObject({ key: "pending:r1", draft: TEXT });
    expect(reloaded.checked).toEqual(["pending:r1"]);
    // Still stored: a second reload is protected as well.
    expect(shared.held()).toEqual({ [S]: { requestId: "r1", text: TEXT } });
  });

  test("a second tab is linked to the same request ID", () => {
    heldOpen(shared);
    const other = page(shared);
    other.held.rehydrate(S, TEXT);
    expect(other.bubbles[0].requestId).toBe("r1");
  });

  test("a draft that is no longer the prompt is not linked, and the entry goes", () => {
    heldOpen(shared);
    const reloaded = page(shared);
    reloaded.held.rehydrate(S, TEXT + " 그리고 더");
    expect(reloaded.bubbles).toEqual([]);
    expect(reloaded.memory.get(S)).toBeUndefined();
    expect(shared.held()).toEqual({});
  });

  test("a composer that already holds attachments or a restored prompt is not linked", () => {
    heldOpen(shared);
    const reloaded = page(shared);
    reloaded.memory.set(S, { attachments: [{ id: "a", name: "a.png", mime: "image/png", data: "" }], references: [], restored: null });
    reloaded.held.rehydrate(S, TEXT);
    expect(reloaded.bubbles).toEqual([]);
    expect(reloaded.checked).toEqual([]);
  });

  test("editing the draft drops the entry; typing the same text later is a new prompt", () => {
    const first = heldOpen(shared);
    first.held.draftChanged(S, TEXT + "!");
    expect(shared.held()).toEqual({});
    const reloaded = page(shared);
    reloaded.held.rehydrate(S, TEXT);
    expect(reloaded.bubbles).toEqual([]);
  });

  test("a retry keeps the entry on the request ID the bubble has now", () => {
    const first = heldOpen(shared);
    // The composer sends through the bubble: the draft is cleared first.
    first.held.draftChanged(S, "");
    expect(shared.held()).toEqual({});
    // The Daemon never stored r1, so the retry goes out under a new ID and
    // fails open again; the composer puts the text back.
    first.change("pending:r1", { state: "sending", requestId: "r2", failure: undefined });
    first.change("pending:r1", { state: "failed", failure: "indeterminate" });
    expect(shared.held()).toEqual({});
    first.held.draftChanged(S, TEXT);
    expect(shared.held()).toEqual({ [S]: { requestId: "r2", text: TEXT } });
  });

  test("a retry from the bubble while the draft is unchanged follows the new request ID", () => {
    const first = heldOpen(shared);
    first.change("pending:r1", { state: "sending", requestId: "r2", failure: undefined });
    expect(shared.held()).toEqual({ [S]: { requestId: "r2", text: TEXT } });
    first.change("pending:r1", { state: "accepted" });
    expect(shared.held()).toEqual({});
  });

  test("a bubble that reached history or was discarded ends the entry and the following", () => {
    const first = heldOpen(shared);
    first.change("pending:r1", null);
    expect(shared.held()).toEqual({});
    expect(first.listeners.size).toBe(0);
    // Later drafts of that session are ordinary drafts.
    first.held.draftChanged(S, TEXT);
    expect(shared.held()).toEqual({});
  });

  test("the page that holds the prompt is not rehydrated a second time", () => {
    const first = heldOpen(shared);
    first.held.rehydrate(S, TEXT);
    expect(first.bubbles).toHaveLength(1);
    expect(first.checked).toEqual([]);
  });

  test("a failing check leaves the bubble failed, for a retry to ask again", async () => {
    heldOpen(shared);
    const reloaded = page(shared, { check: () => Promise.reject(new Error("offline")) });
    reloaded.held.rehydrate(S, TEXT);
    await Promise.resolve();
    expect(reloaded.bubbles[0].state).toBe("failed");
  });

  test("storage that is unavailable costs only the protection across a reload", () => {
    const first = page(shared, { storage: null });
    first.bubbles.push({ key: "pending:r1", requestId: "r1", state: "failed", failure: "indeterminate" });
    expect(() => first.held.follow(S, "pending:r1", TEXT, TEXT)).not.toThrow();
    expect(() => first.held.rehydrate("other", TEXT)).not.toThrow();
    expect(shared.held()).toEqual({});
  });
});
