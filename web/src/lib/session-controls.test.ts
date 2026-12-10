import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useAppStore } from "../store/app-store";
import { useToasts } from "../store/toast-store";
import {
  askCompaction,
  BACKGROUND_FEATURE,
  backgroundOffered,
  cancelCompaction,
  COMPACT_FEATURE,
  compactionBlock,
  compactionMenuState,
  compactSession,
  confirmCompaction,
  moveToBackground,
  requestBackground,
  SESSION_CONTROL_TERMS,
  useSessionControls,
} from "./session-controls";
import type { Provider, Session } from "./types";

const session = (over: Partial<Session> = {}): Session => ({
  key: "pv~s1",
  native: "s1",
  provider: "pv",
  project: "p1",
  workspace: "ws1",
  title: "작업",
  status: "idle",
  updated: 1,
  attention: { known: true, permissions: 0, questions: 0 },
  ...over,
});

const provider = (capabilities: Provider["capabilities"] = { compaction: true, backgroundTools: true }): Provider =>
  ({ id: "pv", name: "OpenCode", version: "2.4.3", protocol: "v2", lifecycle: "running", epoch: "ep-1", models: [], agents: [], health: { api: true }, capabilities }) as Provider;

type Call = { url: string; method: string; body?: unknown };

/** fetch answering with `respond` per call, recording each call. */
function stubFetch(respond: (call: Call) => Response | Promise<Response>) {
  const calls: Call[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init: RequestInit) => {
      const call = { url, method: String(init.method), body: init.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(call);
      return respond(call);
    }),
  );
  return calls;
}

const text = (status: number, body: string) => new Response(body, { status, headers: { "content-type": "text/plain; charset=utf-8" } });
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

function seed(row: Session = session(), p: Provider = provider(), features = [COMPACT_FEATURE, BACKGROUND_FEATURE]) {
  useAppStore.setState({ generation: "gen-7", features, providers: [p], sessions: [row], sessionsByKey: { [row.key]: row } });
}

beforeEach(() => {
  useToasts.setState({ items: [] });
  useSessionControls.setState({ confirmCompaction: "", background: {} });
  seed();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("compactionBlock", () => {
  it("allows an idle session of a Provider that can compact", () => {
    expect(compactionBlock(session(), provider())).toBeUndefined();
  });

  it("gives the Provider's own reason when it cannot, or a general one", () => {
    expect(compactionBlock(session(), provider({ compaction: false, reasons: { compaction: "이 OpenCode 버전에서는 확인되지 않았습니다." } }))).toBe(
      "이 OpenCode 버전에서는 확인되지 않았습니다.",
    );
    expect(compactionBlock(session(), provider({ compaction: false }))).toBe("이 Provider에서는 대화 압축을 쓸 수 없습니다.");
    // A Daemon from before the capability, or no Provider at all.
    expect(compactionBlock(session(), provider({}))).toBe(SESSION_CONTROL_TERMS.compactUnavailable);
    expect(compactionBlock(session(), undefined)).toBe(SESSION_CONTROL_TERMS.compactUnavailable);
  });

  it("refuses while the session runs", () => {
    for (const status of ["running", "busy", "retry"]) {
      expect(compactionBlock(session({ status }), provider())).toBe("실행 중에는 압축할 수 없습니다.");
    }
  });

  it("says a compaction is under way before the run it makes", () => {
    // A manual compaction is a run of its own.
    expect(compactionBlock(session({ status: "running", compaction: { state: "running", reason: "manual" } }), provider())).toBe("압축하는 중입니다.");
    expect(compactionBlock(session({ compaction: { state: "running" } }), provider())).toBe("압축하는 중입니다.");
    // An ended or failed one does not stand in the way.
    expect(compactionBlock(session({ compaction: { state: "ended", reason: "manual" } }), provider())).toBeUndefined();
    expect(compactionBlock(session({ compaction: { state: "failed", message: "x" } }), provider())).toBeUndefined();
  });

  it("refuses a session whose Provider is offline", () => {
    expect(compactionBlock(session({ offline: true }), provider())).toBe("Provider가 오프라인입니다");
  });
});

describe("compactionMenuState", () => {
  it("offers no entry without the Daemon's route", () => {
    seed(session(), provider(), [BACKGROUND_FEATURE]);
    expect(compactionMenuState("pv~s1")).toEqual({ offered: false });
  });

  it("offers it for a known session, with the reason it is disabled", () => {
    expect(compactionMenuState("pv~s1")).toEqual({ offered: true, reason: undefined });
    seed(session({ status: "running" }));
    expect(compactionMenuState("pv~s1")).toEqual({ offered: true, reason: "실행 중에는 압축할 수 없습니다." });
    expect(compactionMenuState("pv~gone")).toEqual({ offered: false });
  });
});

describe("backgroundOffered", () => {
  const features = [BACKGROUND_FEATURE];
  it("needs the route, the capability and a running session", () => {
    expect(backgroundOffered(features, provider(), session({ status: "running" }))).toBe(true);
    expect(backgroundOffered(features, provider(), session({ status: "busy" }))).toBe(true);
    expect(backgroundOffered([], provider(), session({ status: "running" })), "an older Daemon").toBe(false);
    expect(backgroundOffered(features, provider({ backgroundTools: false }), session({ status: "running" }))).toBe(false);
    expect(backgroundOffered(features, provider({}), session({ status: "running" }))).toBe(false);
    expect(backgroundOffered(features, undefined, session({ status: "running" }))).toBe(false);
    expect(backgroundOffered(features, provider(), session({ status: "idle" }))).toBe(false);
    expect(backgroundOffered(features, provider(), session({ status: "running", offline: true }))).toBe(false);
  });
});

describe("the requests", () => {
  it("compact posts the Provider epoch and the Daemon generation, nothing else", async () => {
    const calls = stubFetch(() => json(202, { id: "msg_compact1" }));
    await expect(compactSession(session())).resolves.toEqual({ id: "msg_compact1" });
    expect(calls).toEqual([{ url: "/api/sessions/pv~s1/compact", method: "POST", body: { epoch: "ep-1", generation: "gen-7" } }]);
  });

  it("background posts the same body and takes a 204", async () => {
    const calls = stubFetch(() => new Response(null, { status: 204 }));
    await expect(moveToBackground(session())).resolves.toBeUndefined();
    expect(calls).toEqual([{ url: "/api/sessions/pv~s1/background", method: "POST", body: { epoch: "ep-1", generation: "gen-7" } }]);
  });

  it("encodes the session key", async () => {
    const calls = stubFetch(() => new Response(null, { status: 204 }));
    const row = session({ key: "pv~a/b c" });
    await moveToBackground(row);
    expect(calls[0].url).toBe("/api/sessions/pv~a%2Fb%20c/background");
  });
});

describe("compacting after the question", () => {
  it("asks first; cancelling sends nothing", () => {
    const calls = stubFetch(() => json(202, { id: "x" }));
    askCompaction("pv~s1");
    expect(useSessionControls.getState().confirmCompaction).toBe("pv~s1");
    cancelCompaction();
    expect(useSessionControls.getState().confirmCompaction).toBe("");
    expect(calls).toEqual([]);
  });

  it("compacts the session the question was about and closes it", async () => {
    const calls = stubFetch(() => json(202, { id: "msg_compact1" }));
    askCompaction("pv~s1");
    await expect(confirmCompaction()).resolves.toBe(true);
    expect(calls.map((c) => c.url)).toEqual(["/api/sessions/pv~s1/compact"]);
    expect(useSessionControls.getState().confirmCompaction).toBe("");
    expect(useToasts.getState().items).toEqual([]);
  });

  it("shows the Daemon's refusal and closes the question; never throws", async () => {
    stubFetch(() => text(409, "실행 중에는 대화를 압축할 수 없습니다. 실행이 끝난 뒤 다시 시도하세요."));
    askCompaction("pv~s1");
    await expect(confirmCompaction()).resolves.toBe(false);
    expect(useToasts.getState().items).toMatchObject([
      { kind: "error", title: "대화 압축 실패", detail: "실행 중에는 대화를 압축할 수 없습니다. 실행이 끝난 뒤 다시 시도하세요." },
    ]);
    expect(useSessionControls.getState().confirmCompaction).toBe("");
  });

  it("does nothing for a session that is gone", async () => {
    const calls = stubFetch(() => json(202, { id: "x" }));
    askCompaction("pv~gone");
    await expect(confirmCompaction()).resolves.toBe(false);
    expect(calls).toEqual([]);
    expect(useSessionControls.getState().confirmCompaction).toBe("");
  });
});

describe("moving a command to the background", () => {
  it("is pending while the request is out, then confirms in a toast", async () => {
    let answer: (r: Response) => void = () => {};
    const calls = stubFetch(() => new Promise<Response>((resolve) => (answer = resolve)));
    const done = requestBackground("pv~s1");
    expect(useSessionControls.getState().background).toEqual({ "pv~s1": true });
    // A second press while it is out sends nothing.
    await expect(requestBackground("pv~s1")).resolves.toBe(false);
    await vi.waitFor(() => expect(calls).toHaveLength(1));
    answer(new Response(null, { status: 204 }));
    await expect(done).resolves.toBe(true);
    expect(useSessionControls.getState().background).toEqual({});
    expect(useToasts.getState().items).toMatchObject([
      { kind: "success", title: "명령을 백그라운드로 옮겼습니다. 끝나면 결과가 이 세션에 이어집니다." },
    ]);
    expect(calls).toEqual([{ url: "/api/sessions/pv~s1/background", method: "POST", body: { epoch: "ep-1", generation: "gen-7" } }]);
  });

  it("shows the Daemon's text when it refuses", async () => {
    stubFetch(() => text(409, "이 Provider에서는 도구를 백그라운드로 옮길 수 없습니다."));
    await expect(requestBackground("pv~s1")).resolves.toBe(false);
    expect(useToasts.getState().items).toMatchObject([
      { kind: "error", title: "백그라운드 전환 실패", detail: "이 Provider에서는 도구를 백그라운드로 옮길 수 없습니다." },
    ]);
    expect(useSessionControls.getState().background).toEqual({});
  });

  it("reports a lost connection like other actions", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => { throw new TypeError("Failed to fetch"); }));
    await expect(requestBackground("pv~s1")).resolves.toBe(false);
    expect(useToasts.getState().items).toMatchObject([
      { kind: "error", title: "백그라운드 전환 실패", detail: "서버와 연결할 수 없습니다. 네트워크 또는 Daemon 상태를 확인하세요." },
    ]);
  });
});
