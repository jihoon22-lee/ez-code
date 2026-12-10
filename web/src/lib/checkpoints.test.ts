import { describe, expect, test, vi } from "vitest";
import { ApiError } from "./api";
import {
  RESTORE_TEXT,
  matchCheckpoints,
  restoreConfirmText,
  restoreWithUndo,
  type RestoreDeps,
  type SessionCheckpoint,
} from "./checkpoints";

function cp(id: string, messageId: string, label: string): SessionCheckpoint {
  return { id, messageId, label, treeOid: "t-" + id, created: 1 };
}

const turns = [
  { id: "u1", messageId: "msg_1", text: "첫 요청" },
  { id: "u2", messageId: "msg_2", text: "둘째 요청을 길게 적었습니다" },
  { id: "u3", messageId: "msg_3", text: "…" },
];

describe("matchCheckpoints", () => {
  test("a checkpoint belongs to the turn of its Native message ID", () => {
    const map = matchCheckpoints(turns, [cp("a", "msg_2", "아무 말"), cp("b", "msg_1", "첫 요청")]);
    expect(map.get("u2")?.id).toBe("a");
    expect(map.get("u1")?.id).toBe("b");
    expect(map.has("u3")).toBe(false);
  });

  test("a checkpoint saved before a restore is never a turn's checkpoint", () => {
    // Its label repeats the turn's text, so the legacy label match would take it.
    const map = matchCheckpoints(turns, [
      cp("undo", "prerestore:a", "첫 요청"),
      cp("undo2", "prerestore:msg_2", "둘째 요청을 길게 적었습니다"),
    ]);
    expect(map.size).toBe(0);
    const mixed = matchCheckpoints(turns, [cp("undo", "prerestore:a", "첫 요청"), cp("a", "msg_1", "첫 요청")]);
    expect(mixed.get("u1")?.id).toBe("a");
  });

  test("a legacy checkpoint matches the turn its label was cut from", () => {
    const map = matchCheckpoints(turns, [cp("old", "req-9", "둘째 요청을…")]);
    expect([...map.keys()]).toEqual(["u2"]);
  });

  test("a legacy label that reduces to nothing does not match whichever turn asks first", () => {
    // Every text starts with "": the latest turn used to take such a checkpoint.
    const later = [...turns, { id: "u4", messageId: "msg_4", text: "넷째 요청" }];
    const map = matchCheckpoints(later, [cp("old", "req-9", "…"), cp("none", "req-7", "")]);
    // Only the turn whose whole text is that label.
    expect([...map.entries()].map(([turn, c]) => [turn, c.id])).toEqual([["u3", "old"]]);
    expect(matchCheckpoints(later.filter((t) => t.id !== "u3"), [cp("old", "req-9", "…")]).size).toBe(0);
  });

  test("one checkpoint serves one turn, the latest first", () => {
    const same = [
      { id: "u1", messageId: "msg_1", text: "다시" },
      { id: "u2", messageId: "msg_2", text: "다시" },
    ];
    const map = matchCheckpoints(same, [cp("old", "req-1", "다시")]);
    expect([...map.keys()]).toEqual(["u2"]);
  });
});

function harness(answers: Record<string, () => Promise<unknown>>) {
  const notes: { item: Parameters<RestoreDeps["notify"]>[0]; sticky: boolean }[] = [];
  const restored: string[] = [];
  const changed = vi.fn();
  const deps: RestoreDeps = {
    restore: async (id) => {
      restored.push(id);
      return (await answers[id]()) as never;
    },
    notify: (item, sticky) => { notes.push({ item, sticky: Boolean(sticky) }); },
    changed,
  };
  return { deps, notes, restored, changed, last: () => notes[notes.length - 1] };
}

describe("restoreWithUndo", () => {
  test("a Daemon that saved the state first offers 복원 취소, which restores that state", async () => {
    const h = harness({
      cp1: async () => ({ ok: true, id: "cp1", treeOid: "t", undo: "pre1" }),
      pre1: async () => ({ ok: true, id: "pre1", treeOid: "u", undo: "pre2" }),
      pre2: async () => ({ ok: true, id: "pre2", treeOid: "t", undo: "pre3" }),
    });
    expect(await restoreWithUndo(h.deps, "cp1", "restore:s")).toBe(true);
    expect(h.last().item).toMatchObject({ kind: "success", title: RESTORE_TEXT.restored, key: "restore:s" });
    expect(h.last().item.action?.label).toBe("복원 취소");
    // Long enough to read and press: it stays until used or closed.
    expect(h.last().sticky).toBe(true);
    expect(h.changed).toHaveBeenCalledTimes(1);

    h.last().item.action!.run();
    await vi.waitFor(() => expect(h.notes).toHaveLength(2));
    expect(h.restored).toEqual(["cp1", "pre1"]);
    expect(h.last().item).toMatchObject({ kind: "success", title: RESTORE_TEXT.undone, key: "restore:s" });
    expect(h.changed).toHaveBeenCalledTimes(2);
    // The undo may land on work done since the restore: the Daemon saved
    // that too, and the report offers it back.
    expect(h.last().item.action?.label).toBe("다시 복원");
    expect(h.last().sticky).toBe(true);
    h.last().item.action!.run();
    await vi.waitFor(() => expect(h.notes).toHaveLength(3));
    expect(h.restored).toEqual(["cp1", "pre1", "pre2"]);
  });

  test("an undo the Daemon answers without a saved state ends the chain", async () => {
    const h = harness({
      cp1: async () => ({ ok: true, undo: "pre1" }),
      pre1: async () => ({ ok: true }),
    });
    await restoreWithUndo(h.deps, "cp1", "restore:s");
    h.last().item.action!.run();
    await vi.waitFor(() => expect(h.notes).toHaveLength(2));
    expect(h.last().item).toMatchObject({ kind: "success", title: RESTORE_TEXT.undone, detail: RESTORE_TEXT.undoneDetail });
    expect(h.last().item.action).toBeUndefined();
  });

  test("a v0.7.0 Daemon answers without undo: a plain success, no action", async () => {
    for (const answer of [{ ok: true, id: "cp1", treeOid: "t" }, { ok: true, undo: "" }, { ok: true, undo: 7 }, null]) {
      const h = harness({ cp1: async () => answer });
      expect(await restoreWithUndo(h.deps, "cp1", "restore:s")).toBe(true);
      expect(h.last().item).toMatchObject({ kind: "success", title: RESTORE_TEXT.restored });
      expect(h.last().item.action).toBeUndefined();
      expect(h.last().sticky).toBe(false);
    }
  });

  test("a failed restore says why", async () => {
    const h = harness({ cp1: async () => { throw new ApiError(409, "이 작업 경로에서 실행 중인 작업을 중단한 뒤 복원하세요."); } });
    expect(await restoreWithUndo(h.deps, "cp1", "restore:s")).toBe(false);
    expect(h.last().item).toMatchObject({
      kind: "error",
      title: RESTORE_TEXT.failed,
      detail: "이 작업 경로에서 실행 중인 작업을 중단한 뒤 복원하세요.",
    });
    expect(h.last().item.action).toBeUndefined();
    // Toasts of one key replace each other: this one must not take the place
    // of an earlier restore's offer to undo, which is still good.
    expect(h.last().item.key).toBeUndefined();
  });

  test("a failed 복원 취소 says why and can be tried again", async () => {
    let busy = true;
    const h = harness({
      cp1: async () => ({ ok: true, undo: "pre1" }),
      pre1: async () => {
        if (busy) throw new ApiError(409, "이 작업 경로에서 실행 중인 작업을 중단한 뒤 복원하세요.");
        return { ok: true };
      },
    });
    await restoreWithUndo(h.deps, "cp1", "restore:s");
    h.last().item.action!.run();
    await vi.waitFor(() => expect(h.notes).toHaveLength(2));
    expect(h.last().item).toMatchObject({ kind: "error", title: RESTORE_TEXT.undoFailed, key: "restore:s" });
    expect(h.last().item.detail).toContain("실행 중인 작업을 중단한 뒤");
    expect(h.last().sticky).toBe(true);

    busy = false;
    h.last().item.action!.run();
    await vi.waitFor(() => expect(h.notes).toHaveLength(3));
    expect(h.restored).toEqual(["cp1", "pre1", "pre1"]);
    expect(h.last().item).toMatchObject({ kind: "success", title: RESTORE_TEXT.undone });
  });
});

test("the confirmation says the current state can come back only when 복원 취소 is offered", () => {
  const text = restoreConfirmText("첫 요청");
  expect(text).toContain('"첫 요청" 직전에 저장된 파일 상태로');
  expect(text).toContain("복원 취소");
  // True on a Daemon that does not save the state first, too.
  expect(text).toMatch(/복원 취소를 쓸 수 있으면/);
  expect(restoreConfirmText("")).toContain('"선택한 턴"');
});
