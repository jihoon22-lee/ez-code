import { describe, expect, it } from "vitest";
import type { Provider, Session, StateSnapshot } from "../lib/types";
import { createStateJournal, mergeStateAnswer, type ChangesSince } from "./state-order";

const row = (key: string, patch: Partial<Session> = {}): Session =>
  ({ key, provider: key.split("~")[0], native: key.split("~")[1], status: "idle", updated: 1, ...patch }) as Session;
const provider = (id: string): Provider => ({ id }) as Provider;
const order = (a: Session, b: Session) => (b.updated ?? 0) - (a.updated ?? 0) || a.key.localeCompare(b.key);
const answer = (sessions: Session[], providers = [provider("p")]): StateSnapshot => ({ generation: "g", projects: [], providers, sessions });
const nothing: ChangesSince = { snapshot: false, upserted: new Set(), removed: new Set(), progressed: new Set(), providers: false, projects: false };

describe("what changed while a state read was out", () => {
  it("is nothing when nothing was reported", () => {
    const journal = createStateJournal();
    const read = journal.begin();
    expect(journal.land(read)).toEqual(nothing);
  });

  it("holds whose work was told of after the read left", () => {
    const journal = createStateJournal();
    const early = journal.begin();
    journal.progressed("p~before");
    const read = journal.begin();
    journal.progressed("p~after");
    expect([...journal.land(read).progressed]).toEqual(["p~after"]);
    expect([...journal.land(early).progressed]).toEqual(["p~before", "p~after"]);
    expect(journal.land(journal.begin())).toEqual(nothing);
  });

  it("holds the rows reported after the read left, not the ones before", () => {
    const journal = createStateJournal();
    const early = journal.begin();
    journal.upserted("p~before");
    const read = journal.begin();
    journal.upserted("p~changed");
    journal.removed("p~gone");
    journal.providers();
    const changes = journal.land(read);
    expect([...changes.upserted]).toEqual(["p~changed"]);
    expect([...changes.removed]).toEqual(["p~gone"]);
    expect(changes.providers).toBe(true);
    expect(changes.projects).toBe(false);
    expect([...journal.land(early).upserted].sort()).toEqual(["p~before", "p~changed"]);
  });

  it("takes the last word on a row reported more than once", () => {
    const journal = createStateJournal();
    const read = journal.begin();
    journal.upserted("p~a");
    journal.removed("p~a");
    journal.removed("p~b");
    journal.upserted("p~b");
    const changes = journal.land(read);
    expect([...changes.removed]).toEqual(["p~a"]);
    expect([...changes.upserted]).toEqual(["p~b"]);
  });

  it("says a whole state was applied when the stream sent its snapshot", () => {
    const journal = createStateJournal();
    const read = journal.begin();
    journal.snapshot();
    expect(journal.land(read).snapshot).toBe(true);
    // A read that leaves after the snapshot is newer than it.
    const later = journal.begin();
    expect(journal.land(later).snapshot).toBe(false);
  });

  it("drops the answer of a read that a later read's answer overtook", () => {
    const journal = createStateJournal();
    const first = journal.begin();
    const second = journal.begin();
    expect(journal.land(second).snapshot).toBe(false);
    expect(journal.land(first).snapshot).toBe(true);
  });

  it("applies both answers when they land in the order the reads left", () => {
    const journal = createStateJournal();
    const first = journal.begin();
    const second = journal.begin();
    expect(journal.land(first).snapshot).toBe(false);
    expect(journal.land(second).snapshot).toBe(false);
  });

  it("applies a later read's answer after an earlier read failed, and forgets the rows once no read is out", () => {
    const journal = createStateJournal();
    const first = journal.begin();
    journal.upserted("p~a");
    const second = journal.begin();
    journal.fail(first);
    expect(journal.out).toBe(1);
    expect(journal.land(second)).toEqual(nothing);
    expect(journal.out).toBe(0);
    // Reported while no read was out: no read can be older than it.
    journal.upserted("p~b");
    const third = journal.begin();
    expect(journal.land(third)).toEqual(nothing);
  });
});

describe("a state answer applied among the stream's reports", () => {
  it("is applied as it is when nothing was reported meanwhile", () => {
    const snap = answer([row("p~a"), row("p~b")]);
    expect(mergeStateAnswer(snap, { sessions: [], providers: [], projects: [], progress: {} }, nothing, order)).toEqual(snap);
  });

  it("is not applied at all when a whole state was applied meanwhile", () => {
    expect(mergeStateAnswer(answer([row("p~a")]), { sessions: [], providers: [], projects: [], progress: {} }, { ...nothing, snapshot: true }, order)).toBeNull();
  });

  it("keeps the row the stream reported: a run that ended does not run again", () => {
    const current = { sessions: [row("p~a", { status: "idle", updated: 5 }), row("p~b")], providers: [provider("p")], projects: [], progress: {} };
    const merged = mergeStateAnswer(answer([row("p~a", { status: "running", updated: 4 }), row("p~b")]), current, { ...nothing, upserted: new Set(["p~a"]) }, order);
    expect(merged?.sessions.map((s) => [s.key, s.status])).toEqual([["p~a", "idle"], ["p~b", "idle"]]);
  });

  it("keeps a session created meanwhile, so its Provider is not seen as having listed without it", () => {
    const current = { sessions: [row("p~new", { updated: 9 }), row("p~old")], providers: [provider("p")], projects: [], progress: {} };
    const merged = mergeStateAnswer(answer([row("p~old")]), current, { ...nothing, upserted: new Set(["p~new"]) }, order);
    expect(merged?.sessions.map((s) => s.key)).toEqual(["p~new", "p~old"]);
  });

  it("keeps a newer store's answer separate from streamed changes to the old store", () => {
    const storageScope = "b".repeat(64);
    const moved = answer([row("p~reused", { storageScope })], [{ ...provider("p"), storageScope }]);
    const current = { sessions: [row("p~old")], providers: [provider("p")], projects: [], progress: {} };
    const changes = { ...nothing, removed: new Set(["p~reused"]), upserted: new Set(["p~old"]) };
    expect(mergeStateAnswer(moved, current, changes, order)?.sessions).toEqual(moved.sessions);
    // An intervening provider update makes the provider list authoritative.
    expect(mergeStateAnswer(moved, current, { ...changes, providers: true }, order)).toBeNull();
  });

  it("leaves out a session removed meanwhile", () => {
    const current = { sessions: [row("p~kept")], providers: [provider("p")], projects: [], progress: {} };
    const merged = mergeStateAnswer(answer([row("p~gone"), row("p~kept")]), current, { ...nothing, removed: new Set(["p~gone"]) }, order);
    expect(merged?.sessions.map((s) => s.key)).toEqual(["p~kept"]);
  });

  it("keeps the Providers and Projects the stream reported meanwhile", () => {
    const current = { sessions: [], providers: [provider("now")], projects: [{ id: "now" }] as never, progress: {} };
    const merged = mergeStateAnswer(answer([], [provider("then")]), current, { ...nothing, providers: true, projects: true }, order);
    expect(merged?.providers).toEqual([provider("now")]);
    expect(merged?.projects).toEqual([{ id: "now" }]);
  });

  it("keeps what the stream told of the work meanwhile, and nothing of a session that went", () => {
    const at = (calls: number) => ({ state: "working", calls }) as const;
    const current = { sessions: [], providers: [provider("p")], projects: [], progress: { "p~a": at(9), "p~new": at(1) } };
    const snap: StateSnapshot = { ...answer([]), progress: { "p~a": at(7), "p~b": at(3), "p~gone": at(2), "p~over": at(2) } };
    const changes = { ...nothing, progressed: new Set(["p~a", "p~new", "p~over"]), removed: new Set(["p~gone"]) };
    expect(mergeStateAnswer(snap, current, changes, order)?.progress).toEqual({ "p~a": at(9), "p~b": at(3), "p~new": at(1) });
    // The answer is already of another store of this Provider.
    const moved = { ...snap, providers: [{ ...provider("p"), storageScope: "b".repeat(64) }] };
    expect(mergeStateAnswer(moved, current, changes, order)?.progress).toEqual(snap.progress);
  });

  it("passes on an answer that is no state", () => {
    expect(mergeStateAnswer(null as never, { sessions: [], providers: [], projects: [], progress: {} }, nothing, order)).toBeNull();
    const partial = { revision: 3 } as never;
    expect(mergeStateAnswer(partial, { sessions: [row("p~a")], providers: [], projects: [], progress: {} }, { ...nothing, upserted: new Set(["p~a"]) }, order)).toEqual(partial);
  });
});
