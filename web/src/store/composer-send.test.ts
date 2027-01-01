import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../lib/api";
import { queuesAfterRefusal, sendTakenDraft, toastSendFailure } from "./composer-send";
import { createPendingStore, type PendingDeps } from "./pending-prompts";
import { useToasts } from "./toast-store";
import { useUI } from "./ui-store";

// The Daemon's answers to a plain prompt it will not take now
// (errSessionRunning and errDispatchInFlight in internal/ade/prompt_receipts.go).
const RUNNING = "세션이 실행 중입니다. 대기열에 넣거나 ‘지금 전달’로 보내세요.";
const IN_FLIGHT = "이 세션에 먼저 보낸 요청을 전달하는 중입니다. 실행이 시작된 뒤 다시 보내세요.";

const KEY = "s1";
const target = { session: { key: KEY, project: "p", workspace: "w" }, epoch: "e", generation: "g" };

function refusingStore(sentence: string, code?: string) {
  const deps: PendingDeps = {
    async request() {
      throw new ApiError(409, sentence, undefined, code);
    },
    async sleep() {},
    newId: () => "req1",
    resendId: () => "req2",
    nextSeq: () => 1,
  };
  return createPendingStore(deps);
}

/** The composer's send as Composer.tsx does it: take the text out, send, restore on failure, toast. */
async function send(sentence: string, typed: string, typedMeanwhile = "", code?: string) {
  const store = refusingStore(sentence, code);
  useUI.getState().setDraft(KEY, typed);
  const sent = useUI.getState().drafts[KEY];
  useUI.getState().clearDraft(KEY);
  const key = store.beginPrompt(KEY, {
    text: sent,
    payload: { text: sent, attachments: [], references: [] },
    parts: [],
    steer: false,
    command: false,
    baselineUserIds: [],
  });
  let restored = 0;
  let caughtUp = 0;
  try {
    await sendTakenDraft(
      KEY,
      sent,
      async () => {
        if (typedMeanwhile) useUI.getState().setDraft(KEY, typedMeanwhile);
        await store.submitPrompt(key, target);
      },
      () => restored++,
      () => caughtUp++,
    );
  } catch (err) {
    toastSendFailure(err);
  }
  return { store, key, restored, caughtUp };
}

// Without browser storage ui-store adds a toast of its own; only the send's count here.
const sendToasts = () => useToasts.getState().items.filter((t) => t.title === "전송 실패");

beforeEach(() => {
  vi.useFakeTimers();
  useToasts.setState({ items: [] });
  useUI.getState().clearDraft(KEY);
});

afterEach(() => {
  vi.useRealTimers();
});

describe("a prompt the Daemon refuses with 409", () => {
  it.each([
    ["while the session runs", RUNNING],
    ["while an earlier prompt is on its way", IN_FLIGHT],
  ])("keeps the typed text in the composer and shows the Daemon's sentence (%s)", async (_, sentence) => {
    const { store, key, restored } = await send(sentence, "테스트를 실행해 줘");
    expect(useUI.getState().drafts[KEY]).toBe("테스트를 실행해 줘");
    expect(restored).toBe(1);
    expect(sendToasts()).toEqual([expect.objectContaining({ kind: "error", title: "전송 실패", detail: sentence })]);
    // The bubble stays failed with the same sentence; nothing was stored.
    expect(store.read(KEY).pending.find((p) => p.key === key)).toMatchObject({ state: "failed", failure: "definite", error: sentence });
  });

  it("reads the state again when the Daemon names the refusal as a running session: the page showed it idle", async () => {
    expect((await send(RUNNING, "테스트를 실행해 줘", "", "session-running")).caughtUp).toBe(1);
    // Another prompt on its way is not a row the page has wrong.
    expect((await send(IN_FLIGHT, "테스트를 실행해 줘", "", "prompt-in-flight")).caughtUp).toBe(0);
    // A Daemon that names nothing: the sentence is not read for it.
    expect((await send(RUNNING, "테스트를 실행해 줘")).caughtUp).toBe(0);
  });

  it("leaves what the user typed meanwhile in place", async () => {
    await send(RUNNING, "첫 번째 요청", "새로 쓰는 중");
    expect(useUI.getState().drafts[KEY]).toBe("새로 쓰는 중");
    expect(sendToasts()).toEqual([expect.objectContaining({ detail: RUNNING })]);
  });
});

describe("whether a refused plain prompt goes to the queue by itself", () => {
  const refusal = (code?: string, status = 409) => new ApiError(status, RUNNING, undefined, code);

  it("does when the Daemon names a running session, the page showed it idle and the user's choice for a run is the queue", () => {
    expect(queuesAfterRefusal(refusal("session-running"), false, "queue", true)).toBe(true);
  });

  it("does when the Worktree is not prepared, whatever the user's choice for a run is: there is none", () => {
    expect(queuesAfterRefusal(refusal("workspace-preparing"), false, "queue", true)).toBe(true);
    expect(queuesAfterRefusal(refusal("workspace-preparing"), false, "steer", true)).toBe(true);
    expect(queuesAfterRefusal(refusal("workspace-preparing"), false, "queue", false)).toBe(false);
  });

  it("does not put the text into a running turn on the user's behalf", () => {
    expect(queuesAfterRefusal(refusal("session-running"), false, "steer", true)).toBe(false);
  });

  it("does not for any other refusal: another code, the sentence without a code, another failure", () => {
    expect(queuesAfterRefusal(refusal("prompt-in-flight"), false, "queue", true)).toBe(false);
    expect(queuesAfterRefusal(refusal("update-held", 503), false, "queue", true)).toBe(false);
    expect(queuesAfterRefusal(refusal(), false, "queue", true)).toBe(false);
    expect(queuesAfterRefusal(new ApiError(0, "서버와 연결할 수 없습니다."), false, "queue", true)).toBe(false);
    expect(queuesAfterRefusal(new Error("boom"), false, "queue", true)).toBe(false);
  });

  it("does not when the composer no longer holds what was refused: what was typed meanwhile is not what was sent", () => {
    expect(queuesAfterRefusal(refusal("session-running"), false, "queue", false)).toBe(false);
  });

  it("does not a second time: a send made while the page shows the session running already chose", () => {
    expect(queuesAfterRefusal(refusal("session-running"), true, "queue", true)).toBe(false);
  });
});
