// Two browsers and a Daemon, stood up without storage or a network: what one
// device's user does, and what the other then holds.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import {
  createSharedSync,
  DRAFT_UPLOAD_MS,
  UNSENT_UPLOAD_MS,
  UPLOAD_RETRY_MS,
  type SharedAnswer,
  type SharedChange,
  type SharedSyncDeps,
} from "./shared-sync-engine";

/** The Daemon's side, by the rules of its routes: one growing revision, cleared values kept as rows. */
function daemon() {
  let revision = 100;
  const drafts = new Map<string, { text: string; revision: number }>();
  const pins = new Map<string, { pinned: boolean; revision: number }>();
  // A listener gets the event's frame as a shared-state-v2 Daemon sends it.
  const listeners = new Set<(frame: SharedChange) => void>();
  const state = { down: false as boolean | ApiError, writes: 0, leaving: [] as boolean[], reads: 0, sessionReads: 0 };
  const check = () => {
    if (state.down === true) throw new ApiError(0, "서버와 연결할 수 없습니다.");
    if (state.down) throw state.down;
  };
  const changed = (frame: SharedChange) => {
    for (const fn of [...listeners]) fn(frame);
  };
  const draftFrame = (session: string, text: string, rev: number): SharedChange =>
    text ? { kind: "draft", session, revision: rev } : { kind: "draft", session, revision: rev, cleared: true };
  return {
    state,
    drafts,
    pins,
    onChange(fn: (frame: SharedChange) => void) {
      listeners.add(fn);
    },
    snapshot(): SharedAnswer {
      return {
        drafts: [...drafts].map(([session, row]) => ({ session, ...row })),
        pins: [...pins].map(([session, row]) => ({ session, ...row })),
      };
    },
    async read(): Promise<SharedAnswer> {
      check();
      state.reads += 1;
      return this.snapshot();
    },
    async readSession(session: string): Promise<SharedAnswer> {
      check();
      state.sessionReads += 1;
      const all = this.snapshot();
      return { drafts: all.drafts?.filter((r) => r.session === session), pins: all.pins?.filter((r) => r.session === session) };
    },
    /** A prompt sent with clearDraft was taken: the draft row is emptied. */
    promptTaken(session: string): number {
      drafts.set(session, { text: "", revision: ++revision });
      changed(draftFrame(session, "", revision));
      return revision;
    },
    async writeDraft(session: string, text: string, ifAbsent: boolean) {
      check();
      state.writes += 1;
      const held = drafts.get(session);
      if (ifAbsent && held) return { revision: held.revision, taken: false };
      drafts.set(session, { text, revision: ++revision });
      changed(draftFrame(session, text, revision));
      return { revision, taken: true };
    },
    async writePin(session: string, pinned: boolean, ifAbsent: boolean) {
      check();
      state.writes += 1;
      const held = pins.get(session);
      if (ifAbsent && held) return { revision: held.revision, taken: false };
      pins.set(session, { pinned, revision: ++revision });
      changed({ kind: "pin", session, revision, pinned });
      return { revision, taken: true };
    },
  };
}

type Daemon = ReturnType<typeof daemon>;

/** What the pages of one browser share: its storage. */
function browser() {
  return { drafts: {} as Record<string, string>, pins: {} as Record<string, boolean>, books: null as unknown };
}

/** One page of a browser: its drafts and pins, its remembered books, and the sync that runs for it. */
function device(
  server: Daemon,
  options: {
    enabled?: () => boolean;
    read?: () => Promise<SharedAnswer>;
    storage?: ReturnType<typeof browser>;
    known?: (session: string) => boolean;
    onAdopt?: () => void;
    /** A shared-state-v2 Daemon: events carry rows, one session can be read. */
    v2?: boolean;
  } = {},
) {
  const storage = options.storage ?? browser();
  const { drafts, pins } = storage;
  const withheld = new Set<string>();
  const deps: SharedSyncDeps = {
    enabled: options.enabled ?? (() => true),
    read: options.read ?? (() => server.read()),
    writeDraft: (session, text, ifAbsent, leaving) => {
      server.state.leaving.push(leaving);
      return server.writeDraft(session, text, ifAbsent);
    },
    writePin: (session, pinned, ifAbsent) => server.writePin(session, pinned, ifAbsent),
    drafts: () => drafts,
    pins: () => pins,
    adoptDrafts(changes) {
      for (const [key, text] of changes) {
        if (text) drafts[key] = text;
        else delete drafts[key];
      }
      options.onAdopt?.();
    },
    adoptPins(changes) {
      for (const [key, on] of changes) {
        if (on) pins[key] = true;
        else delete pins[key];
      }
    },
    withheld: (session) => withheld.has(session),
    known: options.known ?? (() => true),
    loadBooks: () => storage.books,
    saveBooks: (next) => {
      storage.books = JSON.parse(JSON.stringify(next));
    },
    setTimer: (fn, ms) => setTimeout(fn, ms),
    clearTimer: (id) => clearTimeout(id as ReturnType<typeof setTimeout>),
    ...(options.v2 ? { rows: () => true, readSession: (session: string) => server.readSession(session) } : {}),
  };
  const sync = createSharedSync(deps);
  // The stream tells every connected browser that something changed.
  if (options.v2) server.onChange((frame) => void sync.changed(frame));
  else server.onChange(() => void sync.sync());
  return {
    drafts,
    pins,
    withheld,
    sync,
    type(session: string, text: string) {
      if (text) drafts[session] = text;
      else delete drafts[session];
      sync.edited("drafts", session, text === "");
    },
    pin(session: string, on: boolean) {
      if (on) pins[session] = true;
      else delete pins[session];
      sync.edited("pins", session);
    },
  };
}

const settle = async (ms = 0) => {
  await vi.advanceTimersByTimeAsync(ms);
  await vi.advanceTimersByTimeAsync(0);
};

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe("a draft on two devices", () => {
  it("typed on one appears on the other after a pause, not per key press", async () => {
    const server = daemon();
    const desk = device(server);
    const phone = device(server);
    desk.type("pv~a", "테");
    desk.type("pv~a", "테스트");
    desk.type("pv~a", "테스트를 실행해 줘");
    await settle(DRAFT_UPLOAD_MS - 1);
    expect(server.state.writes).toBe(0);
    await settle(1);
    expect(server.state.writes).toBe(1);
    expect(phone.drafts).toEqual({ "pv~a": "테스트를 실행해 줘" });
  });

  it("sent on one is emptied on the other", async () => {
    const server = daemon();
    const desk = device(server);
    const phone = device(server);
    desk.type("pv~a", "보낼 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(phone.drafts).toEqual({ "pv~a": "보낼 글" });
    phone.type("pv~a", ""); // sent from the phone: the composer is cleared
    // Without the pause typing gets: the desktop must not still offer the text for a second send.
    await settle();
    expect(desk.drafts).toEqual({});
    expect(server.drafts.get("pv~a")?.text).toBe("");
  });

  it("does not come back from an answer read before it was sent", async () => {
    const server = daemon();
    let stale: SharedAnswer | null = null;
    let useStale = false;
    const desk = device(server, { read: async () => (useStale && stale ? stale : server.read()) });
    desk.type("pv~a", "보낼 글");
    await settle(DRAFT_UPLOAD_MS);
    stale = server.snapshot(); // read while the text was still a draft
    desk.type("pv~a", "");
    await settle(DRAFT_UPLOAD_MS);
    expect(desk.drafts).toEqual({});
    useStale = true;
    await desk.sync.sync();
    expect(desk.drafts).toEqual({});
  });

  it("being typed here is not replaced by what arrives meanwhile, and what is typed here wins", async () => {
    const server = daemon();
    const desk = device(server);
    const phone = device(server);
    phone.type("pv~a", "폰에서 쓴 글");
    desk.type("pv~a", "책상에서 쓰는 중");
    await settle(DRAFT_UPLOAD_MS);
    expect(desk.drafts).toEqual({ "pv~a": "책상에서 쓰는 중" });
    // Both sent; the later upload is what both hold in the end.
    expect(phone.drafts["pv~a"]).toBe(server.drafts.get("pv~a")?.text);
    expect(desk.drafts["pv~a"]).toBe(server.drafts.get("pv~a")?.text);
  });

  it("changed again while its upload was out is sent again, one write at a time", async () => {
    const server = daemon();
    const original = server.writeDraft.bind(server);
    let release: () => void = () => undefined;
    let held = true;
    server.writeDraft = async (session, text, ifAbsent) => {
      if (held) {
        held = false;
        await new Promise<void>((resolve) => (release = resolve));
      }
      return original(session, text, ifAbsent);
    };
    const desk = device(server);
    desk.type("pv~a", "첫 문장");
    await settle(DRAFT_UPLOAD_MS);
    desk.type("pv~a", "첫 문장과 둘째 문장");
    await settle(DRAFT_UPLOAD_MS);
    expect(server.state.writes).toBe(0);
    release();
    await settle();
    expect(server.state.writes).toBe(2);
    expect(server.drafts.get("pv~a")?.text).toBe("첫 문장과 둘째 문장");
  });

  it("typed while the Daemon cannot be reached stays here and goes out when it can", async () => {
    const server = daemon();
    const desk = device(server);
    const phone = device(server);
    server.state.down = true;
    desk.type("pv~a", "연결이 없을 때 쓴 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(desk.drafts).toEqual({ "pv~a": "연결이 없을 때 쓴 글" });
    server.state.down = false;
    await settle(UPLOAD_RETRY_MS[0]);
    expect(phone.drafts).toEqual({ "pv~a": "연결이 없을 때 쓴 글" });
  });

  it("held back by an update or a store that cannot be written is tried again, like no answer", async () => {
    const server = daemon();
    const desk = device(server);
    server.state.down = new ApiError(503, "Daemon 업데이트 중입니다.", undefined, "update-held");
    desk.type("pv~a", "업데이트 중에 쓴 글");
    await settle(DRAFT_UPLOAD_MS);
    server.state.down = false;
    await settle(UPLOAD_RETRY_MS[0]);
    expect(server.drafts.get("pv~a")?.text).toBe("업데이트 중에 쓴 글");
  });

  it("the Daemon refuses stays here and is not sent again until it changes", async () => {
    const server = daemon();
    const desk = device(server);
    server.state.down = new ApiError(404, "세션을 찾을 수 없습니다.");
    desk.type("pv~gone", "모르는 세션의 글");
    await settle(DRAFT_UPLOAD_MS + UPLOAD_RETRY_MS.reduce((a, b) => a + b, 0));
    server.state.down = false;
    await desk.sync.sync();
    await settle();
    // Not dirty any more, and the Daemon holds nothing for it: offered once, as any draft it has not got.
    expect(desk.drafts).toEqual({ "pv~gone": "모르는 세션의 글" });
  });

  it("left unsent by a browser that was closed goes out from the next one that opens", async () => {
    const server = daemon();
    const desk = device(server);
    desk.type("pv~a", "닫기 직전에 쓴 글");
    desk.sync.stop(); // the page went away before the pause was over
    expect(server.state.writes).toBe(0);
    await desk.sync.sync(); // the next load reads, and finds its own edit still unsent
    await settle(UNSENT_UPLOAD_MS);
    expect(server.drafts.get("pv~a")?.text).toBe("닫기 직전에 쓴 글");
  });

  it("is sent at once when the page goes away, as a request that may outlive it", async () => {
    const server = daemon();
    const desk = device(server);
    desk.type("pv~b", "먼저 쓴 글");
    await settle(DRAFT_UPLOAD_MS);
    desk.type("pv~a", "닫기 직전에 쓴 글");
    desk.sync.flush();
    await settle();
    expect(server.drafts.get("pv~a")?.text).toBe("닫기 직전에 쓴 글");
    expect(server.state.leaving).toEqual([false, true]);
  });

  it("refused because the sign-in ran out stays unsent, and goes out after the next sync", async () => {
    const server = daemon();
    const desk = device(server);
    server.state.down = new ApiError(401, "로그인이 필요합니다.");
    desk.type("pv~a", "로그인이 끊긴 동안 쓴 글");
    await settle(DRAFT_UPLOAD_MS + 120_000);
    server.state.down = false;
    await desk.sync.sync();
    await settle(UNSENT_UPLOAD_MS);
    expect(server.drafts.get("pv~a")?.text).toBe("로그인이 끊긴 동안 쓴 글");
  });
});

describe("the first time a browser meets the Daemon's copy", () => {
  it("keeps what it held, takes what it did not have, and offers what the Daemon did not have", async () => {
    const server = daemon();
    const phone = device(server);
    phone.type("pv~both", "폰의 글");
    phone.type("pv~phone", "폰에만 있는 글");
    await settle(DRAFT_UPLOAD_MS);

    const desk = device(server, { enabled: () => connected });
    let connected = false;
    // Typed before this browser could share anything (an older Daemon): noted, not sent.
    desk.drafts["pv~both"] = "책상의 글";
    desk.drafts["pv~desk"] = "책상에만 있는 글";
    connected = true;
    await desk.sync.sync();
    await settle();
    expect(desk.drafts).toEqual({ "pv~both": "책상의 글", "pv~desk": "책상에만 있는 글", "pv~phone": "폰에만 있는 글" });
    expect(phone.drafts).toEqual({ "pv~both": "폰의 글", "pv~phone": "폰에만 있는 글", "pv~desk": "책상에만 있는 글" });
    // The next edit on either side decides.
    phone.type("pv~both", "폰에서 고친 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(desk.drafts["pv~both"]).toBe("폰에서 고친 글");
  });

  it("does nothing at all while there is nothing to talk to, and sends the edits made meanwhile once there is", async () => {
    const server = daemon();
    let connected = false;
    const desk = device(server, { enabled: () => connected });
    desk.type("pv~a", "기능이 없는 Daemon에서 쓴 글");
    await desk.sync.sync();
    await settle(DRAFT_UPLOAD_MS * 4);
    expect(server.state.writes).toBe(0);
    connected = true;
    await desk.sync.sync();
    await settle(UNSENT_UPLOAD_MS);
    expect(server.drafts.get("pv~a")?.text).toBe("기능이 없는 Daemon에서 쓴 글");
  });
});

describe("what does not leave the browser", () => {
  it("a draft that is the text of a prompt whose send failed, until the user changes it", async () => {
    const server = daemon();
    const desk = device(server);
    const phone = device(server);
    desk.type("pv~a", "보낸 요청");
    await settle(DRAFT_UPLOAD_MS);
    // Sent: cleared. The send fails with its outcome unknown and the text comes back into the composer.
    desk.type("pv~a", "");
    await settle(DRAFT_UPLOAD_MS);
    desk.withheld.add("pv~a");
    desk.type("pv~a", "보낸 요청");
    await settle(DRAFT_UPLOAD_MS * 3);
    // The phone must not offer the same text for a second send under a new request.
    expect(phone.drafts).toEqual({});
    await desk.sync.sync();
    await settle(UNSENT_UPLOAD_MS * 2);
    expect(desk.drafts).toEqual({ "pv~a": "보낸 요청" });
    expect(phone.drafts).toEqual({});
    desk.withheld.delete("pv~a");
    desk.type("pv~a", "고쳐서 다시 쓰는 요청");
    await settle(DRAFT_UPLOAD_MS);
    expect(phone.drafts).toEqual({ "pv~a": "고쳐서 다시 쓰는 요청" });
  });

  it("and the text as it was typed before the send is taken off the other device when the send fails at once", async () => {
    const server = daemon();
    const desk = device(server);
    const phone = device(server);
    desk.type("pv~a", "보낸 요청");
    await settle(DRAFT_UPLOAD_MS);
    expect(phone.drafts).toEqual({ "pv~a": "보낸 요청" });
    // Sent and failed within the pause: the Daemon never heard of the clearing.
    desk.type("pv~a", "");
    desk.withheld.add("pv~a");
    desk.type("pv~a", "보낸 요청");
    await settle(DRAFT_UPLOAD_MS);
    expect(server.drafts.get("pv~a")?.text).toBe("");
    expect(phone.drafts).toEqual({});
    expect(desk.drafts).toEqual({ "pv~a": "보낸 요청" });
    // Held back no longer (the failed bubble was discarded) without an edit: the next sync sends it.
    desk.withheld.delete("pv~a");
    await desk.sync.sync();
    await settle(UNSENT_UPLOAD_MS);
    expect(phone.drafts).toEqual({ "pv~a": "보낸 요청" });
  });

  it("a withheld draft is not sent over and over while it waits", async () => {
    const server = daemon();
    const desk = device(server);
    desk.withheld.add("pv~a");
    desk.type("pv~a", "보낸 요청");
    await settle(DRAFT_UPLOAD_MS);
    const writes = server.state.writes;
    for (let i = 0; i < 5; i++) {
      await desk.sync.sync();
      await settle(UNSENT_UPLOAD_MS);
    }
    expect(server.state.writes).toBe(writes);
  });

  it("anything for a session the page does not list, until it does", async () => {
    const server = daemon();
    const listed = new Set<string>();
    const desk = device(server, { known: (session) => listed.has(session) });
    desk.drafts["pv~old"] = "등록을 해제한 Project의 세션에 남은 글";
    desk.type("pv~a", "아직 목록에 없는 세션의 글");
    desk.pin("pv~a", true);
    await settle(DRAFT_UPLOAD_MS);
    await desk.sync.sync();
    await settle(UNSENT_UPLOAD_MS);
    expect(server.state.writes).toBe(0);
    expect(desk.sync.waiting()).toBe(true);
    listed.add("pv~a");
    await desk.sync.sync();
    await settle(UNSENT_UPLOAD_MS);
    expect(server.drafts.get("pv~a")?.text).toBe("아직 목록에 없는 세션의 글");
    expect(server.pins.get("pv~a")?.pinned).toBe(true);
    expect(server.drafts.has("pv~old")).toBe(false);
  });

  it("the new-session draft of a Project", async () => {
    const server = daemon();
    const desk = device(server);
    desk.type("new-session:project-1", "새 세션에 쓸 글");
    await settle(DRAFT_UPLOAD_MS * 2);
    await desk.sync.sync();
    await settle();
    expect(server.state.writes).toBe(0);
  });
});

describe("an offer", () => {
  it("is never of an empty value: a draft that left this page while others arrived is not offered as cleared", async () => {
    const server = daemon();
    const phone = device(server);
    phone.type("pv~c", "폰에서 쓴 글");
    phone.pin("pv~c", true);
    await settle(DRAFT_UPLOAD_MS);
    const storage = browser();
    storage.drafts["pv~a"] = "곧 밀려날 글";
    storage.pins["pv~b"] = true;
    // Taking over what arrived pushes out what was held (as a store with a limit would).
    const desk = device(server, {
      storage,
      onAdopt: () => {
        delete storage.drafts["pv~a"];
        delete storage.pins["pv~b"];
      },
    });
    await desk.sync.sync();
    await settle(UNSENT_UPLOAD_MS);
    expect(server.drafts.has("pv~a")).toBe(false);
    expect(server.pins.has("pv~b")).toBe(false);
    expect(phone.drafts).toEqual({ "pv~c": "폰에서 쓴 글" });
  });
});

describe("pins on two devices", () => {
  it("pinned on one is pinned on the other at once, and unpinned likewise", async () => {
    const server = daemon();
    const desk = device(server);
    const phone = device(server);
    desk.pin("pv~a", true);
    await settle();
    expect(phone.pins).toEqual({ "pv~a": true });
    phone.pin("pv~a", false);
    await settle();
    expect(desk.pins).toEqual({});
  });

  it("made before the two were connected are kept on both and shared", async () => {
    const server = daemon();
    const phone = device(server);
    phone.pin("pv~phone", true);
    await settle();
    const desk = device(server);
    desk.pins["pv~desk"] = true;
    await desk.sync.sync();
    await settle();
    expect(desk.pins).toEqual({ "pv~desk": true, "pv~phone": true });
    expect(phone.pins).toEqual({ "pv~phone": true, "pv~desk": true });
  });
});

describe("two pages of one browser", () => {
  it("send an edit once: the page that made it, not the one that finds it unsent", async () => {
    const server = daemon();
    const storage = browser();
    const first = device(server, { storage });
    device(server, { storage });
    const phone = device(server);
    first.type("pv~a", "한 탭에서 쓴 글");
    // Something else changes meanwhile: every page reads, and the other page finds the edit unsent.
    phone.pin("pv~b", true);
    await settle(DRAFT_UPLOAD_MS + UNSENT_UPLOAD_MS * 2);
    expect(server.drafts.get("pv~a")?.text).toBe("한 탭에서 쓴 글");
    // One write for the draft, one for the phone's pin.
    expect(server.state.writes).toBe(2);
  });

  it("the other sends what a closed page left unsent", async () => {
    const server = daemon();
    const storage = browser();
    const first = device(server, { storage });
    const second = device(server, { storage });
    first.type("pv~a", "닫힌 탭에서 쓴 글");
    first.sync.stop();
    await second.sync.sync();
    await settle(UNSENT_UPLOAD_MS);
    expect(server.drafts.get("pv~a")?.text).toBe("닫힌 탭에서 쓴 글");
    expect(server.state.writes).toBe(1);
  });
});

describe("a session that is gone", () => {
  it("leaves nothing remembered", async () => {
    const server = daemon();
    const storage = browser();
    const desk = device(server, { storage });
    desk.type("pv~a", "글");
    desk.pin("pv~a", true);
    desk.pin("pv~b", true);
    await settle(DRAFT_UPLOAD_MS);
    expect(desk.sync.sessions().sort()).toEqual(["pv~a", "pv~b"]);
    desk.type("pv~a", "보내기 전에 지워진 세션의 글");
    desk.sync.forget("pv~a");
    await settle(DRAFT_UPLOAD_MS * 2);
    expect(desk.sync.sessions()).toEqual(["pv~b"]);
    expect(server.drafts.get("pv~a")?.text).toBe("글");
  });
});

describe("a Daemon whose events carry the rows (shared-state-v2)", () => {
  it("takes a pin over as the event comes, and reads only the session of a draft with text", async () => {
    const server = daemon();
    const desk = device(server, { v2: true });
    const phone = device(server, { v2: true });
    await desk.sync.sync();
    await phone.sync.sync();
    server.state.reads = 0;
    phone.pin("pv~a", true);
    await settle();
    expect(desk.pins).toEqual({ "pv~a": true });
    expect(server.state.reads + server.state.sessionReads).toBe(0);
    desk.type("pv~b", "책상에서 쓴 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(phone.drafts).toEqual({ "pv~b": "책상에서 쓴 글" });
    // The phone read that one session; the desktop, whose own write it was, nothing.
    expect(server.state.sessionReads).toBe(1);
    expect(server.state.reads).toBe(0);
  });

  it("clears a sent draft everywhere with the prompt, and no request of its own", async () => {
    const server = daemon();
    const desk = device(server, { v2: true });
    const phone = device(server, { v2: true });
    desk.type("pv~a", "보낼 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(phone.drafts).toEqual({ "pv~a": "보낼 글" });
    const writes = server.state.writes;
    const reads = server.state.reads + server.state.sessionReads;
    expect(desk.sync.rideClear("pv~a")).toBe(true);
    desk.type("pv~a", "");
    // The Daemon takes the prompt; its event comes before the prompt's answer.
    const revision = server.promptTaken("pv~a");
    await settle(UNSENT_UPLOAD_MS);
    desk.sync.promptSettled("pv~a", revision);
    await settle(UNSENT_UPLOAD_MS + DRAFT_UPLOAD_MS);
    expect(phone.drafts).toEqual({});
    expect(server.drafts.get("pv~a")).toEqual({ text: "", revision });
    expect(server.state.writes).toBe(writes);
    expect(server.state.reads + server.state.sessionReads).toBe(reads);
    // Nothing is left to send.
    await desk.sync.sync();
    await settle(UNSENT_UPLOAD_MS);
    expect(server.state.writes).toBe(writes);
  });

  it("sends the next draft typed while the prompt was out, after the prompt's clear", async () => {
    const server = daemon();
    const desk = device(server, { v2: true });
    const phone = device(server, { v2: true });
    desk.type("pv~a", "보낼 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(desk.sync.rideClear("pv~a")).toBe(true);
    desk.type("pv~a", "");
    desk.type("pv~a", "다음 글");
    const revision = server.promptTaken("pv~a");
    desk.sync.promptSettled("pv~a", revision);
    await settle(DRAFT_UPLOAD_MS);
    expect(server.drafts.get("pv~a")?.text).toBe("다음 글");
    expect(phone.drafts).toEqual({ "pv~a": "다음 글" });
  });

  it("clears the plain way when the prompt cleared nothing", async () => {
    const server = daemon();
    const desk = device(server, { v2: true });
    const phone = device(server, { v2: true });
    desk.type("pv~a", "보낼 글");
    await settle(DRAFT_UPLOAD_MS);
    expect(desk.sync.rideClear("pv~a")).toBe(true);
    desk.type("pv~a", "");
    await settle(DRAFT_UPLOAD_MS);
    expect(server.drafts.get("pv~a")?.text).toBe("보낼 글");
    // The answer was lost, or the Daemon could not write the row.
    desk.sync.promptSettled("pv~a", undefined);
    await settle();
    expect(server.drafts.get("pv~a")?.text).toBe("");
    expect(phone.drafts).toEqual({});
  });

  it("does not ride on the prompt while a write of the draft is on its way", async () => {
    const server = daemon();
    let release!: () => void;
    const held = new Promise<void>((resolve) => (release = resolve));
    const desk = device(server, { v2: true });
    desk.type("pv~a", "보낼 글");
    // The write leaves after the pause, and its answer is held.
    const write = server.writeDraft.bind(server);
    server.writeDraft = async (session, text, ifAbsent) => {
      await held;
      return write(session, text, ifAbsent);
    };
    await settle(DRAFT_UPLOAD_MS);
    expect(desk.sync.rideClear("pv~a")).toBe(false);
    desk.type("pv~a", "");
    release();
    await settle();
    await settle();
    // The clear went after the write, as with a v1 Daemon: the row is empty.
    expect(server.drafts.get("pv~a")?.text).toBe("");
  });

  it("does not ride without the feature, and reads the whole list for every event", async () => {
    const server = daemon();
    const desk = device(server);
    expect(desk.sync.rideClear("pv~a")).toBe(false);
    await desk.sync.changed({ kind: "pin", session: "pv~a", revision: 5, pinned: true });
    expect(server.state.reads).toBe(1);
  });
});

it("ignores an old store's late read and pending edits when the store changes", async () => {
  const server = daemon();
  let receive!: (rows: SharedAnswer) => void;
  const page = device(server, { read: () => new Promise((resolve) => { receive = resolve; }) });
  const pending = page.sync.sync();
  page.type("p~original", "held");
  page.sync.stop();
  receive({ drafts: [{ session: "p~a", text: "previous", revision: 35 }] });
  await pending;
  await settle(DRAFT_UPLOAD_MS);
  expect(page.drafts["p~a"]).toBeUndefined();
  expect(server.state.writes).toBe(0);
});

it("keeps an offline edit pending until the original store is reconnected", async () => {
  const server = daemon();
  const storage = browser();
  const page = device(server, { storage });
  server.state.down = new ApiError(409, "세션 저장소가 변경되었습니다.", undefined, "session-store-changed");
  page.type("provider~a", "unsent");
  page.pin("provider~a", true);
  await settle(DRAFT_UPLOAD_MS);
  expect(server.state.writes).toBe(0);
  page.sync.stop();
  server.state.down = false;
  server.drafts.set("provider~a", { revision: 10, text: "old" });
  const next = device(server, { storage });
  await next.sync.sync();
  await settle(UNSENT_UPLOAD_MS);
  expect(server.drafts.get("provider~a")?.text).toBe("unsent");
  expect(server.pins.get("provider~a")?.pinned).toBe(true);
});
