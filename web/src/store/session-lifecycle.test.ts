// Both ways a session ends for the page (the Daemon's removal, a state that
// proves it gone) clean everything the page keeps for it.
import { afterEach, describe, expect, it } from "vitest";
import type { Session } from "../lib/types";
import { getCachedSessionDetail, setCachedSessionDetail, useAppStore } from "./app-store";
import { readAttentionDraft, writeAttentionDraft } from "./attention-drafts";
import { readMemory, writeMemory } from "./composer-memory";
import { hasApprovals, rememberApproval } from "./boundary-transfers";
import { beginPrompt, getPendingPrompts } from "./pending-prompts";
import { forgetRemovedSessions } from "./removed-sessions";
import { keepsSessionState, sessionKeptStates, sessionRemoved, sessionsListed } from "./session-lifecycle";
import { unsettledAdds } from "./unsettled-queue";

const row = (key: string): Session => {
  const [provider, native] = key.split("~");
  return { key, project: "p1", workspace: "ws1", provider, native, title: native, status: "idle", updated: 1, attention: { permissions: 0, questions: 0, known: true } } as Session;
};
const providers = [{ id: "pv" }, { id: "slow" }] as never;

/** Puts something into every store for one session. */
function keep(key: string) {
  setCachedSessionDetail(key, { messages: [] });
  beginPrompt(key, { text: "안녕", payload: { text: "안녕", attachments: [], references: [] }, parts: [], steer: false, command: false, baselineUserIds: [] });
  unsettledAdds.add(key, { id: `add-${key}`, text: "대기", at: 1 });
  writeMemory(key, { references: [{ kind: "file", value: "a.txt" }] });
  writeAttentionDraft(`${key}|question|q1`, { values: {} } as never);
  rememberApproval({ id: `bt_${key}`, session: key, kind: "file", value: "b.txt", sourceWorkspace: "wsB" });
}

/** What is still kept for a session, by store name. */
function held(key: string): Record<string, boolean> {
  return {
    "session detail cache": getCachedSessionDetail(key) !== undefined,
    "pending prompts": getPendingPrompts(key).pending.length > 0,
    "unsettled queue adds": unsettledAdds.list(key).length > 0,
    "composer memory": readMemory(key).references.length > 0,
    "attention answer drafts": readAttentionDraft(`${key}|question|q1`) !== null,
    "boundary approvals": hasApprovals(key),
  };
}

const all = (value: boolean) => Object.fromEntries(sessionKeptStates().map((name) => [name, value]));

const used = ["pv~a", "pv~b", "pv~ab", "slow~c"];

afterEach(() => {
  for (const key of [...used, ...useAppStore.getState().sessions.map((s) => s.key)]) useAppStore.getState().removeSessionLocal(key);
  // The next case starts without a removal on record.
  forgetRemovedSessions(used);
});

describe("what the page keeps per session", () => {
  it("is all accounted for here: a store added to the list needs a line in `keep` and `held`", () => {
    expect(sessionKeptStates().sort()).toEqual(Object.keys(held("pv~a")).sort());
  });

  it("goes when the Daemon reports the session removed, and only that session's", () => {
    keep("pv~a");
    keep("pv~ab");
    expect(held("pv~a")).toEqual(all(true));
    useAppStore.getState().removeSessionLocal("pv~a");
    expect(held("pv~a")).toEqual(all(false));
    expect(held("pv~ab")).toEqual(all(true));
  });

  it("goes when a state proves the session gone, except what is not kept by a list", () => {
    keep("pv~a");
    keep("pv~b");
    keep("slow~c");
    // "pv" lists without pv~b; "slow" has not listed yet.
    useAppStore.getState().applySnapshot({ generation: "g", projects: [], providers, sessions: [row("pv~a")] });
    expect(held("pv~a")).toEqual(all(true));
    expect(held("slow~c")).toEqual(all(true));
    expect(held("pv~b")).toEqual({ ...all(false), "attention answer drafts": true });
  });

  it("is cleaned for a store registered later too", () => {
    const mine = new Set(["pv~a", "pv~b"]);
    const off = keepsSessionState({ name: "test", drop: (key) => void mine.delete(key), sessions: () => mine });
    try {
      sessionsListed(["pv~a"], ["pv"]);
      expect([...mine]).toEqual(["pv~a"]);
      sessionRemoved("pv~a");
      expect([...mine]).toEqual([]);
    } finally {
      off();
    }
  });
});
