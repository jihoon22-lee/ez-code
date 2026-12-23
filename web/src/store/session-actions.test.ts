import { beforeEach, describe, expect, it, vi } from "vitest";

// The stores persist through window.localStorage; give them a minimal stub.
vi.hoisted(() => {
  const data = new Map<string, string>();
  (globalThis as { window?: unknown }).window = {
    localStorage: {
      getItem: (k: string) => data.get(k) ?? null,
      setItem: (k: string, v: string) => void data.set(k, v),
      removeItem: (k: string) => void data.delete(k),
    },
    setTimeout: globalThis.setTimeout,
    clearTimeout: globalThis.clearTimeout,
    addEventListener: () => {},
    removeEventListener: () => {},
  };
});

const calls: { key: string; action: string }[] = [];
let failOn = "";
vi.mock("../lib/api", () => ({
  ApiError: class extends Error {},
  api: async (url: string, opts: { body: { action: string } }) => {
    const key = decodeURIComponent(url.split("/")[3]);
    calls.push({ key, action: opts.body.action });
    if (key === failOn) throw new Error("refused");
    return {};
  },
}));

import { sessionState } from "../../tests/session-state";
import type { Session } from "../lib/types";
import { useAppStore } from "./app-store";
import { setSessionArchived } from "./session-actions";

const s = (key: string, opts: Partial<Session> = {}): Session => ({
  key,
  native: key.split("~")[1],
  provider: "p",
  project: "proj",
  workspace: "ws",
  title: key,
  status: "idle",
  agent: "",
  updated: 1,
  attention: { known: true, permissions: 0, questions: 0 },
  ...opts,
});

describe("setSessionArchived", () => {
  beforeEach(() => {
    calls.length = 0;
    failOn = "";
  });

  it("archives the sub-agents before their root and restores them after it", async () => {
    useAppStore.setState(sessionState([s("p~r"), s("p~c", { parentNative: "r" }), s("p~g", { parentNative: "c" }), s("p~x")]));
    expect(await setSessionArchived(useAppStore.getState().sessions[0], true)).toBe(true);
    expect(calls).toEqual([
      { key: "p~g", action: "archive" },
      { key: "p~c", action: "archive" },
      { key: "p~r", action: "archive" },
    ]);

    calls.length = 0;
    useAppStore.setState(sessionState([s("p~r", { archived: true }), s("p~c", { archived: true, parentNative: "r" }), s("p~x")]));
    expect(await setSessionArchived(useAppStore.getState().sessions[0], false)).toBe(true);
    expect(calls).toEqual([
      { key: "p~r", action: "restore" },
      { key: "p~c", action: "restore" },
    ]);
  });

  it("stops and reports failure when a sub-agent cannot be archived", async () => {
    useAppStore.setState(sessionState([s("p~r"), s("p~c", { parentNative: "r" })]));
    failOn = "p~c";
    expect(await setSessionArchived(useAppStore.getState().sessions[0], true)).toBe(false);
    expect(calls.map((c) => c.key)).toEqual(["p~c"]);
  });
});
