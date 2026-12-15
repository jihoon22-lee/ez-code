import { describe, expect, it } from "vitest";
import { ApiError } from "./api";
import { addToQueue, queueItemView, queueNeedsPolling, queueViews, resolveQueueAdd, settleEditRemove, type QueueDeps } from "./queue-state";
import type { QueueItem } from "./types";

function item(patch: Partial<QueueItem> = {}): QueueItem {
  return {
    id: "q1",
    session: "p~s",
    project: "prj",
    workspace: "ws",
    epoch: "ep1",
    generation: "gen1",
    text: "follow up",
    state: "waiting",
    revision: 1,
    ...patch,
  };
}

const live = { generation: "gen1", providerEpoch: "ep1", providerOnline: true };

describe("queued prompt state", () => {
  it("shows a bound waiting item as waiting, without resume", () => {
    const v = queueItemView(item(), live);
    expect(v).toMatchObject({ phase: "waiting", label: "대기 중", canResume: false, canEdit: true, canRemove: true });
    expect(v.reason).toBeUndefined();
  });

  it("stops an item queued before a Provider restart and offers resume, edit and delete", () => {
    const v = queueItemView(item({ epoch: "ep0" }), live);
    expect(v).toMatchObject({ phase: "stopped", label: "중단됨", canResume: true, canEdit: true, canRemove: true });
    expect(v.reason).toContain("Provider가 다시 시작");
  });

  it("names a Daemon restart first", () => {
    const v = queueItemView(item({ generation: "gen0", epoch: "ep0" }), live);
    expect(v.phase).toBe("stopped");
    expect(v.reason).toContain("Daemon이 다시 시작");
  });

  it("offers resume only while the Provider is online", () => {
    expect(queueItemView(item({ epoch: "ep0" }), { ...live, providerOnline: false }).canResume).toBe(false);
    expect(queueItemView(item(), { ...live, providerOnline: false }).reason).toContain("Provider 연결");
  });

  it("does not call an item stale before the state is known", () => {
    expect(queueItemView(item(), { generation: "", providerEpoch: undefined, providerOnline: true }).phase).toBe("waiting");
  });

  it("lets a sending or checking item be removed and nothing else", () => {
    for (const state of ["sending", "checking"]) {
      expect(queueItemView(item({ state }), live)).toMatchObject({
        phase: "sending",
        label: "보내는 중",
        canResume: false,
        canEdit: false,
        canRemove: true,
        canMove: false,
      });
    }
    expect(queueItemView(item({ state: "sending" }), live).reason).toBeUndefined();
    expect(queueItemView(item({ state: "checking" }), live).reason).toContain("이미 전달된 프롬프트는 취소되지 않습니다");
  });

  it("says why a blocked item was not sent", () => {
    expect(queueItemView(item({ state: "blocked", reason: "choices" }), live).reason).toContain("모델이나 Agent 모드");
    expect(queueItemView(item({ state: "blocked", reason: "workspace" }), live).reason).toContain("작업 경로를 확인할 수 없어");
    expect(queueItemView(item({ state: "blocked", reason: "scope" }), live).reason).toContain("Project 경계 규칙을 적용했는지 확인하지 못해");
    expect(queueItemView(item({ state: "blocked" }), live).reason).toContain("전달하지 못했습니다");
  });

  it("lets a blocked item be edited or deleted but not resumed", () => {
    expect(queueItemView(item({ state: "blocked" }), live)).toMatchObject({
      phase: "stopped",
      canResume: false,
      canEdit: true,
      canRemove: true,
    });
  });

  it("names the reason when the Daemon knows why an item is blocked", () => {
    expect(queueItemView(item({ state: "blocked", reason: "choices" }), live).reason).toMatch(/Agent 모드를 더 이상 사용할 수 없어/);
    expect(queueItemView(item({ state: "blocked" }), live).reason).toMatch(/전달하지 못했습니다/);
  });

  it("says why rows behind a stopped first row wait", () => {
    const views = queueViews([item({ id: "a", epoch: "ep0" }), item({ id: "b" }), item({ id: "c", state: "sending" })], live);
    expect(views[0].phase).toBe("stopped");
    expect(views[1]).toMatchObject({ phase: "waiting", heldBack: true });
    expect(views[1].reason).toContain("앞 항목이 중단");
    expect(views[2].heldBack).toBeUndefined();
    expect(queueViews([item({ id: "a" }), item({ id: "b" })], live)[1].heldBack).toBeUndefined();
  });

  it("polls only while polling can change something", () => {
    const idle = { running: false, providerOnline: true };
    const bound = queueViews([item()], live);
    expect(queueNeedsPolling(bound, idle)).toBe(true);
    expect(queueNeedsPolling(bound, { ...idle, running: true })).toBe(false);
    expect(queueNeedsPolling(bound, { ...idle, providerOnline: false })).toBe(false);
    // A stuck first row holds every row back: nothing changes on its own.
    expect(queueNeedsPolling(queueViews([item({ id: "a", epoch: "ep0" }), item({ id: "b" })], live), idle)).toBe(false);
    expect(queueNeedsPolling(queueViews([item({ state: "sending" })], live), { running: true, providerOnline: true })).toBe(true);
  });
});

type Call = { url: string; method: string };
function deps(responders: ((c: Call) => unknown)[]) {
  const calls: Call[] = [];
  let n = 0;
  const d: QueueDeps = {
    async request<T>(url: string, options?: { method?: string }) {
      const call = { url, method: options?.method ?? "GET" };
      calls.push(call);
      const next = responders.shift();
      if (!next) throw new Error(`unexpected ${call.method} ${url}`);
      return next(call) as T;
    },
    newId: () => `q${++n}`,
  };
  return { d, calls };
}
const fail = (err: unknown) => () => { throw err; };
const lost = new ApiError(502, "Daemon에 연결할 수 없습니다.");
const body = (id: string) => ({ id });

describe("queue add outcome", () => {
  it("is queued when the row is there after a lost answer", async () => {
    const { d, calls } = deps([fail(lost), () => [item({ id: "q1" })]]);
    expect(await addToQueue(d, "p~s", "계속", body)).toMatchObject({ outcome: "queued", id: "q1" });
    expect(calls.map((c) => c.method)).toEqual(["POST", "GET"]);
  });

  it("is delivered when the fence finds the receipt of the drained row", async () => {
    const { d } = deps([fail(lost), () => [], () => ({ requestID: "q1", status: "accepted", messageID: "msg_1" })]);
    expect((await addToQueue(d, "p~s", "계속", body)).outcome).toBe("delivered");
  });

  it("is absent only after the fence and a second read, and an in-flight add shows up as queued", async () => {
    const absent = deps([fail(lost), () => [], () => ({ requestID: "q1", status: "abandoned" }), () => []]);
    expect((await addToQueue(absent.d, "p~s", "계속", body)).outcome).toBe("absent");
    expect(absent.calls[2].url).toBe("/api/sessions/p~s/prompt-receipts/q1/abandon");
    const raced = deps([() => [], () => ({ requestID: "q1", status: "abandoned" }), () => [item({ id: "q1" })]]);
    expect(await resolveQueueAdd(raced.d, "p~s", "q1")).toBe("queued");
  });

  it("never fences while the first queue read failed (a stored row would be blocked)", async () => {
    const { d, calls } = deps([fail(lost), fail(lost)]);
    expect((await addToQueue(d, "p~s", "계속", body)).outcome).toBe("unknown");
    expect(calls.some((c) => c.url.endsWith("/abandon"))).toBe(false);
  });

  it("is queued, not delivered, for an uncertain receipt while the row is still listed", async () => {
    const { d } = deps([fail(lost), () => [], () => ({ requestID: "q1", status: "uncertain" }), () => [item({ id: "q1" })]]);
    expect((await addToQueue(d, "p~s", "계속", body)).outcome).toBe("queued");
  });

  it("is unknown when nothing can be established", async () => {
    const down = deps([fail(lost), fail(lost)]);
    expect((await addToQueue(down.d, "p~s", "계속", body)).outcome).toBe("unknown");
    const old = deps([fail(lost), () => [], fail(new ApiError(404, "not found"))]);
    expect((await addToQueue(old.d, "p~s", "계속", body)).outcome).toBe("unknown");
  });

  it("is rejected without any lookup on a definite 4xx", async () => {
    const { d, calls } = deps([fail(new ApiError(409, "대기열 한도에 도달했습니다."))]);
    expect((await addToQueue(d, "p~s", "계속", body)).outcome).toBe("rejected");
    expect(calls).toHaveLength(1);
  });

  it("never reuses an ID: a later identical follow-up is a new row", async () => {
    // The first add's answer is lost, it was stored and then delivered; the
    // same text queued again later must not be swallowed by that receipt.
    const { d, calls } = deps([
      fail(lost), () => [], () => ({ requestID: "q1", status: "accepted" }),
      () => ({ id: "q2", state: "waiting" }),
    ]);
    expect(await addToQueue(d, "p~s", "계속", body)).toMatchObject({ outcome: "delivered", id: "q1" });
    expect(await addToQueue(d, "p~s", "계속", body)).toMatchObject({ outcome: "queued", id: "q2" });
    expect(calls.filter((c) => c.method === "POST" && c.url.endsWith("/queue"))).toHaveLength(2);
  });
});

describe("편집 after a remove", () => {
  const rec = (status: string) => () => ({ requestID: "q1", status });
  it("puts the text back after a successful remove", async () => {
    const { d, calls } = deps([]);
    expect(await settleEditRemove(d, "p~s", "q1", null)).toBe("restore");
    expect(calls).toHaveLength(0);
  });

  it("never puts it back after a definite 409 or 404 (the Daemon claimed or delivered the row)", async () => {
    for (const status of [409, 404]) {
      const { d, calls } = deps([]);
      expect(await settleEditRemove(d, "p~s", "q1", new ApiError(status, "대기 항목이 변경되었습니다."))).toBe("keep");
      expect(calls).toHaveLength(0);
    }
  });

  it("after a lost answer, checks the receipt of a row that is gone", async () => {
    const accepted = deps([() => [], rec("accepted")]);
    expect(await settleEditRemove(accepted.d, "p~s", "q1", lost)).toBe("delivered");
    expect(accepted.calls[1].url).toBe("/api/sessions/p~s/prompt-receipts/q1");
    const uncertain = deps([() => [], rec("uncertain")]);
    expect(await settleEditRemove(uncertain.d, "p~s", "q1", lost)).toBe("delivered");
    // No receipt: the remove committed before any send.
    const none = deps([() => [], rec("unseen")]);
    expect(await settleEditRemove(none.d, "p~s", "q1", lost)).toBe("restore");
  });

  it("keeps the text queued while the row is listed or nothing can be read", async () => {
    expect(await settleEditRemove(deps([() => [item({ id: "q1" })]]).d, "p~s", "q1", lost)).toBe("keep");
    expect(await settleEditRemove(deps([fail(lost)]).d, "p~s", "q1", lost)).toBe("keep");
    expect(await settleEditRemove(deps([() => [], fail(lost)]).d, "p~s", "q1", lost)).toBe("keep");
  });
});
