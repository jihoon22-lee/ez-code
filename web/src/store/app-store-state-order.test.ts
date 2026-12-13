// An answer to GET /api/state lands among the stream's reports. These cases
// hold a read back, let the stream (or the page) change something, and then
// let the answer land.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Session, StateSnapshot } from "../lib/types";
import { useAppStore } from "./app-store";
import { beginPrompt, getPendingPrompts } from "./pending-prompts";
import { wasSessionRemoved } from "./removed-sessions";

const row = (key: string, patch: Partial<Session> = {}): Session => {
  const [provider, native] = key.split("~");
  return { key, project: "p1", workspace: "ws1", provider, native, title: native, status: "idle", updated: 1, attention: { permissions: 0, questions: 0, known: true }, ...patch } as Session;
};
const providers = [{ id: "pv" }] as never;
const state = (sessions: Session[]): StateSnapshot => ({ generation: "g", projects: [], providers, sessions });
const settle = async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); };
const keys = () => useAppStore.getState().sessions.map((s) => s.key);

/** State reads that answer only when told to, in any order. */
function heldReads() {
  const waiting: ((answer: StateSnapshot | "fail") => void)[] = [];
  vi.stubGlobal("fetch", vi.fn((url: string) => {
    if (url !== "/api/state") return Promise.resolve(new Response("{}", { status: 200, headers: { "content-type": "application/json" } }));
    return new Promise<Response>((resolve, reject) => {
      waiting.push((answer) =>
        answer === "fail"
          ? reject(new TypeError("network"))
          : resolve(new Response(JSON.stringify(answer), { status: 200, headers: { "content-type": "application/json" } })),
      );
    });
  }));
  return {
    answer: async (index: number, answer: StateSnapshot | "fail") => {
      waiting[index](answer);
      await settle();
    },
  };
}

beforeEach(() => {
  useAppStore.getState().applySnapshot(state([row("pv~old")]));
});

afterEach(() => {
  vi.unstubAllGlobals();
  for (const key of keys()) useAppStore.getState().removeSessionLocal(key);
});

describe("a state answer that lands after the stream moved on", () => {
  it("keeps a session the stream reported meanwhile, and what was typed for it", async () => {
    const reads = heldReads();
    const done = useAppStore.getState().refreshState();
    useAppStore.getState().upsertSession(row("pv~new", { updated: 5 }));
    beginPrompt("pv~new", { text: "안녕", payload: { text: "안녕", attachments: [], references: [] }, parts: [], steer: false, command: false, baselineUserIds: [] });
    // The picture was taken before the session existed: its Provider lists without it.
    await reads.answer(0, state([row("pv~old")]));
    await done;
    expect(keys()).toEqual(["pv~new", "pv~old"]);
    expect(getPendingPrompts("pv~new").pending).toHaveLength(1);
  });

  it("does not bring back a session removed meanwhile, nor forget that it was removed", async () => {
    const reads = heldReads();
    useAppStore.getState().upsertSession(row("pv~gone"));
    const done = useAppStore.getState().refreshState();
    useAppStore.getState().removeSessionLocal("pv~gone");
    await reads.answer(0, state([row("pv~gone"), row("pv~old")]));
    await done;
    expect(keys()).toEqual(["pv~old"]);
    expect(wasSessionRemoved("pv~gone")).toBe(true);
  });

  it("does not set a run going again that the stream reported ended", async () => {
    const reads = heldReads();
    useAppStore.getState().upsertSession(row("pv~old", { status: "running", updated: 2 }));
    const done = useAppStore.getState().refreshState();
    useAppStore.getState().upsertSession(row("pv~old", { status: "idle", updated: 3 }));
    await reads.answer(0, state([row("pv~old", { status: "running", updated: 2 })]));
    await done;
    expect(useAppStore.getState().sessionsByKey["pv~old"].status).toBe("idle");
  });

  it("still takes everything else from the answer", async () => {
    const reads = heldReads();
    const done = useAppStore.getState().refreshState();
    useAppStore.getState().upsertSession(row("pv~new", { updated: 5 }));
    await reads.answer(0, { ...state([row("pv~old", { title: "renamed" }), row("pv~other")]), generation: "g2", features: ["x"] });
    await done;
    expect(keys().sort()).toEqual(["pv~new", "pv~old", "pv~other"]);
    expect(useAppStore.getState().sessionsByKey["pv~old"].title).toBe("renamed");
    expect(useAppStore.getState().generation).toBe("g2");
    expect(useAppStore.getState().features).toEqual(["x"]);
  });

  it("is left out when the stream sent a whole snapshot meanwhile", async () => {
    const reads = heldReads();
    const done = useAppStore.getState().refreshState();
    useAppStore.getState().applySnapshot(state([row("pv~old"), row("pv~later")]));
    await reads.answer(0, state([row("pv~old")]));
    await done;
    expect(keys().sort()).toEqual(["pv~later", "pv~old"]);
  });

  it("is left out when a later read's answer was applied first, and applied when it is the later one", async () => {
    const reads = heldReads();
    const first = useAppStore.getState().refreshState();
    const second = useAppStore.getState().refreshState();
    await reads.answer(1, state([row("pv~old"), row("pv~second")]));
    await reads.answer(0, state([row("pv~old")]));
    await Promise.all([first, second]);
    expect(keys().sort()).toEqual(["pv~old", "pv~second"]);

    const third = useAppStore.getState().refreshState();
    const fourth = useAppStore.getState().refreshState();
    await reads.answer(2, state([row("pv~old"), row("pv~third")]));
    await reads.answer(3, state([row("pv~old"), row("pv~fourth")]));
    await Promise.all([third, fourth]);
    expect(keys().sort()).toEqual(["pv~fourth", "pv~old"]);
  });

  it("is applied whole when the stream said nothing, also after a failed read", async () => {
    const reads = heldReads();
    const failed = useAppStore.getState().refreshState();
    useAppStore.getState().upsertSession(row("pv~during-failed"));
    await reads.answer(0, "fail");
    await failed;
    const done = useAppStore.getState().refreshState();
    await reads.answer(1, state([row("pv~only")]));
    await done;
    expect(keys()).toEqual(["pv~only"]);
  });
});
