// Two browsers and a Daemon, stood up without storage or a network: what one
// device's user does, and what the other then holds.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import { createSharedSync, DRAFT_UPLOAD_MS, UPLOAD_RETRY_MS, type SharedAnswer, type SharedSyncDeps } from "./shared-sync-engine";

/** The Daemon's side, by the rules of its routes: one growing revision, cleared values kept as rows. */
function daemon() {
  let revision = 100;
  const drafts = new Map<string, { text: string; revision: number }>();
  const pins = new Map<string, { pinned: boolean; revision: number }>();
  const listeners = new Set<() => void>();
  const state = { down: false as boolean | ApiError, writes: 0 };
  const check = () => {
    if (state.down === true) throw new ApiError(0, "서버와 연결할 수 없습니다.");
    if (state.down) throw state.down;
  };
  const changed = () => {
    for (const fn of [...listeners]) fn();
  };
  return {
    state,
    drafts,
    pins,
    onChange(fn: () => void) {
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
      return this.snapshot();
    },
    async writeDraft(session: string, text: string, ifAbsent: boolean) {
      check();
      state.writes += 1;
      const held = drafts.get(session);
      if (ifAbsent && held) return { revision: held.revision, taken: false };
      drafts.set(session, { text, revision: ++revision });
      changed();
      return { revision, taken: true };
    },
    async writePin(session: string, pinned: boolean, ifAbsent: boolean) {
      check();
      state.writes += 1;
      const held = pins.get(session);
      if (ifAbsent && held) return { revision: held.revision, taken: false };
      pins.set(session, { pinned, revision: ++revision });
      changed();
      return { revision, taken: true };
    },
  };
}

type Daemon = ReturnType<typeof daemon>;

/** One browser: its drafts and pins, its remembered books, and the sync that runs for it. */
function device(server: Daemon, options: { enabled?: () => boolean; read?: () => Promise<SharedAnswer> } = {}) {
  const drafts: Record<string, string> = {};
  const pins: Record<string, boolean> = {};
  let books: unknown = null;
  const withheld = new Set<string>();
  const deps: SharedSyncDeps = {
    enabled: options.enabled ?? (() => true),
    read: options.read ?? (() => server.read()),
    writeDraft: (session, text, ifAbsent) => server.writeDraft(session, text, ifAbsent),
    writePin: (session, pinned, ifAbsent) => server.writePin(session, pinned, ifAbsent),
    drafts: () => drafts,
    pins: () => pins,
    adoptDrafts(changes) {
      for (const [key, text] of changes) {
        if (text) drafts[key] = text;
        else delete drafts[key];
      }
    },
    adoptPins(changes) {
      for (const [key, on] of changes) {
        if (on) pins[key] = true;
        else delete pins[key];
      }
    },
    withheld: (session) => withheld.has(session),
    loadBooks: () => books,
    saveBooks: (next) => {
      books = JSON.parse(JSON.stringify(next));
    },
    setTimer: (fn, ms) => setTimeout(fn, ms),
    clearTimer: (id) => clearTimeout(id as ReturnType<typeof setTimeout>),
  };
  const sync = createSharedSync(deps);
  // The stream tells every connected browser that something changed.
  server.onChange(() => void sync.sync());
  return {
    drafts,
    pins,
    withheld,
    sync,
    type(session: string, text: string) {
      if (text) drafts[session] = text;
      else delete drafts[session];
      sync.edited("drafts", session);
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
    await settle(DRAFT_UPLOAD_MS);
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
    await settle();
    expect(server.drafts.get("pv~a")?.text).toBe("닫기 직전에 쓴 글");
  });

  it("is sent at once when the page goes away", async () => {
    const server = daemon();
    const desk = device(server);
    desk.type("pv~a", "닫기 직전에 쓴 글");
    desk.sync.flush();
    await settle();
    expect(server.drafts.get("pv~a")?.text).toBe("닫기 직전에 쓴 글");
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
    await settle();
    expect(server.drafts.get("pv~a")?.text).toBe("기능이 없는 Daemon에서 쓴 글");
  });
});

describe("what does not leave the browser", () => {
  it("a draft that is the text of a prompt whose delivery is unsettled, until the user changes it", async () => {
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
    expect(desk.drafts).toEqual({ "pv~a": "보낸 요청" });
    desk.withheld.delete("pv~a");
    desk.type("pv~a", "고쳐서 다시 쓰는 요청");
    await settle(DRAFT_UPLOAD_MS);
    expect(phone.drafts).toEqual({ "pv~a": "고쳐서 다시 쓰는 요청" });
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
