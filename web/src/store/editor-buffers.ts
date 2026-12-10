import { useCallback, useSyncExternalStore } from "react";

// File editor state per workspace, kept outside the Files panel so an unsaved
// buffer survives the panel unmounting (focus or workspace switch, closing the
// mobile tools sheet). The panel writes every edit through; it restores a
// dirty buffer with its original baseline (content and ETag) so a later save
// still hits the 409 conflict check if the file changed meanwhile.

export interface EditorFile {
  path: string;
  content: string;
  size: number;
  truncated?: boolean;
  binary?: boolean;
  etag?: string;
  mtime?: number;
}

export interface EditorEntry {
  /** Selected path ("" = none). */
  path: string;
  /** Last loaded or saved file for `path`. */
  saved: EditorFile | null;
  /** Edited text when it differs from `saved.content`. */
  buffer: string | null;
  recent: string[];
  touched: number;
}

export interface DirtyEditor {
  workspace: string;
  path: string;
}

export const EDITOR_ENTRY_LIMIT = 24;

export function createEditorBuffers(now: () => number = () => Date.now()) {
  const entries = new Map<string, EditorEntry>();
  const listeners = new Set<() => void>();
  let dirtyList: DirtyEditor[] = [];

  function refreshDirty() {
    const next: DirtyEditor[] = [];
    for (const [workspace, e] of entries) if (e.buffer !== null && e.path) next.push({ workspace, path: e.path });
    const same = next.length === dirtyList.length && next.every((d, i) => d.workspace === dirtyList[i].workspace && d.path === dirtyList[i].path);
    if (same) return;
    dirtyList = next;
    for (const fn of listeners) fn();
  }

  // Bounded by evicting the least recently used clean entries. Dirty entries
  // are the user's unsaved work and are never evicted (one per workspace).
  function evict() {
    if (entries.size <= EDITOR_ENTRY_LIMIT) return;
    const clean = [...entries.entries()].filter(([, e]) => e.buffer === null).sort((a, b) => a[1].touched - b[1].touched);
    for (const [workspace] of clean) {
      if (entries.size <= EDITOR_ENTRY_LIMIT) break;
      entries.delete(workspace);
    }
  }

  function patch(workspace: string, change: Partial<EditorEntry>) {
    const prev = entries.get(workspace) ?? { path: "", saved: null, buffer: null, recent: [], touched: 0 };
    entries.delete(workspace);
    entries.set(workspace, { ...prev, ...change, touched: now() });
    evict();
    refreshDirty();
  }

  return {
    get(workspace: string): EditorEntry | undefined {
      return entries.get(workspace);
    },
    /** Selects a path; any buffer of the previous selection is dropped. */
    select(workspace: string, path: string) {
      const recent = entries.get(workspace)?.recent ?? [];
      patch(workspace, {
        path,
        saved: null,
        buffer: null,
        recent: path ? [path, ...recent.filter((p) => p !== path)].slice(0, 8) : recent,
      });
    },
    /** A file finished loading or was refreshed while clean. */
    loaded(workspace: string, file: EditorFile) {
      if (entries.get(workspace)?.path !== file.path) return;
      patch(workspace, { saved: file, buffer: null });
    },
    /** The editor text changed. */
    edit(workspace: string, path: string, text: string) {
      const e = entries.get(workspace);
      if (!e || e.path !== path || !e.saved) return;
      const buffer = text === e.saved.content ? null : text;
      if (buffer === e.buffer) return;
      patch(workspace, { buffer });
    },
    /** A save stored `savedText`; the editor may have moved on to `currentText`. */
    saved(workspace: string, file: EditorFile, currentText: string) {
      if (entries.get(workspace)?.path !== file.path) return;
      patch(workspace, { saved: file, buffer: currentText === file.content ? null : currentText });
    },
    /** The open file was removed or closed. */
    close(workspace: string) {
      if (!entries.has(workspace)) return;
      patch(workspace, { path: "", saved: null, buffer: null });
    },
    /**
     * Drops the state of workspaces that are no longer registered: their
     * files cannot be reached or saved from here any more. Ignores an empty
     * list.
     */
    retain(workspaces: Iterable<string>) {
      const keep = new Set(workspaces);
      // An empty (or not yet loaded) list never proves a workspace is gone:
      // unsaved buffers are only dropped against a real list.
      if (keep.size === 0) return;
      let changed = false;
      for (const workspace of [...entries.keys()]) {
        if (keep.has(workspace)) continue;
        entries.delete(workspace);
        changed = true;
      }
      if (changed) refreshDirty();
    },
    dirty(): DirtyEditor[] {
      return dirtyList;
    },
    subscribe(fn: () => void) {
      listeners.add(fn);
      return () => { listeners.delete(fn); };
    },
  };
}

export const editorBuffers = createEditorBuffers();

/**
 * What a confirmation adds before workspaces are unregistered or detached:
 * their unsaved buffers are dropped with them (see `retain`). "" when none of
 * them has unsaved work. `label` names the workspace beside each path.
 */
export function unsavedLossNotice(
  dirty: readonly DirtyEditor[],
  workspaces: Iterable<string>,
  label?: (workspace: string) => string,
): string {
  const leaving = new Set(workspaces);
  const lost = dirty.filter((d) => leaving.has(d.workspace));
  if (lost.length === 0) return "";
  return `저장하지 않은 편집 내용이 사라집니다: ${lost.map((d) => (label ? `${d.path} (${label(d.workspace)})` : d.path)).join(", ")}`;
}

/** Unsaved buffers across all workspaces (stable until the set changes). */
export function useDirtyEditors(): DirtyEditor[] {
  const sub = useCallback((fn: () => void) => editorBuffers.subscribe(fn), []);
  return useSyncExternalStore(sub, editorBuffers.dirty);
}

/** Warns before leaving the page while any buffer is unsaved. */
export function installUnsavedChangesGuard(target: Pick<Window, "addEventListener">) {
  target.addEventListener("beforeunload", (e: BeforeUnloadEvent) => {
    if (editorBuffers.dirty().length === 0) return;
    e.preventDefault();
    e.returnValue = "";
  });
}
