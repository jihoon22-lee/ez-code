import { describe, expect, test } from "vitest";
import { ApiError } from "../lib/api";
import { selectSessionStores } from "./session-storage";
import type { Session } from "../lib/types";
import { launchDraft, type DraftLaunch, type DraftLaunchDeps } from "./draft-launch";

const KEY = "oc~ses_1";

function serverRow(extra: Partial<Session> = {}): Session {
  return {
    key: KEY,
    native: "ses_1",
    provider: "oc",
    project: "p1",
    workspace: "w1",
    title: "서버가 붙인 이름",
    status: "idle",
    model: "demo/demo",
    agent: "build",
    updated: 1000,
    attention: { known: true, permissions: 0, questions: 0 },
    ...extra,
  };
}

const draft: DraftLaunch = {
  requestId: "a".repeat(32),
  project: "p1",
  workspace: "w1",
  provider: { id: "oc", epoch: "e1" },
  model: "demo/demo",
  agent: "build",
  variant: "",
  prompt: "첫 요청",
};

interface Control {
  /** The row the stream delivered before the create call answered. */
  streamed?: Session;
  /** The row a state read brings, when the stream has not delivered one. */
  inState?: Session;
  /** What the Daemon answers beside the key. */
  created?: { workspace?: string; queued?: boolean };
  submit?: () => Promise<void>;
  /** The bubble was already replaced by its message in the conversation. */
  delivered?: boolean;
}

function harness(control: Control = {}) {
  const store = new Map<string, Session>();
  const log: string[] = [];
  const upserts: Session[] = [];
  const toasts: { title: string; kind: string; detail?: string }[] = [];
  const held: Record<string, string> = {};
  const heldFor: Record<string, string | undefined> = {};
  const released = { count: 0 };
  const asked: Record<string, unknown>[] = [];
  const deps: DraftLaunchDeps = {
    request: (async (url: string, opts: { body: Record<string, unknown> }) => {
      if (url !== "/api/sessions") throw new Error("unexpected " + url);
      log.push("create");
      asked.push(opts.body);
      if (control.streamed) store.set(KEY, control.streamed);
      return { key: KEY, readOnlyReview: false, ...control.created };
    }) as DraftLaunchDeps["request"],
    session: (key) => store.get(key),
    generation: () => "g1",
    refreshState: async () => {
      log.push("state");
      if (control.inState) store.set(KEY, control.inState);
    },
    upsertSession: (row) => {
      upserts.push(row);
      store.set(row.key, { ...store.get(row.key), ...row });
    },
    beginPrompt: (sessionKey, prompt) => {
      log.push("bubble:" + prompt.text);
      return "pending-1";
    },
    submitPrompt: async (_key, target) => {
      log.push(`submit:${target.session.project}/${target.session.workspace}:${target.epoch}:${target.generation}`);
      await control.submit?.();
    },
    openSession: (key) => { log.push("open:" + key); },
    holdPrompt: (key, text, pending) => { held[key] = text; heldFor[key] = pending; },
    delivered: () => control.delivered ?? false,
    releaseDraft: () => { released.count++; },
    notify: (title, kind, detail) => { toasts.push({ title, kind, detail }); },
  };
  return { deps, store, log, upserts, toasts, held, heldFor, released, asked };
}

describe("launchDraft", () => {
  test("the row the Daemon already delivered is used as it is", async () => {
    const h = harness({ streamed: serverRow({ status: "idle", variant: "high" }) });
    expect(await launchDraft(h.deps, { ...draft, variant: "" })).toBe(KEY);
    // Nothing the page made up is written over the Daemon's row.
    expect(h.upserts).toEqual([]);
    expect(h.store.get(KEY)).toEqual(serverRow({ status: "idle", variant: "high" }));
    expect(h.log).toEqual(["create", "bubble:첫 요청", "open:" + KEY, "submit:p1/w1:e1:g1"]);
  });

  test("without a delivered row the state is read; the Daemon's row is the one shown", async () => {
    const h = harness({ inState: serverRow() });
    await launchDraft(h.deps, draft);
    expect(h.log.slice(0, 2)).toEqual(["create", "state"]);
    expect(h.upserts).toEqual([]);
    expect(h.store.get(KEY)?.title).toBe("서버가 붙인 이름");
  });

  test("a row that cannot be read yet shows only what the Daemon accepted, and is idle", async () => {
    const h = harness();
    await launchDraft(h.deps, { ...draft, variant: "high" });
    expect(h.upserts).toHaveLength(1);
    const row = h.upserts[0];
    expect(row).toMatchObject({ key: KEY, native: "ses_1", provider: "oc", project: "p1", workspace: "w1", model: "demo/demo", agent: "build", variant: "high" });
    // The run is the Daemon's to report.
    expect(row.status).toBe("idle");
    expect(h.store.get(KEY)?.status).toBe("idle");
  });

  test("such a row stands in the Worktree that was made for the session", async () => {
    const h = harness({ created: { workspace: "w-new" } });
    await launchDraft(h.deps, { ...draft, worktree: { branch: "feat/x" } });
    expect(h.upserts[0].workspace).toBe("w-new");
    expect(h.log.at(-1)).toBe("submit:p1/w-new:e1:g1");
  });

  test("a first prompt the Daemon refused leaves the session idle", async () => {
    const h = harness({ submit: async () => { throw new ApiError(409, "Provider 세대가 바뀌었습니다."); } });
    await launchDraft(h.deps, draft);
    expect(h.store.get(KEY)?.status).toBe("idle");
    expect(h.toasts).toEqual([{ title: "프롬프트 전송 실패", kind: "error", detail: "Provider 세대가 바뀌었습니다." }]);
    // The session is open with its failed bubble; the draft pane is done.
    expect(h.log).toContain("open:" + KEY);
  });

  test("everything that was chosen goes along with the one request that makes the session", async () => {
    const h = harness({ streamed: serverRow() });
    await launchDraft(h.deps, { ...draft, variant: "high", preset: "r1", worktree: { branch: "feat/x" } });
    expect(h.asked).toEqual([
      {
        requestId: "a".repeat(32), project: "p1", workspace: "w1", provider: "oc", model: "demo/demo", agent: "build",
        variant: "high", preset: "r1", worktree: { branch: "feat/x" }, text: "첫 요청", title: "첫 요청",
      },
    ]);
    // What was not chosen is not in it: an empty field means something else.
    const plain = harness({ streamed: serverRow() });
    await launchDraft(plain.deps, { ...draft, prompt: "" });
    expect(plain.asked).toEqual([
      { requestId: "a".repeat(32), project: "p1", workspace: "w1", provider: "oc", model: "demo/demo", agent: "build", title: "" },
    ]);
  });

  test("a first prompt that waits for the preparation is the Daemon's to send", async () => {
    const h = harness({ streamed: serverRow(), created: { queued: true } });
    await launchDraft(h.deps, draft);
    // Neither sent a second time nor shown as if it were on its way.
    expect(h.log).toEqual(["create", "open:" + KEY]);
    expect([h.released.count, h.held]).toEqual([1, {}]);
  });

  test("a first prompt that is too long for the queue is only sent from here", async () => {
    const h = harness({ streamed: serverRow() });
    const long = "a".repeat(48_001);
    await launchDraft(h.deps, { ...draft, prompt: long });
    expect("text" in h.asked[0]).toBe(false);
    expect(h.log).toEqual(["create", "bubble:" + long, "open:" + KEY, "submit:p1/w1:e1:g1"]);
  });

  test("a session that could not be created throws for the caller to report", async () => {
    const h = harness();
    h.deps.request = (async () => { throw new ApiError(400, "등록된 프로젝트를 선택하세요."); }) as DraftLaunchDeps["request"];
    await expect(launchDraft(h.deps, draft)).rejects.toThrow("등록된 프로젝트를 선택하세요.");
    expect(h.log).toEqual([]);
    expect(h.upserts).toEqual([]);
    // The text stays on the new-session screen for another try.
    expect(h.released.count).toBe(0);
  });

  test("a first prompt that could not be sent waits in the composer, linked to its failed bubble", async () => {
    const h = harness({ streamed: serverRow(), submit: async () => { throw new ApiError(0, "서버와 연결할 수 없습니다."); } });
    await launchDraft(h.deps, draft);
    // The bubble is memory only; the composer draft is what a reload keeps.
    expect(h.held).toEqual({ [KEY]: "첫 요청" });
    expect(h.heldFor).toEqual({ [KEY]: "pending-1" });
    expect(h.released.count).toBe(1);
  });

  test("a prompt whose answer was lost but whose message is in the conversation is not held", async () => {
    const h = harness({ streamed: serverRow(), delivered: true, submit: async () => { throw new ApiError(0, "서버와 연결할 수 없습니다."); } });
    await launchDraft(h.deps, draft);
    // Held, it would be sent a second time from the composer.
    expect(h.held).toEqual({});
    expect(h.toasts).toEqual([]);
    expect(h.released.count).toBe(1);
  });

  test("the new-session text is released only once the session holds the prompt", async () => {
    const sent = harness({ streamed: serverRow() });
    await launchDraft(sent.deps, draft);
    expect(sent.held).toEqual({});
    expect(sent.released.count).toBe(1);

    // "빈 세션 열기" sends nothing: what was typed stays where it was.
    const empty = harness({ streamed: serverRow() });
    await launchDraft(empty.deps, { ...draft, prompt: "" });
    expect(empty.released.count).toBe(0);
  });
});

describe("draft launch store", () => {
  const scope = "c".repeat(64);
  const select = (storageScope: string) => selectSessionStores([{ id: "oc", storageScope }]);

  test("names the target store when it creates the session, and in a fallback row", async () => {
    const h = harness();
    const request = h.deps.request;
    const owners: (string | undefined)[] = [];
    h.deps.request = (url, opts) => {
      owners.push(opts?.sessionStore);
      return request(url, opts);
    };
    select(scope);
    try {
      await launchDraft(h.deps, { ...draft, provider: { ...draft.provider, storageScope: scope }, variant: "high" });
      expect(owners).toEqual([scope]);
      expect(h.upserts[0].storageScope).toBe(scope);
    } finally {
      select("");
    }
  });

  test.each(["create", "refresh"])("does not send the first prompt after a store change during %s", async (point) => {
    const h = harness();
    const request = h.deps.request;
    if (point === "create") h.deps.request = (url, opts) => {
      select(scope);
      return request(url, opts);
    };
    if (point === "refresh") h.deps.refreshState = async () => { select(scope); };
    try {
      await expect(launchDraft(h.deps, { ...draft, variant: "high" })).rejects.toMatchObject({ code: "session-store-changed" });
      expect(h.released.count).toBe(0);
      expect(h.held).toEqual({});
      expect(h.log.some((entry) => /^(open|submit|bubble):/.test(entry))).toBe(false);
      expect(h.upserts).toHaveLength(0);
    } finally {
      select("");
    }
  });
});
