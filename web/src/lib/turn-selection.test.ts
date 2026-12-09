import { describe, expect, test } from "vitest";
import { groupMessagesIntoTurns } from "./turn-grouping";
import {
  EMPTY_SELECTION,
  pruneSelection,
  rekeySelection,
  selectableKeys,
  selectAll,
  selectedTurns,
  toggleTurn,
  turnsFrom,
  turnWithQuestion,
} from "./turn-selection";
import type { Message } from "./types";

const messages: Message[] = [
  { id: "u1", role: "user", text: "one" },
  { id: "a1", role: "assistant", text: "two" },
  { id: "a1b", role: "assistant", text: "two more" },
  { id: "u2", role: "user", text: "three" },
  { id: "a2", role: "assistant", text: "four" },
  { id: "pending:r1", clientKey: "pending:r1", role: "user", text: "lost", pending: "failed" },
];
const turns = groupMessagesIntoTurns(messages);
const ordered = selectableKeys(turns);
const keys = (s: { keys: ReadonlySet<string> }) => [...s.keys].sort();

describe("turn selection", () => {
  test("only delivered turns are selectable, grouped assistant messages count once", () => {
    expect(ordered).toEqual(["u1", "a1", "u2", "a2"]);
  });

  test("click toggles and moves the anchor", () => {
    const one = toggleTurn(EMPTY_SELECTION, ordered, "a1");
    expect(keys(one)).toEqual(["a1"]);
    expect(one.anchor).toBe("a1");
    const off = toggleTurn(one, ordered, "a1");
    expect(keys(off)).toEqual([]);
  });

  test("shift-click selects the range from the anchor in either direction", () => {
    const start = toggleTurn(EMPTY_SELECTION, ordered, "a2");
    const range = toggleTurn(start, ordered, "u1", true);
    expect(keys(range)).toEqual(["a1", "a2", "u1", "u2"]);
    expect(range.anchor).toBe("a2");
    const cleared = toggleTurn(range, ordered, "a1", true);
    expect(keys(cleared)).toEqual(["u1"]);
  });

  test("shift without an anchor behaves like a click", () => {
    expect(keys(toggleTurn(EMPTY_SELECTION, ordered, "u2", true))).toEqual(["u2"]);
  });

  test("ranges follow the current order after older turns are prepended", () => {
    const start = toggleTurn(EMPTY_SELECTION, ordered, "u2");
    const older = ["u0", "a0", ...ordered];
    expect(keys(toggleTurn(start, older, "a0", true))).toEqual(["a0", "a1", "u1", "u2"]);
  });

  test("an unknown or unselectable key changes nothing", () => {
    expect(toggleTurn(EMPTY_SELECTION, ordered, "pending:r1")).toBe(EMPTY_SELECTION);
  });

  test("pruning drops vanished turns and keeps identity when nothing changed", () => {
    const sel = selectAll(ordered);
    expect(pruneSelection(sel, ordered)).toBe(sel);
    const pruned = pruneSelection(sel, ["u1", "a1"]);
    expect(keys(pruned)).toEqual(["a1", "u1"]);
    expect(pruned.anchor).toBe("");
  });

  test("selected turns come back in transcript order", () => {
    const sel = toggleTurn(toggleTurn(EMPTY_SELECTION, ordered, "a2"), ordered, "u1");
    expect(selectedTurns(turns, sel).map((t) => t.key)).toEqual(["u1", "a2"]);
  });

  test("from a turn to the end skips undelivered prompts", () => {
    expect(turnsFrom(turns, "u2").map((t) => t.key)).toEqual(["u2", "a2"]);
    expect(turnsFrom(turns, "missing")).toEqual([]);
  });

  test("a selected turn whose start arrives with an older page stays selected", () => {
    // Page 2 begins at a1b; loading page 1 brings a1 in, and the turn's key becomes a1.
    const before = groupMessagesIntoTurns(messages.slice(2));
    const sel = toggleTurn(EMPTY_SELECTION, selectableKeys(before), "a1b");
    const moved = rekeySelection(sel, turns);
    expect(keys(moved)).toEqual(["a1"]);
    expect(moved.anchor).toBe("a1");
    expect(keys(pruneSelection(moved, ordered))).toEqual(["a1"]);
    expect(rekeySelection(moved, turns)).toBe(moved);
  });

  test("question and answer: the user turn before the answer, through the answer", () => {
    expect(turnWithQuestion(turns, "a2").map((t) => t.key)).toEqual(["u2", "a2"]);
    expect(turnWithQuestion(turns, "a1").map((t) => t.key)).toEqual(["u1", "a1"]);
    expect(turnWithQuestion(turns.slice(1), "a1").map((t) => t.key)).toEqual(["a1"]);
    expect(turnWithQuestion(turns, "missing")).toEqual([]);
    // Several prompts in a row before one answer all come along; an undelivered one is left out.
    const burst = groupMessagesIntoTurns([
      { id: "a0", role: "assistant", text: "earlier" },
      { id: "q1", role: "user", text: "first" },
      { id: "q2", role: "user", text: "second" },
      { id: "pending:x", clientKey: "pending:x", role: "user", text: "lost", pending: "failed" },
      { id: "q3", role: "user", text: "third" },
      { id: "a1", role: "assistant", text: "answer" },
    ]);
    expect(turnWithQuestion(burst, "a1").map((t) => t.key)).toEqual(["q1", "q2", "q3", "a1"]);
    expect(turnWithQuestion(burst, "a0").map((t) => t.key)).toEqual(["a0"]);
    // An answer that directly follows another answer does not pull the earlier one in.
    const runs = groupMessagesIntoTurns([
      { id: "u1", role: "user", text: "question" },
      { id: "r1", role: "assistant", text: "first run" },
      { id: "r2", role: "assistant", text: "second run", turnStart: true },
    ]);
    expect(runs.map((t) => t.key)).toEqual(["u1", "r1", "r2"]);
    expect(turnWithQuestion(runs, "r2").map((t) => t.key)).toEqual(["r2"]);
    expect(turnWithQuestion(runs, "r1").map((t) => t.key)).toEqual(["u1", "r1"]);
  });
});
