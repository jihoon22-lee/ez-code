// Schedules whose target is gone (schedule-attention-v1), as the store keeps
// them for the header, the overview and the 응답 필요 list. Over a stand-in
// EventSource and fetch (the web suite has no DOM).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { scheduleNoticesOf } from "../lib/schedule-notices";
import { attentionCount, connectEventStream, disconnectEventStream, streamBus, useAppStore } from "./app-store";

class FakeEventSource {
  static readonly OPEN = 1;
  static last: FakeEventSource | null = null;
  readyState = 0;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  private listeners = new Map<string, ((ev: { data: string }) => void)[]>();
  constructor(readonly url: string) {
    FakeEventSource.last = this;
  }
  addEventListener(name: string, fn: (ev: { data: string }) => void) {
    this.listeners.set(name, [...(this.listeners.get(name) ?? []), fn]);
  }
  close() {
    this.readyState = 2;
  }
  emit(name: string, data: unknown) {
    const frame = { data: typeof data === "string" ? data : JSON.stringify(data) };
    for (const fn of this.listeners.get(name) ?? []) fn(frame);
  }
}

function open(): FakeEventSource {
  connectEventStream(["pv~s1"]);
  const es = FakeEventSource.last;
  if (!es) throw new Error("no stream was opened");
  return es;
}

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
const settle = async () => {
  for (let i = 0; i < 8; i++) await Promise.resolve();
};

const row = (id: string, over: Record<string, unknown> = {}) => ({
  id,
  project: "proj",
  workspace: "ws",
  session: "pv~s1",
  provider: "",
  agent: "",
  model: "",
  title: "",
  text: "매일 아침 빌드 상태를 확인해 줘\n자세히",
  repeat: "daily",
  days: 0,
  minute: 540,
  at: 0,
  enabled: true,
  next: 1,
  created: 1,
  updated: 1,
  lastAt: 0,
  lastStatus: "",
  lastDetail: "",
  lastSession: "",
  ...over,
});

const gone = { code: "deleted", message: "대상 세션이 삭제되었습니다." };
const list = (...schedules: unknown[]) => ({ timezone: "Asia/Seoul", offset: 540, now: 1, schedules });
const scheduleReads = (fetch: ReturnType<typeof vi.fn>) => fetch.mock.calls.filter((c) => c[0] === "/api/schedules").length;

beforeEach(() => {
  FakeEventSource.last = null;
  vi.stubGlobal("EventSource", FakeEventSource);
  useAppStore.setState({ authState: "authenticated", features: ["schedule-v1", "schedule-attention-v1"], attention: [], scheduleNotices: [] });
});

afterEach(() => {
  disconnectEventStream();
  vi.unstubAllGlobals();
  useAppStore.setState({ features: [], scheduleNotices: [] });
});

describe("scheduleNoticesOf", () => {
  it("keeps the schedules that carry a notice, named as the 예약 screen names them", () => {
    const items = scheduleNoticesOf(
      list(row("sch_a"), row("sch_b", { attention: gone, enabled: false }), row("sch_c", { title: "야간 점검", session: "", provider: "pv", attention: { code: "provider", message: "Provider가 삭제되었습니다." } })),
    );
    expect(items).toEqual([
      { id: "sch_b", name: "매일 아침 빌드 상태를 확인해 줘", project: "proj", workspace: "ws", session: "pv~s1", enabled: false, notice: gone },
      { id: "sch_c", name: "야간 점검", project: "proj", workspace: "ws", session: "", enabled: true, notice: { code: "provider", message: "Provider가 삭제되었습니다." } },
    ]);
  });

  it("reads nothing out of an answer it does not know", () => {
    for (const answer of [null, "x", {}, { schedules: "x" }, list(null, 1, row("sch_d", { attention: {} }), row("", { attention: gone }))]) {
      expect(scheduleNoticesOf(answer)).toEqual([]);
    }
  });
});

describe("the schedules event", () => {
  it("reads the schedules again; their notices count with the requests to answer", async () => {
    const fetch = vi.fn(async (_url: string) => json(list(row("sch_a"), row("sch_b", { attention: gone }))));
    vi.stubGlobal("fetch", fetch);
    const es = open();
    const heard = vi.fn();
    const stop = streamBus.onSchedules(heard);
    es.emit("schedules", { attention: 1 });
    await settle();
    stop();
    expect(scheduleReads(fetch)).toBe(1);
    expect(heard).toHaveBeenCalledTimes(1);
    expect(useAppStore.getState().scheduleNotices.map((n) => n.id)).toEqual(["sch_b"]);
    expect(attentionCount(useAppStore.getState())).toBe(1);
    useAppStore.setState({ attention: [{ id: "q1", session: "pv~s1", kind: "question" } as never] });
    expect(attentionCount(useAppStore.getState())).toBe(2);

    // The target came back: the notice goes.
    fetch.mockImplementation(async () => json(list(row("sch_a"), row("sch_b"))));
    es.emit("schedules", { attention: 0 });
    await settle();
    expect(useAppStore.getState().scheduleNotices).toEqual([]);
  });

  it("is followed by a resync and a snapshot as well", async () => {
    const fetch = vi.fn(async (url: string) => (url === "/api/schedules" ? json(list(row("sch_b", { attention: gone }))) : json({})));
    vi.stubGlobal("fetch", fetch);
    const es = open();
    es.emit("resync", null);
    await settle();
    expect(scheduleReads(fetch)).toBe(1);
    es.emit("snapshot", { generation: "g", projects: [], providers: [], sessions: [], features: ["schedule-v1", "schedule-attention-v1"] });
    await settle();
    expect(scheduleReads(fetch)).toBe(2);
    expect(useAppStore.getState().scheduleNotices.map((n) => n.id)).toEqual(["sch_b"]);
  });

  it("does not ask a Daemon that marks no schedules", async () => {
    const fetch = vi.fn(async (_url: string) => json(list(row("sch_b", { attention: gone }))));
    vi.stubGlobal("fetch", fetch);
    useAppStore.setState({ features: ["schedule-v1"], scheduleNotices: scheduleNoticesOf(list(row("sch_b", { attention: gone }))) });
    const es = open();
    es.emit("schedules", { attention: 1 });
    await settle();
    expect(scheduleReads(fetch)).toBe(0);
    expect(useAppStore.getState().scheduleNotices).toEqual([]);
  });

  it("drops an older answer that lands after a newer one", async () => {
    const answers: ((r: Response) => void)[] = [];
    const fetch = vi.fn((_url: string) => new Promise<Response>((resolve) => answers.push(resolve)));
    vi.stubGlobal("fetch", fetch);
    const first = useAppStore.getState().refreshScheduleNotices();
    const second = useAppStore.getState().refreshScheduleNotices();
    await settle();
    expect(answers).toHaveLength(2);
    answers[1](json(list(row("sch_b"))));
    await second;
    answers[0](json(list(row("sch_b", { attention: gone }))));
    await first;
    expect(useAppStore.getState().scheduleNotices).toEqual([]);
  });
});
