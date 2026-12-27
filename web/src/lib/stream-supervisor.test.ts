import { describe, expect, it } from "vitest";
import {
  createStreamSupervisor,
  reconnectDelay,
  RECONNECT_CAP_MS,
  STALE_MS,
  type ProbeResult,
  type StreamView,
} from "./stream-supervisor";

function harness(probes: ProbeResult[] = [], probe?: () => Promise<ProbeResult>) {
  let now = 0;
  let nextId = 1;
  const timers = new Map<number, { at: number; fn: () => void }>();
  const log: string[] = [];
  const views: StreamView[] = [];
  let unauthorized = 0;
  const sup = createStreamSupervisor({
    now: () => now,
    random: () => 0.5,
    setTimer: (fn, ms) => {
      const id = nextId++;
      timers.set(id, { at: now + ms, fn });
      return id;
    },
    clearTimer: (id) => { timers.delete(id); },
    connect: () => { log.push("connect"); },
    close: () => { log.push("close"); },
    probe: async () => {
      log.push("probe");
      return probe ? probe() : probes.shift() ?? "ok";
    },
    onStatus: (v) => { views.push(v); },
    onUnauthorized: () => { unauthorized++; },
  });
  async function advance(ms: number) {
    const until = now + ms;
    for (;;) {
      const due = [...timers.entries()].filter(([, t]) => t.at <= until).sort((a, b) => a[1].at - b[1].at)[0];
      if (!due) break;
      timers.delete(due[0]);
      now = due[1].at;
      due[1].fn();
      // Let the probe promise settle.
      for (let i = 0; i < 5; i++) await Promise.resolve();
    }
    now = until;
  }
  return {
    sup,
    log,
    views,
    advance,
    pending: () => timers.size,
    last: () => views[views.length - 1],
    unauthorized: () => unauthorized,
  };
}

describe("reconnectDelay", () => {
  it("backs off exponentially with jitter and a cap", () => {
    expect(reconnectDelay(0, 0)).toBe(500);
    expect(reconnectDelay(0, 1)).toBe(1000);
    expect(reconnectDelay(3, 0)).toBe(4000);
    expect(reconnectDelay(3, 1)).toBe(8000);
    expect(reconnectDelay(20, 1)).toBe(RECONNECT_CAP_MS);
    expect(reconnectDelay(20, 0)).toBe(RECONNECT_CAP_MS / 2);
  });
});

describe("stream supervisor", () => {
  it("is connecting, not open, until the stream opens", () => {
    const h = harness();
    h.sup.start();
    expect(h.log).toEqual(["connect"]);
    expect(h.last().status).toBe("connecting");
    h.sup.opened();
    expect(h.last().status).toBe("open");
    expect(h.sup.received("snapshot")).toBe(false);
  });

  it("recreates a stream the Gateway ended, backing off while the Daemon is down", async () => {
    const h = harness(["down", "down", "ok"]);
    h.sup.start();
    h.sup.opened();
    h.sup.received("snapshot");
    h.log.length = 0;

    h.sup.fail();
    expect(h.log).toEqual(["close"]);
    expect(h.last()).toMatchObject({ status: "reconnecting", attempt: 1, retryAt: 750 });
    expect(h.pending()).toBe(1);

    await h.advance(750);
    expect(h.log).toEqual(["close", "probe"]);
    expect(h.last()).toMatchObject({ status: "reconnecting", attempt: 2 });
    await h.advance(1500);
    expect(h.last()).toMatchObject({ status: "reconnecting", attempt: 3 });
    await h.advance(3000);
    expect(h.log).toEqual(["close", "probe", "probe", "probe", "connect"]);
    // Still reconnecting until the new stream opens.
    expect(h.last().status).toBe("reconnecting");
    h.sup.opened();
    expect(h.last().status).toBe("open");
    // The first frame after the loss asks for a resync, once.
    expect(h.sup.received("snapshot")).toBe(true);
    expect(h.sup.received("session")).toBe(false);
    expect(h.last().attempt).toBe(0);
  });

  it("never runs two retries for repeated error reports", async () => {
    const h = harness();
    h.sup.start();
    h.sup.opened();
    h.sup.fail();
    h.sup.fail();
    expect(h.pending()).toBe(1);
    expect(h.log.filter((x) => x === "close")).toHaveLength(1);
    await h.advance(1000);
    expect(h.log.filter((x) => x === "connect")).toHaveLength(2);
  });

  it("keeps backing off when the new stream fails before delivering", async () => {
    const h = harness();
    h.sup.start();
    h.sup.opened();
    h.sup.fail();
    await h.advance(1000);
    h.sup.fail();
    expect(h.last()).toMatchObject({ status: "reconnecting", attempt: 2 });
  });

  it("stops on an expired sign-in without creating a stream", async () => {
    const h = harness(["unauthorized"]);
    h.sup.start();
    h.sup.fail();
    await h.advance(1000);
    expect(h.unauthorized()).toBe(1);
    expect(h.last().status).toBe("idle");
    expect(h.log.filter((x) => x === "connect")).toHaveLength(1);
    expect(h.pending()).toBe(0);
  });

  it("drops a probe that finishes after stop or a restart", async () => {
    let finish!: (r: ProbeResult) => void;
    const h = harness([], () => new Promise<ProbeResult>((resolve) => { finish = resolve; }));
    h.sup.start();
    h.sup.fail();
    await h.advance(1000);
    expect(h.log).toEqual(["connect", "close", "probe"]);
    h.sup.stop();
    finish("ok");
    for (let i = 0; i < 5; i++) await Promise.resolve();
    expect(h.log.filter((x) => x === "connect")).toHaveLength(1);
    expect(h.sup.status).toBe("idle");

    // Same after a restart: the late probe must not open a second stream.
    h.sup.start();
    h.sup.fail();
    await h.advance(1000);
    h.sup.start();
    finish("ok");
    for (let i = 0; i < 5; i++) await Promise.resolve();
    expect(h.log.filter((x) => x === "connect")).toHaveLength(3);
  });

  it("treats a silent stream as dead only after the Daemon proved it sends heartbeats", async () => {
    const h = harness();
    h.sup.start();
    h.sup.opened();
    h.sup.received("snapshot");
    // An older Daemon without heartbeat events: never declared stale.
    await h.advance(STALE_MS * 3);
    expect(h.last().status).toBe("open");

    h.sup.received("heartbeat");
    await h.advance(STALE_MS - 1000);
    h.sup.received("heartbeat");
    await h.advance(STALE_MS - 1000);
    expect(h.last().status).toBe("open");
    await h.advance(2000);
    expect(h.last().status).toBe("reconnecting");
    expect(h.log).toContain("close");
  });

  it("retries at once on request and a restart is a fresh first connect", async () => {
    const h = harness();
    h.sup.start();
    h.sup.fail();
    h.sup.retryNow();
    for (let i = 0; i < 5; i++) await Promise.resolve();
    expect(h.log.filter((x) => x === "connect")).toHaveLength(2);
    h.sup.stop();
    h.sup.start();
    expect(h.last().status).toBe("connecting");
  });

  it("recovers immediately on mobile network handoff via nudge()", async () => {
    const h = harness(["ok", "ok"]);
    h.sup.start();
    h.sup.opened();
    h.sup.received("snapshot");
    h.log.length = 0;

    // During backoff, nudge() skips remaining delay immediately (0ms).
    h.sup.fail();
    expect(h.last().status).toBe("reconnecting");
    h.sup.nudge();
    for (let i = 0; i < 5; i++) await Promise.resolve();
    expect(h.log).toEqual(["close", "probe", "connect"]);
    h.sup.opened();
    expect(h.sup.received("snapshot")).toBe(true);

    // On a quiet half-open stream (> 4s since last frame), nudge() probes and
    // proactively re-establishes with resync without waiting 45s for STALE_MS.
    h.log.length = 0;
    await h.advance(5_000);
    h.sup.nudge();
    for (let i = 0; i < 5; i++) await Promise.resolve();
    expect(h.log).toEqual(["probe", "connect"]);
    h.sup.opened();
    expect(h.sup.received("snapshot")).toBe(true);
  });
});
