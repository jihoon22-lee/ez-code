import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  applyHistoryHead,
  createGapLatch,
  buildDisplayMessages,
  EMPTY_OVERLAY,
  expireUnmatchedCommands,
  mergeOlderPage,
  markStalePending,
  overlayIsEmpty,
  overlayWithReasoning,
  overlayWithText,
  overlayWithTool,
  reconcilePending,
  receiptOutcome,
  retireOverlay,
  type PendingPrompt,
} from "./conversation-state";
import { createCoalescedTask, createDebounce, createThrottle } from "./coalesce";
import { groupMessagesIntoTurns } from "./turn-grouping";
import type { Message } from "./types";

const NO_ALIASES: ReadonlyMap<string, string> = new Map();

function pending(over: Partial<PendingPrompt> = {}): PendingPrompt {
  return {
    key: "pending:r1",
    requestId: "r1",
    text: "두 번째 질문",
    parts: [],
    state: "sending",
    matchById: true,
    baselineUserIds: ["u1"],
    seq: 10,
    steer: false,
    ...over,
  };
}

const firstTurn: Message[] = [
  { id: "u1", role: "user", text: "첫 질문" },
  { id: "a1", role: "assistant", text: "첫 답변", finish: "stop" },
];

function keys(list: Message[]) {
  return groupMessagesIntoTurns(list).map((t) => `${t.kind}:${t.key}`);
}

it("keeps the newest copy while deduplicating the small incoming history page", () => {
  const newest: Message = { id: "head", role: "assistant", text: "new data" };
  const first: Message = { id: "q", role: "user", text: "temporary" };
  const history = [newest];
  const page = mergeOlderPage(history, { messages: [
    first, { ...first, id: "next" }, { ...newest, text: "stale" }, { ...first, text: "final" },
  ], next: "older" });
  expect(page.messages.map((m) => m.text)).toEqual(["final", "temporary", "new data"]);
  expect(page.messages[2]).toBe(newest);
  expect(page.olderCursor).toBe("older");
  expect(mergeOlderPage(history, { messages: [newest] }).messages).toBe(history);
  expect(mergeOlderPage(history, {}).messages).toBe(history);
});

describe("optimistic prompt bubble", () => {
  it("renders a sending prompt immediately after canonical history", () => {
    const list = buildDisplayMessages(firstTurn, EMPTY_OVERLAY, [pending()], NO_ALIASES);
    expect(list.map((m) => m.id)).toEqual(["u1", "a1", "pending:r1"]);
    expect(list[2]).toMatchObject({ role: "user", text: "두 번째 질문", pending: "sending", clientKey: "pending:r1" });
  });

  it("keeps the same render key when the canonical message replaces the bubble", () => {
    const sent = pending({ state: "accepted", messageId: "msg_2" });
    const before = keys(buildDisplayMessages(firstTurn, EMPTY_OVERLAY, [sent], NO_ALIASES));
    const canonical: Message[] = [...firstTurn, { id: "msg_2", role: "user", text: "두 번째 질문" }];

    // Same render, before the store has reconciled: no duplicate, same key.
    const racing = buildDisplayMessages(canonical, EMPTY_OVERLAY, [sent], NO_ALIASES);
    expect(racing.map((m) => m.id)).toEqual(["u1", "a1", "msg_2"]);
    expect(keys(racing)).toEqual(before);
    expect(racing[2].pending).toBeUndefined();

    const { remaining, aliases } = reconcilePending([sent], canonical);
    expect(remaining).toEqual([]);
    expect(aliases).toEqual([["msg_2", "pending:r1"]]);
    const after = buildDisplayMessages(canonical, EMPTY_OVERLAY, remaining, new Map(aliases));
    expect(keys(after)).toEqual(before);
    expect(groupMessagesIntoTurns(after)[2].id).toBe("msg_2");
  });

  it("resolves a prompt whose history arrives before its receipt", () => {
    const sending = pending({ state: "sending" });
    const canonical: Message[] = [...firstTurn, { id: "msg_2", role: "user", text: "두 번째 질문" }];
    const { remaining, aliases } = reconcilePending([sending], canonical);
    expect(remaining).toEqual([]);
    expect(aliases).toEqual([["msg_2", "pending:r1"]]);
    const other: Message[] = [...firstTurn, { id: "msg_3", role: "user", text: "다른 탭의 질문" }];
    expect(reconcilePending([sending], other).remaining).toEqual([sending]);
  });

  it("shows a failed prompt with its error and keeps it until the user acts", () => {
    const failed = pending({ state: "failed", error: "Provider 상태가 변경되었습니다." });
    const list = buildDisplayMessages(firstTurn, EMPTY_OVERLAY, [failed], NO_ALIASES);
    expect(list[2]).toMatchObject({ pending: "failed", pendingError: "Provider 상태가 변경되었습니다." });
    expect(reconcilePending([failed], firstTurn).remaining).toEqual([failed]);
  });

  it("resolves a failed bubble whose message reached history anyway (indeterminate failure)", () => {
    const lost = pending({ state: "failed", failure: "indeterminate", error: "서버와 연결할 수 없습니다." });
    const canonical: Message[] = [...firstTurn, { id: "msg_2", role: "user", text: "두 번째 질문" }];
    const { remaining, aliases } = reconcilePending([lost], canonical);
    expect(remaining).toEqual([]);
    expect(aliases).toEqual([["msg_2", "pending:r1"]]);
    expect(buildDisplayMessages(canonical, EMPTY_OVERLAY, [lost], NO_ALIASES).map((m) => m.id)).toEqual(["u1", "a1", "msg_2"]);
    // A definite rejection never reached Native: identical text elsewhere is not it.
    const rejected = pending({ state: "failed", failure: "definite" });
    expect(reconcilePending([rejected], canonical).remaining).toEqual([rejected]);
    // Known message ID always resolves.
    const withId = pending({ state: "failed", failure: "indeterminate", messageId: "msg_2", text: "다른 글" });
    expect(reconcilePending([withId], canonical).remaining).toEqual([]);
  });

  it("marks accepted prompts that are missing from history after the run as stale", () => {
    const steer = pending({ state: "accepted", messageId: "msg_s", steer: true, seq: 5 });
    const unsure = pending({ key: "pending:u", requestId: "u", state: "uncertain", messageId: "msg_u", seq: 6 });
    const later = pending({ key: "pending:l", requestId: "l", state: "accepted", messageId: "msg_l", seq: 9 });
    const sending = pending({ key: "pending:x", requestId: "x", state: "sending", seq: 4 });
    const marked = markStalePending([steer, unsure, later, sending], 8);
    expect(marked.map((p) => Boolean(p.stale))).toEqual([true, true, false, false]);
    expect(markStalePending(marked, 8)).toBe(marked);
    const list = buildDisplayMessages(firstTurn, EMPTY_OVERLAY, [marked[0]], NO_ALIASES);
    expect(list[2]).toMatchObject({ pending: "accepted", pendingStale: true });
    // An uncertain command the Daemon no longer follows says so on its bubble.
    const command = pending({ key: "pending:c", requestId: "c", state: "uncertain", messageId: "msg_c", matchById: false, command: true, unresolved: true, seq: 7 });
    expect(buildDisplayMessages(firstTurn, EMPTY_OVERLAY, [command], NO_ALIASES)[2]).toMatchObject({ pending: "uncertain", pendingUnresolved: true, pendingCommand: true });
    // A stale prompt that lands later still resolves in place.
    const landed: Message[] = [...firstTurn, { id: "msg_s", role: "user", text: "두 번째 질문" }];
    expect(reconcilePending([marked[0]], landed).aliases).toEqual([["msg_s", "pending:r1"]]);
  });

  it("parses the prompt receipt body", () => {
    expect(receiptOutcome({ requestID: "r", messageID: "msg_1", status: "accepted" })).toEqual({ state: "accepted", messageId: "msg_1" });
    expect(receiptOutcome({ requestID: "r", messageID: "msg_1", status: "uncertain" })).toEqual({ state: "uncertain", messageId: "msg_1" });
    // The Daemon no longer follows it (prompt-receipt-unresolved-v1).
    expect(receiptOutcome({ requestID: "r", messageID: "msg_1", status: "uncertain", unresolved: true })).toEqual({ state: "uncertain", messageId: "msg_1", unresolved: true });
    expect(receiptOutcome({ requestID: "r", messageID: "msg_1", status: "accepted", unresolved: true })).toEqual({ state: "accepted", messageId: "msg_1" });
    expect(receiptOutcome({ requestID: "r", messageID: "msg_1", status: "rejected" })).toMatchObject({ state: "failed" });
    // Closed as rejected: Native refused the dispatch, or answered later that it
    // does not have the message. Either way it never took it, and the wording
    // must not claim a refusal it may not have made.
    const rejected = receiptOutcome({ requestID: "r", messageID: "msg_1", status: "rejected" });
    expect(rejected.error).toBe("Provider가 메시지를 받지 않았습니다.");
    expect(receiptOutcome(undefined)).toEqual({ state: "accepted" });
    // Never received by the Daemon: retryable with the same request ID.
    expect(receiptOutcome({ requestID: "r", status: "unseen" })).toMatchObject({ state: "failed", unseen: true });
    expect(receiptOutcome({ requestID: "r", status: "abandoned" })).toMatchObject({ state: "failed", abandoned: true });
    // Unknown or missing status: not proof of acceptance.
    expect(receiptOutcome({ messageID: "not-a-message" })).toEqual({ state: "uncertain" });
    expect(receiptOutcome({ messageID: "msg_1", status: "later" })).toEqual({ state: "uncertain", messageId: "msg_1" });
  });

  it("matches commands and ID-less receipts to the first new user message, then expires them after the run", () => {
    const command = pending({ key: "pending:c", requestId: "c", text: "/compact", matchById: false, state: "accepted" });
    const steer = pending({ key: "pending:s", requestId: "s", messageId: "msg_s", state: "accepted", seq: 11 });
    const canonical: Message[] = [...firstTurn, { id: "msg_x", role: "user", text: "Summarize the conversation" }];
    const { remaining, aliases } = reconcilePending([command, steer], canonical);
    expect(aliases).toEqual([["msg_x", "pending:c"]]);
    expect(remaining).toEqual([steer]);

    const lost = pending({ key: "pending:c2", requestId: "c2", matchById: false, state: "accepted", seq: 3 });
    expect(expireUnmatchedCommands([lost, steer], 5)).toEqual([steer]);
    expect(expireUnmatchedCommands([lost], 2)).toEqual([lost]);
  });
});

describe("live overlay placement", () => {
  it("places a steer after the live output and its answer after the steer", () => {
    let overlay = overlayWithText(EMPTY_OVERLAY, "a1", "첫 답변 진행 중", false, { seq: 5, run: 1 });
    const steer = pending({ state: "accepted", messageId: "msg_s", steer: true, seq: 6 });
    overlay = overlayWithText(overlay, "a2", "지시를 반영합니다", false, { seq: 7, run: 1 });
    const canonical: Message[] = [{ id: "u1", role: "user", text: "첫 질문" }];
    const list = buildDisplayMessages(canonical, overlay, [steer], NO_ALIASES);
    expect(list.map((m) => m.id)).toEqual(["u1", "a1", "pending:r1", "a2"]);
    expect(list[2]).toMatchObject({ pending: "accepted", pendingSteer: true });
  });

  it("never merges a live answer into the previous turn across a pending prompt", () => {
    const overlay = overlayWithText(EMPTY_OVERLAY, "a2", "두 번째 답변", false, { seq: 11, run: 2 });
    const list = buildDisplayMessages(firstTurn, overlay, [pending({ state: "accepted", messageId: "msg_2" })], NO_ALIASES);
    expect(keys(list)).toEqual(["user:u1", "assistant:a1", "user:pending:r1", "assistant:a2"]);
  });

  it("starts a new turn for a live answer of a new run even without a local prompt (queue drain)", () => {
    const overlay = overlayWithText(EMPTY_OVERLAY, "a2", "대기열 답변", false, { seq: 11, run: 2 });
    const live = buildDisplayMessages(firstTurn, overlay, [], NO_ALIASES);
    expect(keys(live)).toEqual(["user:u1", "assistant:a1", "assistant:a2"]);
    const landed: Message[] = [...firstTurn, { id: "u2", role: "user", text: "대기열 후속" }, { id: "a2", role: "assistant", text: "" }];
    expect(keys(buildDisplayMessages(landed, overlay, [], NO_ALIASES))).toEqual(["user:u1", "assistant:a1", "user:u2", "assistant:a2"]);
  });

  it("keeps multi-step messages of one run in a single turn", () => {
    let overlay = overlayWithText(EMPTY_OVERLAY, "a1", "파일을 읽겠습니다", false, { seq: 3, run: 1 });
    overlay = overlayWithText(overlay, "a2", "완료했습니다", false, { seq: 4, run: 1 });
    const canonical: Message[] = [
      { id: "u1", role: "user", text: "첫 질문" },
      { id: "a1", role: "assistant", text: "" },
    ];
    expect(keys(buildDisplayMessages(canonical, overlay, [], NO_ALIASES))).toEqual(["user:u1", "assistant:a1"]);
    const turns = groupMessagesIntoTurns(buildDisplayMessages(canonical, overlay, [], NO_ALIASES));
    expect(turns[1].kind === "assistant" && turns[1].text).toBe("파일을 읽겠습니다\n\n완료했습니다");
  });

  it("keeps a tool step and the next live step in one turn (finish: tool-calls)", () => {
    const canonical: Message[] = [
      { id: "u1", role: "user", text: "q" },
      { id: "a1", role: "assistant", text: "읽겠습니다", finish: "tool-calls" },
    ];
    const unknown: Message[] = [canonical[0], { ...canonical[1], finish: "unknown" }];
    const overlay = overlayWithText(EMPTY_OVERLAY, "a2", "다음 단계", false, { seq: 4, run: 0 });
    expect(keys(buildDisplayMessages(canonical, overlay, [], NO_ALIASES))).toEqual(["user:u1", "assistant:a1"]);
    expect(keys(buildDisplayMessages(unknown, overlay, [], NO_ALIASES))).toEqual(["user:u1", "assistant:a1"]);
    const stopped: Message[] = [canonical[0], { ...canonical[1], finish: "stop" }];
    expect(keys(buildDisplayMessages(stopped, overlay, [], NO_ALIASES))).toEqual(["user:u1", "assistant:a1", "assistant:a2"]);
  });

  it("keeps earlier streamed messages of a run when the next message starts", () => {
    let overlay = overlayWithText(EMPTY_OVERLAY, "a1", "첫 단계", false, { seq: 3, run: 1 });
    overlay = overlayWithText(overlay, "a2", "둘", false, { seq: 4, run: 1 });
    const canonical: Message[] = [
      { id: "u1", role: "user", text: "첫 질문" },
      { id: "a1", role: "assistant", text: "" },
      { id: "a2", role: "assistant", text: "" },
    ];
    const list = buildDisplayMessages(canonical, overlay, [], NO_ALIASES);
    expect(list.map((m) => m.text)).toEqual(["첫 질문", "첫 단계", "둘"]);
  });

  it("shows a running shell the Daemon found before it printed anything, then its output as it grows", () => {
    const meta = { seq: 3, run: 1 };
    const shell = { key: "s", messageID: "a1", call: "call_probe_21", name: "bash", status: "running", summary: "sleep 45; echo bg-done" };
    let overlay = overlayWithTool(EMPTY_OVERLAY, shell, meta);
    let list = buildDisplayMessages([{ id: "u1", role: "user", text: "q" }], overlay, [], NO_ALIASES);
    expect(list[1].parts).toEqual([
      { id: "live-tool-call_probe_21", kind: "tool", call: "call_probe_21", name: "bash", status: "running", title: "sleep 45; echo bg-done", output: undefined, error: undefined },
    ]);
    overlay = overlayWithTool(overlay, { ...shell, output: "probe-1\n" }, { seq: 4, run: 1 });
    overlay = overlayWithTool(overlay, { ...shell, output: "probe-1\nprobe-2\n" }, { seq: 5, run: 1 });
    expect(overlay.tools.call_probe_21).toMatchObject({ output: "probe-1\nprobe-2\n", seq: 3 });
    // A running report without output keeps what is shown; the final one replaces it.
    overlay = overlayWithTool(overlay, shell, { seq: 6, run: 1 });
    expect(overlay.tools.call_probe_21.output).toBe("probe-1\nprobe-2\n");
    overlay = overlayWithTool(overlay, { ...shell, status: "completed", output: "Command moved to the background (shell ID: sh_1)." }, { seq: 7, run: 1 });
    expect(overlay.tools.call_probe_21).toMatchObject({ status: "completed", output: "Command moved to the background (shell ID: sh_1)." });
    const failed = overlayWithTool(overlay, { ...shell, status: "error", error: "exit 1" }, { seq: 8, run: 1 });
    expect(failed.tools.call_probe_21.output).toBeUndefined();
    // Merged into the part history already has, by its call.
    const canonical: Message[] = [
      { id: "u1", role: "user", text: "q" },
      { id: "a1", role: "assistant", text: "", parts: [{ id: "prt_1", kind: "tool", call: "call_probe_21", name: "bash", status: "running", input: { command: "sleep 45; echo bg-done" } }] },
    ];
    list = buildDisplayMessages(canonical, overlayWithTool(EMPTY_OVERLAY, { ...shell, output: "probe-1\n" }, meta), [], NO_ALIASES);
    expect(list[1].parts).toHaveLength(1);
    expect(list[1].parts?.[0]).toMatchObject({ call: "call_probe_21", status: "running", output: "probe-1\n", input: { command: "sleep 45; echo bg-done" } });
  });

  it("attaches live reasoning and tools to the streaming message", () => {
    let overlay = overlayWithText(EMPTY_OVERLAY, "a1", "실행", false, { seq: 3, run: 1 });
    overlay = overlayWithReasoning(overlay, "a1", "생각 중", { seq: 3, run: 1 });
    overlay = overlayWithTool(overlay, { key: "s", messageID: "a1", call: "c1", name: "bash", status: "running", summary: "ls" }, { seq: 3, run: 1 });
    const list = buildDisplayMessages([{ id: "u1", role: "user", text: "q" }], overlay, [], NO_ALIASES);
    expect(list[1].parts?.map((p) => p.kind)).toEqual(["reasoning", "tool"]);
    expect(list[1].parts?.[1]).toMatchObject({ call: "c1", status: "running", title: "ls" });
  });
});

describe("unverified live text", () => {
  // A preview that began while the stream was down may miss text from before
  // it; the Daemon marks it unverified until history replaces it.
  it("carries the flag from the stream to the message shown", () => {
    const overlay = overlayWithText(EMPTY_OVERLAY, "a1", "중간부터 받은 답변", false, { seq: 3, run: 1 }, true);
    const shown = buildDisplayMessages(firstTurn, overlay, [], NO_ALIASES).find((m) => m.id === "a1");
    expect(shown).toMatchObject({ text: "중간부터 받은 답변", unverified: true });
  });

  it("drops the flag once history holds at least the previewed text", () => {
    const overlay = overlayWithText(EMPTY_OVERLAY, "a1", "답변", false, { seq: 3, run: 1 }, true);
    const canonical: Message[] = [...firstTurn, { id: "a1", role: "assistant", text: "처음부터 끝까지 받은 답변" }];
    const shown = buildDisplayMessages(canonical, overlay, [], NO_ALIASES).find((m) => m.id === "a1");
    expect(shown?.unverified).toBeFalsy();
  });

  it("a verified snapshot clears the flag", () => {
    let overlay = overlayWithText(EMPTY_OVERLAY, "a1", "중간부터", false, { seq: 3, run: 1 }, true);
    overlay = overlayWithText(overlay, "a1", "처음부터 다시 받은 답변", false, { seq: 3, run: 1 }, false);
    const shown = buildDisplayMessages(firstTurn, overlay, [], NO_ALIASES).find((m) => m.id === "a1");
    expect(shown?.unverified).toBeFalsy();
  });
});

describe("scroll anchoring", () => {
  // The virtualizer keeps scroll offsets by item key: reconciliation must not
  // change the key or position of any turn above the one that changes.
  it("keeps every earlier turn key and index through send, stream, steer, landing and completion", () => {
    const steps: Message[][] = [];
    const sent = pending({ state: "sending", seq: 10 });
    steps.push(buildDisplayMessages(firstTurn, EMPTY_OVERLAY, [sent], NO_ALIASES));
    const accepted = { ...sent, state: "accepted" as const, messageId: "msg_2" };
    let overlay = overlayWithText(EMPTY_OVERLAY, "a2", "답", false, { seq: 11, run: 2 });
    steps.push(buildDisplayMessages(firstTurn, overlay, [accepted], NO_ALIASES));
    const steer = pending({ key: "pending:s", requestId: "s", state: "accepted", messageId: "msg_s", steer: true, seq: 12 });
    overlay = overlayWithText(overlay, "a2", "답변 진행", false, { seq: 13, run: 2 });
    const landed: Message[] = [...firstTurn, { id: "msg_2", role: "user", text: "두 번째 질문" }, { id: "a2", role: "assistant", text: "" }];
    steps.push(buildDisplayMessages(landed, overlay, [accepted, steer], NO_ALIASES));
    const done: Message[] = [
      ...landed.slice(0, 3),
      { id: "a2", role: "assistant", text: "답변 진행 완료", finish: "stop" },
      { id: "msg_s", role: "user", text: "두 번째 질문" },
    ];
    const { remaining, aliases } = reconcilePending([accepted, steer], done);
    steps.push(buildDisplayMessages(done, retireOverlay(overlay, done), remaining, new Map(aliases)));
    const keyLists = steps.map((list) => groupMessagesIntoTurns(list).map((t) => t.key));
    for (let i = 1; i < keyLists.length; i++) {
      const prev = keyLists[i - 1];
      expect(keyLists[i].slice(0, prev.length)).toEqual(prev);
    }
    expect(keyLists.at(-1)).toEqual(["u1", "a1", "pending:r1", "a2", "pending:s"]);
  });
});

describe("run completion", () => {
  const live = overlayWithText(EMPTY_OVERLAY, "a1", "완성된 긴 답변입니다", false, { seq: 3, run: 1 });
  const question: Message = { id: "u1", role: "user", text: "q" };

  it("keeps the overlay while canonical text is stale and never shrinks the transcript", () => {
    const stale: Message[] = [question, { id: "a1", role: "assistant", text: "" }];
    const kept = retireOverlay(live, stale);
    expect(overlayIsEmpty(kept)).toBe(false);
    expect(buildDisplayMessages(stale, kept, [], NO_ALIASES)[1].text).toBe("완성된 긴 답변입니다");
  });

  it("drops the overlay once canonical text is complete, without duplicates", () => {
    const fresh: Message[] = [question, { id: "a1", role: "assistant", text: "완성된 긴 답변입니다", finish: "stop" }];
    const retired = retireOverlay(live, fresh);
    expect(overlayIsEmpty(retired)).toBe(true);
    const list = buildDisplayMessages(fresh, retired, [], NO_ALIASES);
    expect(list.map((m) => m.id)).toEqual(["u1", "a1"]);
    expect(list[1].text).toBe("완성된 긴 답변입니다");
  });

  it("retires tools once canonical history has them in a final state", () => {
    const tooled = overlayWithTool(EMPTY_OVERLAY, { key: "s", messageID: "a1", call: "c1", name: "bash", status: "completed" }, { seq: 3, run: 1 });
    const canonical: Message[] = [question, { id: "a1", role: "assistant", text: "", parts: [{ id: "p", kind: "tool", call: "c1", status: "completed" }] }];
    expect(overlayIsEmpty(retireOverlay(tooled, canonical))).toBe(true);
    const running: Message[] = [question, { id: "a1", role: "assistant", text: "", parts: [{ id: "p", kind: "tool", call: "c1", status: "running" }] }];
    expect(overlayIsEmpty(retireOverlay(tooled, running))).toBe(false);
  });
});

describe("history pages", () => {
  const prev = { messages: firstTurn, olderCursor: "older-1" };

  it("keeps the last loaded conversation on an offline response", () => {
    const next = applyHistoryHead(prev, { messages: [], offline: true });
    expect(next).toEqual({ messages: firstTurn, olderCursor: "older-1", offline: true });
  });

  it("keeps older pages when the head page refreshes", () => {
    const loaded = { messages: [{ id: "o1", role: "user", text: "old" } as Message, ...firstTurn], olderCursor: "older-0" };
    const head = applyHistoryHead(loaded, { messages: [firstTurn[1], { id: "u2", role: "user", text: "new" }], older: "head-older" });
    expect(head.messages.map((m) => m.id)).toEqual(["o1", "u1", "a1", "u2"]);
    expect(head.olderCursor).toBe("older-0");
    expect(head.offline).toBe(false);
  });

  it("replaces the list when the head page does not overlap", () => {
    const head = applyHistoryHead(prev, { messages: [{ id: "z", role: "user", text: "z" }], older: "c" });
    expect(head.messages.map((m) => m.id)).toEqual(["z"]);
    expect(head.olderCursor).toBe("c");
  });

  it("removes duplicate IDs from pages", () => {
    const head = applyHistoryHead({ messages: [], olderCursor: "" }, { messages: [firstTurn[0], firstTurn[1], { ...firstTurn[1], text: "새 답변" }] });
    expect(head.messages.map((m) => m.id)).toEqual(["u1", "a1"]);
    expect(head.messages[1].text).toBe("새 답변");
    const older = mergeOlderPage(head.messages, { messages: [{ id: "o", role: "user", text: "o" }, firstTurn[0]], older: "x" });
    expect(older.messages.map((m) => m.id)).toEqual(["o", "u1", "a1"]);
    expect(older.olderCursor).toBe("x");
  });
});

describe("fetch coalescing and gap throttling", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("runs one fetch at a time with a single trailing fetch and never aborts", async () => {
    const started: AbortSignal[] = [];
    const resolvers: (() => void)[] = [];
    const task = createCoalescedTask((signal) => {
      started.push(signal);
      return new Promise<void>((resolve) => resolvers.push(resolve));
    });
    task.request();
    task.request();
    task.request();
    expect(started).toHaveLength(1);
    resolvers[0]();
    await vi.runAllTimersAsync();
    expect(started).toHaveLength(2);
    expect(started[0].aborted).toBe(false);
    resolvers[1]();
    await vi.runAllTimersAsync();
    expect(started).toHaveLength(2);
    task.request();
    task.dispose();
    expect(started[2].aborted).toBe(true);
  });

  it("refetches once per gapped message until the stream re-anchors", () => {
    const latch = createGapLatch();
    expect(latch.gap("a1")).toBe(true);
    expect(latch.gap("a1")).toBe(false);
    expect(latch.gap("a1")).toBe(false);
    expect(latch.gap("a2")).toBe(true);
    latch.clear();
    expect(latch.gap("a2")).toBe(true);
  });

  it("debounces: one trailing call after the last of a burst, none once cancelled", () => {
    const fn = vi.fn();
    const later = createDebounce(fn, 300);
    later.call();
    vi.advanceTimersByTime(200);
    later.call();
    vi.advanceTimersByTime(299);
    expect(fn).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(fn).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(1000);
    expect(fn).toHaveBeenCalledTimes(1);
    later.call();
    later.cancel();
    vi.advanceTimersByTime(1000);
    expect(fn).toHaveBeenCalledTimes(1);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("collapses a burst of stream gaps into one leading and one trailing refetch", () => {
    const fn = vi.fn();
    const throttle = createThrottle(fn, 1000);
    for (let i = 0; i < 20; i++) throttle.call();
    expect(fn).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(1000);
    expect(fn).toHaveBeenCalledTimes(2);
    vi.advanceTimersByTime(5000);
    expect(fn).toHaveBeenCalledTimes(2);
    throttle.call();
    throttle.cancel();
    expect(fn).toHaveBeenCalledTimes(3);
  });

  it("preserves canonical tool id, kind, title and output when merging partial live updates", () => {
    const canonical = [
      {
        id: "m1",
        role: "assistant" as const,
        text: "running",
        parts: [{ id: "part-shell-1", kind: "shell" as const, call: "c1", name: "bash", status: "running", title: "Run tests", output: "line 1" }],
      },
    ];
    const overlay = overlayWithTool(EMPTY_OVERLAY, { key: "s1", messageID: "m1", call: "c1", name: "bash", status: "completed" }, { seq: 1, run: 1 });
    const merged = buildDisplayMessages(canonical, overlay, [], NO_ALIASES);
    const part = merged[0].parts?.[0];
    expect(part?.id).toBe("part-shell-1");
    expect(part?.kind).toBe("shell");
    expect(part?.title).toBe("Run tests");
    expect(part?.output).toBe("line 1");
    expect(part?.status).toBe("completed");
  });
});

