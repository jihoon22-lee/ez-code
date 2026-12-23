// Both ways a session ends for the page (the Daemon's removal, a state that
// proves it gone) clean everything the page keeps for it.
import { afterEach, describe, expect, it } from "vitest";
import type { Session } from "../lib/types";
import { getCachedSessionDetail, setCachedSessionDetail, useAppStore } from "./app-store";
import { selectSessionStores } from "./session-storage";
import { attentionDraftKey, readAttentionDraft, writeAttentionDraft } from "./attention-drafts";
import { readMemory, writeMemory } from "./composer-memory";
import { hasApprovals, rememberApproval } from "./boundary-transfers";
import { beginPrompt, getPendingPrompts } from "./pending-prompts";
import { progressArrived, useProgressStore } from "./progress";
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
  progressArrived(key, { state: "working", started: 1 });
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
    progress: key in useProgressStore.getState().summaries || key in useProgressStore.getState().places,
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

  it("isolates in-memory queues, answers and pending prompts when browser storage is unavailable", () => {
    const key = "pv~a";
    const req = { session: key, kind: "question" as const, id: "q1" };
    keep(key);
    try {
      selectSessionStores([{ id: "pv", storageScope: "f".repeat(64) }]);
      expect(unsettledAdds.list(key)).toEqual([]);
      expect(getPendingPrompts(key).pending).toEqual([]);
      expect(readAttentionDraft(attentionDraftKey(req))).toBeNull();
      expect(readMemory(key).references).toEqual([]);
      expect(getCachedSessionDetail(key)).toBeUndefined();
      expect(hasApprovals(key)).toBe(false);
      expect(held(key).progress).toBe(false);
      unsettledAdds.add(key, { id: "different", text: "다른 저장소", at: 2 });
      sessionRemoved(key);
    } finally {
      selectSessionStores([{ id: "pv" }]);
    }
    // The original store has not listed yet. The other store's removal
    // event is not proof that this key has disappeared here.
    expect(sessionsListed([], ["pv"])(key)).toBe(true);
    expect(unsettledAdds.list(key)).toMatchObject([{ text: "대기" }]);
    expect(getPendingPrompts(key).pending).toMatchObject([{ text: "안녕" }]);
    expect(readAttentionDraft(attentionDraftKey(req))).not.toBeNull();
    expect(readMemory(key).references[0].value).toBe("a.txt");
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
