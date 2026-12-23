import { describe, expect, it } from "vitest";
import { listAll, listOne } from "./session-list";
import type { Session } from "./types";

const row = (native: string, patch: Partial<Session> = {}): Session =>
  ({ key: `p~${native}`, project: "p1", workspace: "w1", provider: "p", native, title: native, status: "idle", updated: 1, attention: { permissions: 0, questions: 0, known: true }, ...patch }) as Session;

const order = (list: { native: string }[]) => list.map((s) => s.native);

describe("what a list of sessions is made of", () => {
  const a = row("a", { updated: 30 });
  const b = row("b", { updated: 20 });
  const start = listAll([], [b, a], {});

  it("stays the same while a session only works, whatever its title, state and time do", () => {
    expect(order(start)).toEqual(["a", "b"]);
    const began = row("b", { status: "running", updated: 40 });
    const running = listOne(start, began, b);
    expect(order(running), "a run that begins brings it up").toEqual(["b", "a"]);
    const at = row("b", { status: "busy", updated: 50, title: "이름이 생김", attention: { permissions: 1, questions: 0, known: true } });
    expect(listOne(running, at, began)).toBe(running);
    expect(listAll(running, [at, a], { "p~a": a, "p~b": began })).toBe(running);
    const ended = row("b", { updated: 60 });
    expect(listOne(running, ended, at)[0].updated).toBe(60);
  });

  it("changes when a session comes, moves, is archived or goes", () => {
    const more = listOne(start, row("c", { updated: 25 }), undefined);
    expect(order(more)).toEqual(["a", "c", "b"]);
    expect(listOne(start, row("b", { updated: 20, archived: true }), b)).not.toBe(start);
    expect(listOne(start, row("b", { updated: 20, workspace: "w2" }), b)).not.toBe(start);
    expect(order(listAll(more, [a, b], {}))).toEqual(["a", "b"]);
    // Left out and empty mean the same.
    expect(listOne(start, row("b", { updated: 20, archived: false, parentNative: "" }), b)).toBe(start);
  });
});
