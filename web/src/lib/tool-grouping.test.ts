import { describe, expect, it } from "vitest";
import type { StoppedCallKind } from "./conversation-format";
import { StepChoices } from "./step-choices";
import { buildAssistantTimeline, stepsTime, stepWords, type AssistantTimelineEntry } from "./tool-grouping";
import type { AttentionItem, ConversationPart, GeneratedSurfaceEntry } from "./types";

type Given = Partial<Parameters<typeof buildAssistantTimeline>[0]>;

const timeline = (parts: ConversationPart[], given: Given = {}) =>
  buildAssistantTimeline({ parts, turnText: "", stopped: new Map(), cutShort: false, live: false, choices: new StepChoices(), surfaces: [], panels: [], attentionItems: [], askedElsewhere: [], ...given });

const read = (id: string, over: Partial<ConversationPart> = {}): ConversationPart => ({ id, kind: "tool", call: id, name: "read", path: `/w/${id}.ts`, status: "completed", ...over });
const bash = (id: string, over: Partial<ConversationPart> = {}): ConversationPart => ({ id, kind: "tool", call: id, name: "bash", input: { command: `run ${id}` }, status: "completed", ...over });
const thought = (id: string, detail = "생각"): ConversationPart => ({ id, kind: "reasoning", detail, status: "completed" });

/** The lines from top to bottom: "a", "a+b" for a group, "(t)a" for a call with its thought, and how each stands unless it is over. */
const lines = (entries: AssistantTimelineEntry[]) =>
  entries.map((entry) => {
    if (entry.kind === "group") return entry.steps.map((step) => step.part.id).join("+");
    if (entry.kind !== "step") return entry.kind;
    const { part, state, thoughts } = entry.step;
    return [thoughts && `(${thoughts.map((t) => t.part.id).join("+")})`, part.id, state !== "done" && `:${state}`].filter(Boolean).join("");
  });

describe("the steps between the paragraphs", () => {
  it("make one line where they follow one another", () => {
    const turnText = "먼저 확인합니다.\n\n수정했습니다.";
    const parts = [thought("t"), read("a"), read("b"), { id: "x", kind: "text", start: 0, end: 9 }, read("c"), bash("d"), { id: "y", kind: "text", start: 9, end: turnText.length }];
    expect(lines(timeline(parts, { turnText }))).toEqual(["t+a+b", "prose", "c+d", "prose"]);
    // A text without letters is none, and does not part them.
    expect(lines(timeline([read("a"), { id: "x", kind: "text", start: 9, end: 11 }, read("b")], { turnText }))).toEqual(["a+b"]);
  });

  it("keep a line of their own while they run, and when they failed or were cut off", () => {
    const stopped = new Map<string, StoppedCallKind>([["f", "stopped"]]);
    const parts = [
      read("a"),
      read("b"),
      bash("c", { status: "running" }),
      read("d"),
      bash("e", { status: "error", error: "exit 1" }),
      bash("f", { status: "error", error: "interrupted" }),
      bash("g", { exit: 2 }),
      bash("h", { exit: 0 }),
    ];
    expect(lines(timeline(parts, { stopped }))).toEqual(["a+b", "c:running", "d", "e:error", "f:stopped", "g:error", "h"]);
  });

  it("did not finish when the run was cut short", () => {
    const parts = [read("a", { status: "running" }), bash("b", { status: "error", error: "…" })];
    expect(lines(timeline(parts, { cutShort: true, stopped: new Map([["b", "cut"]]) }))).toEqual(["a:unfinished", "b:unfinished"]);
  });

  it("join the thought right before a call with it, and do not count what nobody can read", () => {
    expect(lines(timeline([thought("t"), read("a")]))).toEqual(["(t)a"]);
    expect(lines(timeline([thought("t"), thought("u"), read("a")]))).toEqual(["(t+u)a"]);
    expect(lines(timeline([thought("t", " "), read("a")]))).toEqual(["a"]);
    // After the call it is not why the call was made.
    expect(lines(timeline([read("a"), thought("t")]))).toEqual(["a+t"]);
    expect(lines(timeline([thought("t"), thought("u")]))).toEqual(["t+u"]);
    expect(lines(timeline([thought("t")]))).toEqual(["t"]);
  });

  it("are parted by what happened to the run", () => {
    const parts: ConversationPart[] = [read("a"), { id: "n", kind: "retry", detail: "429" }, read("b"), { id: "e", kind: "error", name: "ProviderError", error: "…" }];
    expect(lines(timeline(parts))).toEqual(["a", "n", "b", "e:error"]);
    expect(lines(timeline([read("a"), { id: "error", kind: "error", name: "aborted", error: "Step interrupted" }]))).toEqual(["a", "interrupted"]);
  });
});

describe("a turn that is being written", () => {
  const live = { live: true };

  it("keeps the step it is at on a line of its own", () => {
    expect(lines(timeline([read("a"), read("b"), read("c")], live))).toEqual(["a+b", "c"]);
    expect(lines(timeline([read("a"), read("b"), read("c"), { id: "x", kind: "text", end: 2 }], { ...live, turnText: "끝" }))).toEqual(["a+b+c", "prose"]);
  });

  it("never has fewer lines, however fast call follows call", () => {
    for (const thinks of [false, true]) {
      const parts: ConversationPart[] = [];
      let before = 0;
      const then = (change: () => void) => {
        change();
        const now = timeline(parts, live).length;
        expect(now, parts.map((part) => `${part.id}:${part.status}`).join(" ")).toBeGreaterThanOrEqual(before);
        before = now;
      };
      for (let i = 0; i < 40; i++) {
        if (thinks) then(() => parts.push({ ...thought(`t${i}`), status: "running" }));
        then(() => parts.push(read(`c${i}`, { status: "running" })));
        then(() => parts.splice(-1, 1, read(`c${i}`)));
      }
      expect(before).toBe(2);
    }
  });

  it("is thinking while nothing follows the thought", () => {
    expect(lines(timeline([read("a"), { ...thought("t", ""), status: "running" }], live))).toEqual(["a", "t:running"]);
    expect(lines(timeline([{ ...thought("t"), status: "running" }, read("a", { status: "running" })], live))).toEqual(["t", "a:running"]);
    // Once the turn is over nothing thinks, whatever the part says.
    expect(lines(timeline([read("a"), { ...thought("t"), status: "running" }]))).toEqual(["a+t"]);
  });
});

describe("a line the reader opened", () => {
  it("keeps its steps while the work goes on, and gives them back when it is closed", () => {
    const choices = new StepChoices();
    const parts = [read("a"), read("b"), read("c"), read("d")];
    expect(lines(timeline(parts.slice(0, 3), { live: true, choices }))).toEqual(["a+b", "c"]);
    choices.set("group:a", true, ["a", "b"]);
    expect(lines(timeline(parts, { live: true, choices }))).toEqual(["a+b", "c", "d"]);
    expect(lines(timeline(parts, { choices }))).toEqual(["a+b", "c+d"]);
    choices.set("group:a", false, ["a", "b"]);
    expect(lines(timeline(parts, { choices }))).toEqual(["a+b+c+d"]);
  });

  it("stays by itself when it stands for one step", () => {
    const choices = new StepChoices();
    const parts = [thought("t"), read("a"), read("b"), read("c"), read("d")];
    choices.set("b", true, ["b", "b"]);
    expect(lines(timeline(parts, { choices }))).toEqual(["(t)a", "b", "c+d"]);
  });
});

describe("a card stands where its call does", () => {
  const asks = (call?: string) => ({ id: "per_1", call, kind: "permission", title: "shell" }) as AttentionItem;
  const waiting = [read("x"), read("y"), bash("a", { status: "running" }), bash("b", { status: "running" })];

  it("and for the call, until the request is answered", () => {
    expect(lines(timeline(waiting, { live: true, attentionItems: [asks("a")] }))).toEqual(["x+y", "attention", "b:running"]);
    expect(lines(timeline(waiting, { live: true }))).toEqual(["x+y", "a:running", "b:running"]);
    // Somebody answered elsewhere, and the request is not gone yet.
    expect(lines(timeline([bash("a"), bash("b", { status: "running" })], { attentionItems: [asks("a")] }))).toEqual(["a", "attention", "b:running"]);
  });

  it("also while the card stands below the conversation", () => {
    expect(lines(timeline(waiting, { live: true, askedElsewhere: ["b"] }))).toEqual(["x+y", "a:running"]);
    expect(lines(timeline([bash("b")], { askedElsewhere: ["b"] }))).toEqual(["b"]);
  });

  it("but not for one that the request does not name", () => {
    expect(lines(timeline(waiting, { attentionItems: [asks()] }))).toEqual(["x+y", "a:running", "b:running", "attention"]);
    expect(lines(timeline(waiting, { attentionItems: [asks("z")] }))).toEqual(["x+y", "a:running", "b:running", "attention"]);
  });

  it("when the call drew it, and the line before it ends there", () => {
    const surface = (state: "pending" | "ready") => ({ id: "s1", call: "b", state }) as GeneratedSurfaceEntry;
    expect(lines(timeline([read("a"), read("b"), read("c")], { surfaces: [surface("ready")] }))).toEqual(["a+b", "surface", "c"]);
    expect(lines(timeline(waiting, { live: true, surfaces: [surface("ready")] }))).toEqual(["x+y", "a:running", "b:running", "surface"]);
    // A form is waited for like a request.
    expect(lines(timeline(waiting, { live: true, surfaces: [surface("pending")] }))).toEqual(["x+y", "a:running", "surface"]);
  });
});

describe("the words of a step", () => {
  const words = (part: ConversationPart, given: Given = {}) => {
    const entry = timeline([part], given).find((e) => e.kind === "step");
    if (entry?.kind !== "step") throw new Error("no step");
    const { target, verb, note, reason } = stepWords(entry.step, "/w");
    return [target, verb, note && `· ${note}`, reason && `· ${reason}`].filter(Boolean).join(" ");
  };

  it("say how it stands", () => {
    expect(words(bash("a"))).toBe("run a 실행");
    expect(words(bash("a", { status: "running" }))).toBe("run a 실행 중");
    expect(words(read("a", { status: "error", error: "Error: no such file\n  at x" }))).toBe("a.ts 확인 실패 · Error: no such file");
    expect(words(bash("a", { status: "error", error: "started\n\nCommand timed out after 5 seconds\n" }))).toBe("run a 실행 실패 · Command timed out after 5 seconds");
    // A command that ran to its end and says no did run.
    expect(words(bash("a", { exit: 2 }))).toBe("run a 실행 · 종료 코드 2");
    expect(words(bash("a", { status: "error", exit: 2, error: "FAIL" }))).toBe("run a 실행 실패 · 종료 코드 2");
    expect(words(read("a", { status: "running" }), { cutShort: true })).toBe("a.ts 확인 · 끝나지 않음");
    expect(words(bash("a", { status: "error" }), { stopped: new Map([["a", "stopped"]]) })).toBe("run a 실행 · 중단됨");
    expect(words(thought("t"), { live: true })).toBe("생각하는 중");
  });
});

it("adds up how long the steps took", () => {
  const time = (...durations: (number | undefined)[]) => {
    const [entry] = timeline(durations.map((durationMs, i) => read(`c${i}`, { durationMs })));
    return entry.kind === "group" ? stepsTime(entry.steps) : undefined;
  };
  expect(time(200, undefined, 1500)).toBe("1.7s");
  expect(time(undefined, undefined)).toBe("");
});
