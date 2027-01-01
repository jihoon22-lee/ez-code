import { describe, expect, it } from "vitest";
import { answerAtWork, buildSplitRows, createListKeeper, createTurnGrouper, groupMessagesIntoTurns, modelChanges, parseUnifiedDiffHunks } from "./turn-grouping";
import type { Message } from "./types";

describe("modelChanges", () => {
  it("names the answers of another model than the one before, not the first one and not those that tell no model", () => {
    const models = ["a/one", "a/one", "b/two", undefined, "b/two", "a/one"];
    const turns = groupMessagesIntoTurns(
      models.flatMap((model, i): Message[] => [
        { id: `u${i}`, role: "user", text: "go" },
        { id: `a${i}`, role: "assistant", text: "done", model },
      ]),
    );
    const changed = modelChanges(turns);
    expect(turns.filter((turn) => changed.has(turn.key)).map((turn) => turn.key)).toEqual(["a2", "a5"]);
    expect(modelChanges([]).size).toBe(0);
  });
});

describe("groupMessagesIntoTurns", () => {
  it("marks a turn whose live preview may miss its beginning, whichever of its messages says so", () => {
    const turns = groupMessagesIntoTurns([
      { id: "u1", role: "user", text: "go" },
      { id: "a1", role: "assistant", text: "first" },
      { id: "a2", role: "assistant", text: "second", unverified: true },
      { id: "u2", role: "user", text: "next" },
      { id: "a3", role: "assistant", text: "whole" },
    ]);
    expect(turns[1]).toMatchObject({ kind: "assistant", unverified: true });
    expect(turns[3]).not.toHaveProperty("unverified");
  });

  it("merges consecutive assistant messages into a single turn with summed tokens and shifted offsets", () => {
    const messages: Message[] = [
      { id: "u1", role: "user", text: "Fix bug" },
      {
        id: "a1",
        role: "assistant",
        text: "Checking file",
        created: 1000,
        model: "pics/PICS LLM",
        usage: { total: 120 },
        parts: [
          { id: "t1", kind: "text", start: 0, end: 13 },
          { id: "tool1", kind: "tool", name: "read", path: "main.go" },
        ],
      },
      {
        id: "a2",
        role: "assistant",
        text: "Done fixing!",
        created: 1050,
        model: "pics/PICS LLM",
        usage: { total: 230 },
        parts: [{ id: "t2", kind: "text", start: 0, end: 12 }],
      },
      { id: "u2", role: "user", text: "Thanks" },
    ];

    const turns = groupMessagesIntoTurns(messages);
    expect(turns).toHaveLength(3);
    expect(turns[0].kind).toBe("user");
    expect(turns[1].kind).toBe("assistant");
    expect(turns[2].kind).toBe("user");

    if (turns[1].kind === "assistant") {
      expect(turns[1].messageIds).toEqual(["a1", "a2"]);
      expect(turns[1].totalTokens).toBe(350);
      expect(turns[1].text).toBe("Checking file\n\nDone fixing!");
      expect(turns[1].parts).toHaveLength(3);
      expect(turns[1].parts[0].kind).toBe("text");
      expect(turns[1].parts[1].kind).toBe("tool");
      expect(turns[1].parts[2].kind).toBe("text");
      expect(turns[1].text.slice(turns[1].parts[2].start, turns[1].parts[2].end)).toBe("Done fixing!");
    }
  });
});

describe("createTurnGrouper", () => {
  const user = (id: string, text = "질문"): Message => ({ id, role: "user", text });
  const assistant = (id: string, text: string, more: Partial<Message> = {}): Message => ({ id, role: "assistant", text, ...more });

  it("keeps every turn but the streamed one as the object it was", () => {
    const history = Array.from({ length: 41 }, (_, i) => (i % 2 ? assistant("a" + i, "답 " + i) : user("u" + i)));
    const group = createTurnGrouper();
    const first = group([...history, assistant("live", "스트")]);
    const second = group([...history, assistant("live", "스트리밍")]);
    expect(second).toEqual(groupMessagesIntoTurns([...history, assistant("live", "스트리밍")]));
    expect(second).toHaveLength(first.length);
    for (let i = 0; i < first.length - 1; i++) expect(second[i]).toBe(first[i]);
    expect(second.at(-1)).not.toBe(first.at(-1));
    expect(second.at(-1)).toMatchObject({ kind: "assistant", text: "스트리밍" });
  });

  it("groups the turn at the change again when the new message joins it", () => {
    const group = createTurnGrouper();
    const base = [user("u1"), assistant("a1", "첫 단계")];
    const first = group(base);
    const second = group([...base, assistant("a2", "둘째 단계")]);
    expect(second).toEqual(groupMessagesIntoTurns([...base, assistant("a2", "둘째 단계")]));
    expect(second).toHaveLength(2);
    expect(second[0]).toBe(first[0]);
    // The earlier answer is not changed under whoever still holds it.
    expect(first[1]).toMatchObject({ messageIds: ["a1"], text: "첫 단계" });
    expect(second[1]).toMatchObject({ messageIds: ["a1", "a2"] });
  });

  it("keeps a turn after the change when its messages are the same objects", () => {
    const group = createTurnGrouper();
    const tail = [user("u2"), assistant("a2", "둘째 답")];
    const first = group([user("u1"), assistant("a1", "첫 답"), ...tail]);
    const second = group([user("u1"), assistant("a1", "첫 답을 고침"), ...tail]);
    expect(second[1]).not.toBe(first[1]);
    expect(second[2]).toBe(first[2]);
    expect(second[3]).toBe(first[3]);
    // The same list again: the same turns.
    const again = group(second.flatMap((t) => (t.kind === "user" ? [t.message] : t.messages)));
    again.forEach((turn, i) => expect(turn).toBe(second[i]));
  });

  it("rebuilds just a split assistant answer and keeps the untouched suffix on prepend", () => {
    const current = [
      assistant("a2", "둘째", { usage: { total: 6 }, timing: { durationMs: 200, source: "estimated" } }),
      assistant("a3", "셋째", { usage: { total: 2 } }),
      user("u"), assistant("answer", "응답"),
    ];
    const group = createTurnGrouper();
    const prior = group(current);
    const before = structuredClone(prior);
    const list = [user("old"), assistant("a1", "첫째", { usage: { total: 5 } }), ...current];
    const turns = group(list);
    expect(turns).toEqual(groupMessagesIntoTurns(list));
    expect(turns[1]).toMatchObject({ text: "첫째\n\n둘째\n\n셋째", totalTokens: 13 });
    expect(turns[2]).toBe(prior[1]);
    expect(turns[3]).toBe(prior[2]);
    expect(prior).toEqual(before);
    expect(group(list)).toBe(turns);
    expect(group([...list])).toBe(turns);
  });

  it("respects explicit run boundaries and overlapping page updates", () => {
    const group = createTurnGrouper();
    const original = [assistant("a", "새 실행", { turnStart: true }), user("q"), assistant("b", "마지막")];
    const prev = group(original);
    const next = [assistant("older", "이전"), ...original];
    const after = group(next);
    expect(after[1]).toBe(prev[0]);
    const revised = [user("earlier"), ...next.slice(0, -1), { ...next[3], text: "정정" }];
    expect(group(revised)).toEqual(groupMessagesIntoTurns(revised));
    expect(prev[2]).toMatchObject({ text: "마지막" });
  });

  it("agrees with a fresh grouping through appended, changed, removed and re-keyed messages", () => {
    const group = createTurnGrouper();
    let seed = 7;
    const random = (n: number) => (seed = (seed * 1103515245 + 12345) & 0x7fffffff) % n;
    let list: Message[] = [];
    let serial = 0;
    for (let step = 0; step < 400; step++) {
      const next = [...list];
      const at = next.length ? random(next.length) : 0;
      switch (random(6)) {
        case 0:
        case 1:
          next.push(random(3) ? assistant("m" + ++serial, "답 " + serial, random(5) ? {} : { turnStart: true }) : user("m" + ++serial));
          break;
        case 2:
          if (next.length) next[at] = { ...next[at], text: next[at].text + " 더" };
          break;
        case 3:
          if (next.length) next.splice(at, 1);
          break;
        case 4:
          if (next.length) next[at] = { ...next[at], clientKey: "k" + ++serial };
          break;
        default:
          next.splice(at, 0, random(2) ? assistant("m" + ++serial, "끼어든 답") : user("m" + ++serial));
      }
      list = next;
      expect(group(list)).toEqual(groupMessagesIntoTurns(list));
    }
  });
});

describe("createListKeeper", () => {
  it("gives back the earlier list while the items are the same", () => {
    const empty: string[] = [];
    const keep = createListKeeper(empty);
    const first = keep("turn", ["a", "b"]);
    expect(keep("turn", ["a", "b"])).toBe(first);
    expect(keep("other", ["a", "b"])).not.toBe(first);
    const changed = keep("turn", ["a", "c"]);
    expect(changed).toEqual(["a", "c"]);
    expect(keep("turn", ["a", "c"])).toBe(changed);
    expect(keep("turn", [])).toBe(empty);
    expect(keep("turn", ["a", "c"])).not.toBe(changed);
  });
});

describe("parseUnifiedDiffHunks", () => {
  it("parses multi-hunk unified diff into apply-ready patches and split rows", () => {
    const diff = [
      "diff --git a/foo.ts b/foo.ts",
      "--- a/foo.ts",
      "+++ b/foo.ts",
      "@@ -1,3 +1,3 @@",
      " line1",
      "-old2",
      "+new2",
      " line3",
      "@@ -10,2 +10,3 @@",
      " line10",
      "+added11",
      " line11",
      "",
    ].join("\n");

    const parsed = parseUnifiedDiffHunks(diff);
    expect(parsed.hunks).toHaveLength(2);
    expect(parsed.added).toBe(2);
    expect(parsed.deleted).toBe(1);
    expect(parsed.hunks[0].patch).toContain("--- a/foo.ts");
    expect(parsed.hunks[0].patch).toContain("@@ -1,3 +1,3 @@");
    expect(parsed.hunks[1].patch).not.toContain("-old2");

    const split = buildSplitRows(parsed.hunks[0].lines);
    expect(split).toHaveLength(3);
    expect(split[1].left?.kind).toBe("del");
    expect(split[1].right?.kind).toBe("add");
  });
});

describe("answerAtWork", () => {
  const at = (...messages: Message[]) => answerAtWork(groupMessagesIntoTurns(messages))?.id;
  const asked = (id: string, over: Partial<Message> = {}): Message => ({ id, role: "user", text: "go", ...over });
  const answer: Message = { id: "a1", role: "assistant", text: "", parts: [] };

  it("is the last answer, also while a question below it waits to be read", () => {
    expect(at(asked("u1"), answer)).toBe("a1");
    expect(at(asked("u1"), answer, asked("u2", { pending: "accepted" }), asked("u3", { pending: "sending" }))).toBe("a1");
  });

  it("is none while the run has not answered the last question", () => {
    expect(at(asked("u1"), answer, asked("u2"))).toBeUndefined();
    expect(at(asked("u1"), answer, asked("u2"), asked("u3", { pending: "accepted" }))).toBeUndefined();
    expect(at()).toBeUndefined();
  });
});
