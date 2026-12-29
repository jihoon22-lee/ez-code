import { describe, expect, it } from "vitest";
import { createEditorBuffers, EDITOR_ENTRY_LIMIT, unsavedLossNotice, type EditorFile } from "./editor-buffers";

function file(path: string, content: string, etag = "e1"): EditorFile {
  return { path, content, size: content.length, etag };
}

describe("editor buffers", () => {
  it("keeps an unsaved buffer with its original baseline after the panel is gone", () => {
    const b = createEditorBuffers();
    b.select("ws1", "a.txt");
    b.loaded("ws1", file("a.txt", "original", "etag-1"));
    b.edit("ws1", "a.txt", "edited");
    // The panel unmounts (workspace switch); another workspace is used.
    b.select("ws2", "b.txt");
    b.loaded("ws2", file("b.txt", "other"));
    const back = b.get("ws1")!;
    expect(back.path).toBe("a.txt");
    expect(back.buffer).toBe("edited");
    expect(back.saved?.etag).toBe("etag-1");
    expect(b.dirty()).toEqual([{ workspace: "ws1", path: "a.txt" }]);
  });

  it("is clean again when the text matches the baseline or after a save", () => {
    const b = createEditorBuffers();
    b.select("ws", "a.txt");
    b.loaded("ws", file("a.txt", "x"));
    b.edit("ws", "a.txt", "y");
    expect(b.dirty()).toHaveLength(1);
    b.edit("ws", "a.txt", "x");
    expect(b.dirty()).toHaveLength(0);
    b.edit("ws", "a.txt", "saving");
    // Typed on while the save was in flight: still dirty against the new baseline.
    b.saved("ws", file("a.txt", "saving", "e2"), "saving more");
    expect(b.get("ws")?.buffer).toBe("saving more");
    b.saved("ws", file("a.txt", "saving more", "e3"), "saving more");
    expect(b.dirty()).toHaveLength(0);
    expect(b.get("ws")?.saved?.etag).toBe("e3");
  });

  it("ignores late writes for a path that is no longer selected", () => {
    const b = createEditorBuffers();
    b.select("ws", "a.txt");
    b.select("ws", "b.txt");
    b.loaded("ws", file("a.txt", "late"));
    b.edit("ws", "a.txt", "late edit");
    expect(b.get("ws")?.saved).toBeNull();
    expect(b.dirty()).toHaveLength(0);
    expect(b.get("ws")?.recent).toEqual(["b.txt", "a.txt"]);
  });

  it("drops the buffer when another file replaces it or the file is closed", () => {
    const b = createEditorBuffers();
    b.select("ws", "a.txt");
    b.loaded("ws", file("a.txt", "x"));
    b.edit("ws", "a.txt", "y");
    b.select("ws", "b.txt");
    expect(b.dirty()).toHaveLength(0);
    b.loaded("ws", file("b.txt", "x"));
    b.edit("ws", "b.txt", "z");
    b.close("ws");
    expect(b.dirty()).toHaveLength(0);
    expect(b.get("ws")?.path).toBe("");
  });

  it("notifies only when the set of unsaved files changes", () => {
    const b = createEditorBuffers();
    let calls = 0;
    b.subscribe(() => { calls++; });
    b.select("ws", "a.txt");
    b.loaded("ws", file("a.txt", "x"));
    b.edit("ws", "a.txt", "y");
    b.edit("ws", "a.txt", "yy");
    b.edit("ws", "a.txt", "yyy");
    expect(calls).toBe(1);
    const first = b.dirty();
    b.edit("ws", "a.txt", "yyyy");
    expect(b.dirty()).toBe(first);
  });

  it("stays bounded by evicting clean entries but never a dirty one", () => {
    let t = 0;
    const b = createEditorBuffers(() => ++t);
    b.select("dirty", "keep.txt");
    b.loaded("dirty", file("keep.txt", "x"));
    b.edit("dirty", "keep.txt", "unsaved");
    for (let i = 0; i < EDITOR_ENTRY_LIMIT + 10; i++) {
      b.select(`ws${i}`, "f.txt");
      b.loaded(`ws${i}`, file("f.txt", "x"));
    }
    expect(b.get("dirty")?.buffer).toBe("unsaved");
    expect(b.get("ws0")).toBeUndefined();
    expect(b.get(`ws${EDITOR_ENTRY_LIMIT + 9}`)).toBeDefined();
  });

  it("forgets workspaces that are no longer registered", () => {
    const b = createEditorBuffers();
    for (const ws of ["kept", "gone"]) {
      b.select(ws, "a.txt");
      b.loaded(ws, file("a.txt", "x"));
      b.edit(ws, "a.txt", "y");
    }
    let calls = 0;
    b.subscribe(() => { calls++; });
    b.retain(["kept", "other"]);
    expect(b.dirty()).toEqual([{ workspace: "kept", path: "a.txt" }]);
    expect(b.get("gone")).toBeUndefined();
    expect(calls).toBe(1);
    b.retain(["kept"]);
    expect(calls).toBe(1);
    // An empty or not-yet-loaded projects list never drops unsaved work.
    b.retain([]);
    expect(b.dirty()).toEqual([{ workspace: "kept", path: "a.txt" }]);
  });
});

describe("unsavedLossNotice", () => {
  const dirty = [
    { workspace: "w1", path: "src/a.ts" },
    { workspace: "w2", path: "README.md" },
    { workspace: "other", path: "x.go" },
  ];

  it("names the unsaved files of the workspaces being unregistered or detached", () => {
    expect(unsavedLossNotice(dirty, ["w1", "w2"])).toBe("저장하지 않은 편집 내용이 사라집니다: src/a.ts, README.md");
    expect(unsavedLossNotice(dirty, ["w2"])).toBe("저장하지 않은 편집 내용이 사라집니다: README.md");
  });

  it("says nothing when those workspaces have no unsaved buffer", () => {
    expect(unsavedLossNotice(dirty, ["w3"])).toBe("");
    expect(unsavedLossNotice([], ["w1"])).toBe("");
    expect(unsavedLossNotice(dirty, [])).toBe("");
  });

  it("adds the workspace when a label is given, so the same path in two worktrees is told apart", () => {
    const both = [
      { workspace: "w1", path: "a.ts" },
      { workspace: "w2", path: "a.ts" },
    ];
    const label = (id: string) => (id === "w1" ? "main" : "feature");
    expect(unsavedLossNotice(both, ["w1", "w2"], label)).toBe("저장하지 않은 편집 내용이 사라집니다: a.ts (main), a.ts (feature)");
  });

  it("follows the live buffers", () => {
    const b = createEditorBuffers();
    b.select("w1", "a.txt");
    b.loaded("w1", file("a.txt", "x"));
    expect(unsavedLossNotice(b.dirty(), ["w1"])).toBe("");
    b.edit("w1", "a.txt", "y");
    expect(unsavedLossNotice(b.dirty(), ["w1"])).toContain("a.txt");
  });
});

it("does not save a moved tab under a reused old filename or discard edits made while deleting", () => {
  const b = createEditorBuffers();
  for (const name of ["a", "a1", "keep"]) {
    b.openTab("w", name);
    b.loaded("w", file(name, "original"));
  }
  b.edit("w", "a", "mine");
  b.saveViewState("w", "a", 152, 9);
  b.renamed("w", "a", "other");
  b.openTab("w", "a");
  b.loaded("w", file("a", "reused name", "e2"));
  expect(b.getTab("w", "other")).toMatchObject({ buffer: "mine", saved: { path: "other", etag: "e1" }, cursor: 9, scrollTop: 152 });
  b.saved("w", file("other", "mine", "e3"), "mine");
  expect(b.getTab("w", "a")?.saved?.content).toBe("reused name");
  expect(b.getTab("w", "a1")?.saved?.path).toBe("a1");
  b.edit("w", "a", "started");
  const snapshot = new Map([["a", "started"]]);
  b.edit("w", "a", "newer");
  b.removed("w", "a", snapshot);
  expect(b.get("w")?.buffer).toBe("newer");
  expect(b.getTab("w","a")?.stale).toBeTruthy();
  b.removed("w", "a", new Map([["a", "newer"]]));
  expect(b.getTab("w", "a")).toBeUndefined();
  expect(b.getTab("w", "a1")?.saved?.path).toBe("a1");
});
