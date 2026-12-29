import { useCallback, useSyncExternalStore } from "react";

// File editor state per workspace, kept outside the Files panel so unsaved
// buffers and open file tabs survive panel unmounting (focus or workspace
// switch, closing the mobile tools sheet). The panel writes every edit through;
// it restores each dirty buffer with its original baseline (content and ETag)
// so a later save still hits the 409 conflict check if the file changed meanwhile.

export interface EditorFile {
  path: string;
  content: string;
  size: number;
  truncated?: boolean;
  binary?: boolean;
  etag?: string;
  mtime?: number;
}

export interface EditorTabState {
  path: string;
  saved: EditorFile | null;
  buffer: string | null;
  /** A later filesystem event or reconnect requires a new disk snapshot. */
  stale?: number;
  scrollTop?: number;
  cursor?: number;
  touched: number;
}

export interface EditorEntry {
  /** Active selected path ("" = none). */
  path: string;
  /** Last loaded or saved file for `path`. */
  saved: EditorFile | null;
  /** Edited text when it differs from `saved.content`. */
  buffer: string | null;
  recent: string[];
  /** Open tabs for this workspace in tab-bar order. */
  tabs: EditorTabState[];
  touched: number;
}

export interface DirtyEditor {
  workspace: string;
  path: string;
}

export function inEditorTree(path: string, root: string): boolean {
  return root === "." || root === "" || path === root || path.startsWith(root + "/");
}

export const EDITOR_ENTRY_LIMIT = 24;
export const EDITOR_TAB_LIMIT = 12;

export function createEditorBuffers(now: () => number = () => Date.now()) {
  const entries = new Map<string, EditorEntry>();
  const listeners = new Set<() => void>();
  let dirtyList: DirtyEditor[] = [];
  let change = 0;

  function entryDirtyPaths(e: EditorEntry): string[] {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const tab of e.tabs) {
      if (tab.buffer !== null && tab.path && !seen.has(tab.path)) {
        seen.add(tab.path);
        out.push(tab.path);
      }
    }
    if (e.buffer !== null && e.path && !seen.has(e.path)) {
      out.push(e.path);
    }
    return out;
  }

  function hasAnyDirty(e: EditorEntry): boolean {
    return e.buffer !== null || e.tabs.some((t) => t.buffer !== null);
  }

  function refreshDirty() {
    const next: DirtyEditor[] = [];
    for (const [workspace, e] of entries) {
      for (const path of entryDirtyPaths(e)) {
        next.push({ workspace, path });
      }
    }
    const same =
      next.length === dirtyList.length &&
      next.every((d, i) => d.workspace === dirtyList[i].workspace && d.path === dirtyList[i].path);
    if (same) return;
    dirtyList = next;
    for (const fn of listeners) fn();
  }

  // Bounded by evicting the least recently used clean entries. Dirty entries
  // are the user's unsaved work and are never evicted.
  function evict() {
    if (entries.size <= EDITOR_ENTRY_LIMIT) return;
    const clean = [...entries.entries()]
      .filter(([, e]) => !hasAnyDirty(e))
      .sort((a, b) => a[1].touched - b[1].touched);
    for (const [workspace] of clean) {
      if (entries.size <= EDITOR_ENTRY_LIMIT) break;
      entries.delete(workspace);
    }
  }

  function evictCleanTabs(tabs: EditorTabState[], keepPath: string): EditorTabState[] {
    if (tabs.length <= EDITOR_TAB_LIMIT) return tabs;
    const copy = [...tabs];
    while (copy.length > EDITOR_TAB_LIMIT) {
      let victimIdx = -1;
      let oldest = Infinity;
      for (let i = 0; i < copy.length; i++) {
        const t = copy[i];
        if (t.path === keepPath || t.buffer !== null) continue;
        if (t.touched < oldest) {
          oldest = t.touched;
          victimIdx = i;
        }
      }
      if (victimIdx < 0) break;
      copy.splice(victimIdx, 1);
    }
    return copy;
  }

  function patch(workspace: string, change: Partial<EditorEntry>) {
    const prev = entries.get(workspace) ?? {
      path: "",
      saved: null,
      buffer: null,
      recent: [],
      tabs: [],
      touched: 0,
    };
    entries.delete(workspace);
    entries.set(workspace, { ...prev, ...change, touched: now() });
    evict();
    refreshDirty();
  }

  return {
    get(workspace: string): EditorEntry | undefined {
      return entries.get(workspace);
    },
    getTab(workspace: string, path: string): EditorTabState | undefined {
      return entries.get(workspace)?.tabs.find((t) => t.path === path);
    },
    tabs(workspace: string): EditorTabState[] {
      return entries.get(workspace)?.tabs ?? [];
    },
    /** Single-file selection (legacy compatibility: drops previous buffers in workspace). */
    select(workspace: string, path: string) {
      const recent = entries.get(workspace)?.recent ?? [];
      const ts = now();
      patch(workspace, {
        path,
        saved: null,
        buffer: null,
        tabs: path ? [{ path, saved: null, buffer: null, touched: ts }] : [],
        recent: path ? [path, ...recent.filter((p) => p !== path)].slice(0, 12) : recent,
      });
    },
    /** Multi-tab selection: opens or activates `path` while preserving all other open tabs. */
    openTab(workspace: string, path: string) {
      const prev = entries.get(workspace);
      const recent = prev?.recent ?? [];
      const existingTabs = prev?.tabs ?? [];
      if (!path) {
        patch(workspace, { path: "", saved: null, buffer: null });
        return;
      }
      const ts = now();
      const existing = existingTabs.find((t) => t.path === path);
      let nextTabs: EditorTabState[];
      if (existing) {
        nextTabs = existingTabs.map((t) => (t.path === path ? { ...t, touched: ts } : t));
      } else {
        nextTabs = evictCleanTabs([...existingTabs, { path, saved: null, buffer: null, touched: ts }], path);
      }
      const active = nextTabs.find((t) => t.path === path)!;
      patch(workspace, {
        path,
        saved: active.saved,
        buffer: active.buffer,
        tabs: nextTabs,
        recent: [path, ...recent.filter((p) => p !== path)].slice(0, 12),
      });
    },
    /** Closes a single tab (or all if path matches the only tab) and activates the next most recent tab. */
    closeTab(workspace: string, path: string): string {
      const prev = entries.get(workspace);
      if (!prev) return "";
      const nextTabs = prev.tabs.filter((t) => t.path !== path);
      if (prev.path !== path) {
        patch(workspace, { tabs: nextTabs });
        return prev.path;
      }
      if (nextTabs.length === 0) {
        patch(workspace, { path: "", saved: null, buffer: null, tabs: [] });
        return "";
      }
      // Pick the most recently touched remaining tab.
      const fallback = nextTabs.reduce((best, cur) => (cur.touched > best.touched ? cur : best), nextTabs[0]);
      patch(workspace, {
        path: fallback.path,
        saved: fallback.saved,
        buffer: fallback.buffer,
        tabs: nextTabs,
      });
      return fallback.path;
    },
    invalidate(workspace: string, paths?: readonly string[]) {
      const e = entries.get(workspace);
      if (!e) return;
      const tabs = e.tabs.map((t) => !paths || paths.some((p) => inEditorTree(t.path, p)) ? { ...t, stale: ++change } : t);
      if (tabs.some((t, i) => t !== e.tabs[i])) patch(workspace, { tabs });
    },
    /** Accept the current disk version only if no later notification arrived. */
    verified(workspace: string, path: string, stale?: number) {
      const e = entries.get(workspace);
      if (!e || !stale) return;
      patch(workspace, { tabs: e.tabs.map((t) => t.path === path && t.stale === stale ? { ...t, stale: undefined } : t) });
    },
    /** Move every tab, including its exact ETag and unsaved text, after
     * the server has renamed the file or directory. */
    renamed(workspace: string, from: string, to: string) {
      const e = entries.get(workspace);
      if (!e || from === to) return;
      const move = (path: string) => inEditorTree(path, from) ? to + path.slice(from.length) : path;
      const tabs = e.tabs.map((tab) => {
        const path = move(tab.path);
        return path === tab.path ? tab : { ...tab, path, saved: tab.saved && { ...tab.saved, path } };
      });
      const path = move(e.path);
      const active = tabs.find((tab) => tab.path === path);
      patch(workspace, { tabs, path, saved: active?.saved ?? null, buffer: active?.buffer ?? null,
        recent: [...new Set(e.recent.map(move))] });
    },
    /** An edit made after the delete was submitted was never confirmed. */
    removed(workspace: string, path: string, confirmed: ReadonlyMap<string, string | null>) {
      const e = entries.get(workspace);
      if (!e) return;
      const tabs = e.tabs.flatMap((tab) => {
        if (!inEditorTree(tab.path, path)) return [tab];
        return tab.buffer !== null && confirmed.get(tab.path) !== tab.buffer ? [{ ...tab, stale: ++change }] : [];
      });
      const active = tabs.find((tab) => tab.path === e.path) ?? tabs.slice().sort((a,b) => b.touched - a.touched)[0];
      patch(workspace, { tabs, path: active?.path ?? "", saved: active?.saved ?? null, buffer: active?.buffer ?? null,
        recent: e.recent.filter((p) => !inEditorTree(p, path)) });
    },
    /** Remembers viewport scroll position and cursor offset for a tab. */
    saveViewState(workspace: string, path: string, scrollTop: number, cursor: number) {
      const prev = entries.get(workspace);
      if (!prev) return;
      const idx = prev.tabs.findIndex((t) => t.path === path);
      if (idx < 0) return;
      const cur = prev.tabs[idx];
      if (cur.scrollTop === scrollTop && cur.cursor === cursor) return;
      const nextTabs = prev.tabs.slice();
      nextTabs[idx] = { ...cur, scrollTop, cursor };
      entries.set(workspace, { ...prev, tabs: nextTabs });
    },
    /** A file finished loading or was refreshed while clean. */
    loaded(workspace: string, file: EditorFile) {
      const e = entries.get(workspace);
      if (!e) return;
      const isSelected = e.path === file.path;
      const tabIdx = e.tabs.findIndex((t) => t.path === file.path);
      if (!isSelected && tabIdx < 0) return;
      const ts = now();
      const nextTabs =
        tabIdx >= 0
          ? e.tabs.map((t, i) => (i === tabIdx ? { ...t, saved: file, buffer: null, stale: undefined, touched: ts } : t))
          : [...e.tabs, { path: file.path, saved: file, buffer: null, touched: ts }];
      patch(workspace, {
        ...(isSelected ? { saved: file, buffer: null } : {}),
        tabs: nextTabs,
      });
    },
    /** The editor text changed. */
    edit(workspace: string, path: string, text: string) {
      const e = entries.get(workspace);
      if (!e) return;
      const tabIdx = e.tabs.findIndex((t) => t.path === path);
      const targetSaved = tabIdx >= 0 ? e.tabs[tabIdx].saved : e.path === path ? e.saved : null;
      if (!targetSaved) return;
      const buffer = text === targetSaved.content ? null : text;
      const prevBuf = tabIdx >= 0 ? e.tabs[tabIdx].buffer : e.buffer;
      if (buffer === prevBuf && (e.path !== path || e.buffer === buffer)) return;
      const ts = now();
      const nextTabs =
        tabIdx >= 0
          ? e.tabs.map((t, i) => (i === tabIdx ? { ...t, buffer, touched: ts } : t))
          : e.tabs;
      patch(workspace, {
        ...(e.path === path ? { buffer } : {}),
        tabs: nextTabs,
      });
    },
    /** A save stored `savedText`; the editor may have moved on to `currentText`. */
    saved(workspace: string, file: EditorFile, currentText: string) {
      const e = entries.get(workspace);
      if (!e) return;
      const isSelected = e.path === file.path;
      const tabIdx = e.tabs.findIndex((t) => t.path === file.path);
      if (!isSelected && tabIdx < 0) return;
      const nextBuf = currentText === file.content ? null : currentText;
      const ts = now();
      const nextTabs =
        tabIdx >= 0
          ? e.tabs.map((t, i) => (i === tabIdx ? { ...t, saved: file, buffer: nextBuf, stale: undefined, touched: ts } : t))
          : e.tabs;
      patch(workspace, {
        ...(isSelected ? { saved: file, buffer: nextBuf } : {}),
        tabs: nextTabs,
      });
    },
    /** Closes the active file (and drops single-selection state for backward compat). */
    close(workspace: string) {
      const e = entries.get(workspace);
      if (!e) return;
      const nextTabs = e.path ? e.tabs.filter((t) => t.path !== e.path) : [];
      patch(workspace, { path: "", saved: null, buffer: null, tabs: nextTabs });
    },
    /**
     * Drops the state of workspaces that are no longer registered: their
     * files cannot be reached or saved from here any more. Ignores an empty
     * list.
     */
    retain(workspaces: Iterable<string>) {
      const keep = new Set(workspaces);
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
      return () => {
        listeners.delete(fn);
      };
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
export function installUnsavedChangesGuard(target: Pick<Window, "addEventListener">, more = () => false) {
  target.addEventListener("beforeunload", (e: BeforeUnloadEvent) => {
    if (editorBuffers.dirty().length === 0 && !more()) return;
    e.preventDefault();
    e.returnValue = "";
  });
}
