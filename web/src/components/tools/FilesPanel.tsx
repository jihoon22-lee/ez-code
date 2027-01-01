import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  Copy,
  ExternalLink,
  FileCode2,
  FilePlus2,
  Folder,
  FolderPlus,
  MessageSquareQuote,
  MoreHorizontal,
  Pencil,
  Save,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { importFailureText } from "../../lib/import-failure";
import { api, ApiError } from "../../lib/api";
import { copyText } from "../../lib/clipboard";
import { externalEditorLabel, openInExternalEditor } from "../../lib/external-editor";
import { shortcutLabel } from "../../lib/shortcuts";
import { absolutePath, buildFileMenu, quoteText, terminalFolder, type FileMenuState } from "../../lib/menus/file-menus";
import { cn } from "../../lib/utils";
import { streamBus, useAppStore } from "../../store/app-store";
import { editorBuffers, inEditorTree, useDirtyEditors, type EditorFile } from "../../store/editor-buffers";
import { toast } from "../../store/toast-store";
import { changedPaths as changedPathsOf, useWorkspaceGit } from "../../store/workspace-git";
import { useUI } from "../../store/ui-store";
import { ActionMenu, afterMenu, ContextMenuArea } from "../../ui/action-menu";
import { Modal } from "../../ui/dialog";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Button, Input } from "../../ui/primitives";
import { EditorTabs, type OpenEditorTab } from "./EditorTabs";
import { findEditorMatches, type EditorSearchMatch } from "./editor-search";
import { fileEditBlock } from "./files-state";

interface TreeEntry {
  name: string;
  path: string;
  kind: "directory" | "file" | "symlink";
  size?: number;
}

interface SearchMatch {
  path: string;
  line?: number;
  text?: string;
}

type FileContent = EditorFile;

const readEditorFile = (workspace: string, path: string) =>
  api<FileContent>(`/api/workspaces/${encodeURIComponent(workspace)}/file?view=edit&path=${encodeURIComponent(path)}`);

interface DirectoryState { checked?: number; error?: string; loading?: boolean }

export function FilesPanel({ workspaceId, mobile, active = true, quoteSessionKey }: { workspaceId: string; mobile?: boolean; active?: boolean; quoteSessionKey?: string }) {
  const mobileToolsOpen = useUI((s) => s.mobileToolsOpen);
  const panelVisible = active && (!mobile || mobileToolsOpen);
  const fileTarget = useUI((s) => s.fileTarget);
  const clearFileTarget = useUI((s) => s.clearFileTarget);
  const insertQuote = useUI((s) => s.insertQuote);
  const jumpToFile = useUI((s) => s.jumpToFile);
  const openTerminalIn = useUI((s) => s.openTerminalIn);
  const theme = useUI((s) => s.theme);
  const externalEditor = useUI((s) => s.externalEditor);
  const externalEditorTemplate = useUI((s) => s.externalEditorTemplate);
  const workspaceDirectory = useAppStore(
    (s) => s.projects.flatMap((p) => p.workspaces).find((w) => w.id === workspaceId)?.directory ?? "",
  );
  // Which files Git reports as changed, from the workspace's shared status.
  const git = useWorkspaceGit(workspaceId);
  const changedPaths = useMemo(() => new Set(changedPathsOf(git.data)), [git.data]);

  const [entriesByDir, setEntriesByDir] = useState<Record<string, TreeEntry[]>>({});
  const [dirState, setDirState] = useState<Record<string, DirectoryState>>({});
  const [cursorByDir, setCursorByDir] = useState<Record<string, string>>({});
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  // An unsaved buffer of this workspace outlives the panel: restore it with
  // its original baseline (no refetch, so a later save still detects an
  // external change through the ETag). A clean selection is reloaded.
  const [restored] = useState(() => {
    const entry = editorBuffers.get(workspaceId);
    return { entry, dirty: Boolean(entry?.path && entry.saved && entry.buffer !== null) };
  });
  const [selectedPath, setSelectedPath] = useState(restored.dirty ? restored.entry!.path : "");
  const [targetLine, setTargetLine] = useState<number | undefined>();
  const fileRequest = useRef(0);
  const savedFile = useRef<FileContent | null>(restored.dirty ? restored.entry!.saved : null);
  const [file, setFile] = useState<FileContent | null>(restored.dirty ? restored.entry!.saved : null);
  const [loadingFile, setLoadingFile] = useState(false);

  // Create / Rename / Delete state
  const [createMode, setCreateMode] = useState<"file" | "directory" | null>(null);
  const [createPath, setCreatePath] = useState("");
  const [renameTarget, setRenameTarget] = useState<TreeEntry | null>(null);
  const [renameTo, setRenameTo] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<TreeEntry | null>(null);
  const dirtyEditors = useDirtyEditors();
  const deleteEdits = dirtyEditors.filter((d) => d.workspace === workspaceId && deleteTarget && inEditorTree(d.path, deleteTarget.path));
  const moving = useRef<{ from: string; to: string } | null>(null);
  const [mutating, setMutating] = useState(false);
  const [comparison, compare] = useState<{ path: string; disk: string; buffer: string } | null>(null);
  const [readProblem, setReadProblem] = useState("");
  const [pendingCloseTab, setPendingCloseTab] = useState<{ path: string; closeAll?: boolean } | null>(null);

  // Multi-tab state + in-file search state
  const [openTabs, setOpenTabs] = useState<OpenEditorTab[]>(() =>
    editorBuffers.tabs(workspaceId).map((t) => ({ path: t.path, dirty: t.buffer !== null })),
  );
  const [dirty, setDirty] = useState(restored.dirty);
  const [saving, setSaving] = useState(false);
  const [findOpen, setFindOpen] = useState(false);
  const [findQuery, setFindQuery] = useState("");
  const [findCaseSensitive, setFindCaseSensitive] = useState(false);
  const [findMatches, setFindMatches] = useState<EditorSearchMatch[]>([]);
  const [findIndex, setFindIndex] = useState(0);
  const findInputRef = useRef<HTMLInputElement>(null);

  const syncOpenTabs = useCallback(() => {
    setOpenTabs(editorBuffers.tabs(workspaceId).map((t) => ({ path: t.path, dirty: t.buffer !== null })));
  }, [workspaceId]);

  // Search state
  const [searchMode, setSearchMode] = useState<"name" | "text">("name");
  const [query, setQuery] = useState("");
  const [searchResult, setSearchResult] = useState<{
    lookup: string;
    matches: SearchMatch[];
    truncated?: boolean;
    error?: string;
  }>();
  const searchQuery = query.trim();
  const searchKey = JSON.stringify([workspaceId, searchMode, searchQuery]);
  const currentSearch = searchResult?.lookup === searchKey ? searchResult : undefined;
  const matches = currentSearch?.matches ?? [];
  const searching = Boolean(searchQuery && workspaceId && !currentSearch);
  // The editor's code chunks load on demand; one that cannot be fetched (a new
  // deploy, no connection) shows a message with a retry instead of a blank pane.
  const [editorFailure, setEditorFailure] = useState<unknown>(null);
  const [editorAttempt, setEditorAttempt] = useState(0);

  const treeScrollRef = useRef<HTMLDivElement>(null);
  const cmHostRef = useRef<HTMLDivElement>(null);
  const suppressDirtyRef = useRef(false);
  const cmApiRef = useRef<{
    view: {
      destroy: () => void;
      dispatch: (spec: unknown) => void;
      state: {
        doc: {
          toString: () => string;
          line: (n: number) => { from: number };
          lineAt: (pos: number) => { number: number };
          lines: number;
        };
        selection: { main: { from: number; to: number } };
      };
      scrollDOM: HTMLElement;
    };
    reconfigureTheme: (nextLight: boolean) => void;
    scrollToLine: (lineNo: number) => void;
    applySearchHighlights: (matches: EditorSearchMatch[], activeIdx: number) => void;
    scrollToRange: (from: number, to: number) => void;
  } | null>(null);
  const themeRef = useRef(theme);
  themeRef.current = theme;

  const dirRequests = useRef(new Map<string, number>());
  const loadDir = useCallback(
    async (dirPath: string, cursor = "") => {
      if (!workspaceId) return;
      const request = (dirRequests.current.get(dirPath) ?? 0) + 1;
      dirRequests.current.set(dirPath, request);
      setDirState((prev) => ({ ...prev, [dirPath]: { ...prev[dirPath], loading: true } }));
      try {
        const params = new URLSearchParams({ path: dirPath });
        if (cursor) params.set("cursor", cursor);
        const res = await api<{ entries?: TreeEntry[]; nextCursor?: string }>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/tree?${params.toString()}`,
        );
        if (dirRequests.current.get(dirPath) !== request) return;
        if (!Array.isArray(res.entries)) throw new Error("목록 형식 오류");
        const filtered = res.entries.filter((e) => e.name !== ".git");
        setEntriesByDir((prev) => ({
          ...prev,
          [dirPath]: cursor ? [...(prev[dirPath] ?? []), ...filtered] : filtered,
        }));
        setCursorByDir((prev) => ({ ...prev, [dirPath]: res.nextCursor ?? "" }));
        setDirState((prev) => ({ ...prev, [dirPath]: { checked: Date.now() } }));
      } catch (err) {
        if (dirRequests.current.get(dirPath) !== request) return;
        setDirState((prev) => ({ ...prev, [dirPath]: { checked: prev[dirPath]?.checked,
          error: err instanceof ApiError ? err.message : "작업 경로를 확인하세요." } }));
      }
    },
    [workspaceId],
  );

  useEffect(() => {
    // No event listener existed while the panel was closed.
    editorBuffers.invalidate(workspaceId);
    if (workspaceId) void loadDir("");
    // A counter, not a node: a file still loading for this workspace is dropped.
    const requests = fileRequest;
    return () => { requests.current++; };
  }, [workspaceId, loadDir]);

  // Real-time fsnotify refresh for workspace file tree
  useEffect(() => {
    if (!workspaceId) return;
    let active = true;
    let serial = 0;
    const refresh = (paths?: string[]) => {
      const touches = (path: string) => !paths || paths.some((item) => item === "." || path === item || path.startsWith(item + "/"));
      for (const dir of ["", ...Object.keys(expanded).filter((key) => expanded[key])]) {
        if (touches(dir) || paths?.some((item) => parentDirOf(item) === dir)) void loadDir(dir);
      }
      editorBuffers.invalidate(workspaceId, paths);
      syncOpenTabs();
      const base = savedFile.current;
      if (!base || dirty || saving || !touches(base.path) || (moving.current && inEditorTree(base.path, moving.current.from))) return;
      const stamp = editorBuffers.getTab(workspaceId, base.path)?.stale;
      const seq = ++serial;
      const stillClean = () => {
        const doc = cmApiRef.current?.view.state.doc;
        return active && seq === serial && savedFile.current === base && (!doc || doc.toString() === base.content);
      };
      void readEditorFile(workspaceId, base.path)
        .then((next) => {
          if (!stillClean() || next.path !== base.path) return;
          editorBuffers.verified(workspaceId, base.path, stamp);
          setReadProblem("");
          if (next.etag === base.etag && next.size === base.size && next.content === base.content && next.binary === base.binary) return;
          savedFile.current = next;
          editorBuffers.loaded(workspaceId, next);
          setFile(next);
        }).catch((err) => {
          if (!stillClean()) return;
          if (!(err instanceof ApiError) || err.status !== 404) {
            setReadProblem("파일 변경 여부를 확인하지 못했습니다.");
            return;
          }
          savedFile.current = null;
          const nextPath = editorBuffers.closeTab(workspaceId, base.path);
          syncOpenTabs();
          if (nextPath) {
            activateAfterDelete(nextPath);
          } else {
            setFile(null);
            setSelectedPath("");
            setDirty(false);
          }
          toast(`${base.path} 파일이 삭제되었습니다`, "info");
        });
    };
    const offChange = streamBus.onWorkspaceChanged((ev) => {
      if (ev.workspace === workspaceId && ev.kinds.includes("files")) refresh(ev.paths);
    });
    const offResync = streamBus.onResync(() => refresh());
    return () => { active = false; offChange(); offResync(); };
  }, [workspaceId, loadDir, expanded, dirty, saving, syncOpenTabs]);

  const saveCurrentViewState = useCallback(() => {
    const cm = cmApiRef.current;
    const curPath = savedFile.current?.path;
    if (!cm || !curPath) return;
    editorBuffers.saveViewState(workspaceId, curPath, cm.view.scrollDOM.scrollTop, cm.view.state.selection.main.from);
  }, [workspaceId]);

  const openFile = useCallback(
    async (path: string, line?: number, force = false) => {
      if (!workspaceId) return;
      if (moving.current && inEditorTree(path, moving.current.to)) return;
      setReadProblem("");
      if (!force && path === selectedPath && file && (dirty || saving || line !== undefined)) {
        setTargetLine(line);
        if (line) cmApiRef.current?.scrollToLine(line);
        return;
      }
      if (!path) {
        if (!force && dirty && selectedPath) {
          setPendingCloseTab({ path: selectedPath, closeAll: true });
          return;
        }
        saveCurrentViewState();
        fileRequest.current++;
        savedFile.current = null;
        editorBuffers.close(workspaceId);
        syncOpenTabs();
        setFile(null);
        setSaving(false);
        setSelectedPath("");
        setTargetLine(undefined);
        setDirty(false);
        setLoadingFile(false);
        return;
      }

      saveCurrentViewState();
      const request = ++fileRequest.current;
      editorBuffers.openTab(workspaceId, path);
      syncOpenTabs();

      // Keep a dirty baseline even when the file changed. A clean stale
      // tab has to be re-read before it can become editable again.
      const existingTab = editorBuffers.getTab(workspaceId, path);
      if (existingTab?.saved && (existingTab.buffer !== null || (!force && !existingTab.stale))) {
        savedFile.current = existingTab.saved;
        setFile(existingTab.saved);
        setSaving(false);
        setSelectedPath(path);
        setTargetLine(line);
        setDirty(existingTab.buffer !== null);
        setLoadingFile(false);
        return;
      }

      savedFile.current = null;
      setFile(null);
      setSaving(false);
      setSelectedPath(path);
      setTargetLine(line);
      setDirty(false);
      setLoadingFile(true);
      try {
        let stamp = existingTab?.stale;
        let res = await readEditorFile(workspaceId, path);
        if (fileRequest.current !== request) return;
        // A change can arrive between selecting a tab and its first read.
        if (stamp !== editorBuffers.getTab(workspaceId, path)?.stale) {
          stamp = editorBuffers.getTab(workspaceId, path)?.stale;
          res = await readEditorFile(workspaceId, path);
          if (fileRequest.current !== request) return;
        }
        const latest = editorBuffers.getTab(workspaceId, path);
        if (res.path !== path || !latest || latest.stale !== stamp || latest.buffer !== null) throw new Error("파일 버전이 바뀌었습니다.");
        savedFile.current = res;
        editorBuffers.loaded(workspaceId, res);
        syncOpenTabs();
        setFile(res);
        setDirty(false);
      } catch (err) {
        if (fileRequest.current !== request) return;
        setReadProblem(err instanceof ApiError ? err.message : "파일을 다시 확인하세요.");
        toast("파일을 열 수 없습니다", "error", err instanceof ApiError ? err.message : undefined);
        setFile(null);
      } finally {
        if (fileRequest.current === request) setLoadingFile(false);
      }
    },
    [workspaceId, dirty, saving, selectedPath, file, saveCurrentViewState, syncOpenTabs],
  );

  const activateAfterDelete = useEffectEvent((path: string) => { void openFile(path); });

  // A remount or a resync may invalidate a dirty tab even when the
  // underlying file did not change. Keep its exact original baseline.
  useEffect(() => {
    const tab = editorBuffers.getTab(workspaceId, selectedPath);
    if (!tab?.stale || tab.buffer === null || !tab.saved?.etag) return;
    let live = true;
    void readEditorFile(workspaceId, selectedPath).then((next) => {
      if (!live || next.path !== tab.path || next.etag !== tab.saved?.etag || next.content !== tab.saved?.content) return;
      editorBuffers.verified(workspaceId, selectedPath, tab.stale);
      syncOpenTabs();
    }).catch(() => { /* Keep the comparison action available for a retry. */ });
    return () => { live = false; };
  }, [workspaceId, selectedPath, syncOpenTabs]);

  const closeTab = useCallback(
    (path: string, force = false) => {
      const tab = editorBuffers.getTab(workspaceId, path);
      if (!force && tab?.buffer !== null && tab?.buffer !== undefined) {
        setPendingCloseTab({ path });
        return;
      }
      if (path === selectedPath) saveCurrentViewState();
      const nextPath = editorBuffers.closeTab(workspaceId, path);
      syncOpenTabs();
      if (path !== selectedPath) return;
      fileRequest.current++;
      if (!nextPath) {
        savedFile.current = null;
        setFile(null);
        setSelectedPath("");
        setTargetLine(undefined);
        setDirty(false);
        setLoadingFile(false);
        return;
      }
      const nextTab = editorBuffers.getTab(workspaceId, nextPath);
      if (nextTab?.saved && (!nextTab.stale || nextTab.buffer !== null)) {
        savedFile.current = nextTab.saved;
        setFile(nextTab.saved);
        setSelectedPath(nextPath);
        setTargetLine(undefined);
        setDirty(nextTab.buffer !== null);
        setLoadingFile(false);
      } else {
        void openFile(nextPath, undefined, true);
      }
    },
    [workspaceId, selectedPath, saveCurrentViewState, syncOpenTabs, openFile],
  );

  // A save from an earlier mount may make the buffer clean or move the
  // baseline past a manual undo. Follow changes in either direction.
  useEffect(() => editorBuffers.subscribe(() => {
    syncOpenTabs();
    const active = savedFile.current?.path;
    const kept = active ? editorBuffers.getTab(workspaceId, active) : editorBuffers.get(workspaceId);
    if (!kept?.saved || kept.path !== savedFile.current?.path) return;
    savedFile.current = kept.saved;
    setDirty(kept.buffer !== null);
  }), [workspaceId, syncOpenTabs]);

  // Reload a clean restored selection once (a dirty one was restored above).
  const reloadRestored = useEffectEvent(() => {
    if (!restored.dirty && restored.entry?.path) void openFile(restored.entry.path, undefined, true);
  });
  useEffect(() => reloadRestored(), []);

  // Handle jump-to-file requests from chat/cards
  useEffect(() => {
    if (!fileTarget || fileTarget.diff || fileTarget.workspaceId !== workspaceId) return;
    void openFile(fileTarget.path, fileTarget.line);
    clearFileTarget();
  }, [fileTarget, workspaceId, openFile, clearFileTarget]);

  // Run workspace search
  useEffect(() => {
    if (!searchQuery || !workspaceId) {
      setSearchResult(undefined);
      return;
    }
    setSearchResult(undefined);
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      try {
        const res = await api<{ matches?: SearchMatch[]; entries?: SearchMatch[]; truncated?: boolean }>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/search?mode=${searchMode}&q=${encodeURIComponent(searchQuery)}`,
          { signal: controller.signal },
        );
        if (controller.signal.aborted) return;
        setSearchResult({ lookup: searchKey, matches: res.matches ?? res.entries ?? [], truncated: res.truncated });
      } catch (err) {
        if (!controller.signal.aborted) {
          setSearchResult({ lookup: searchKey, matches: [], error: err instanceof ApiError ? err.message : "작업 경로를 확인한 뒤 다시 시도하세요." });
        }
      }
    }, 200);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [searchQuery, searchKey, searchMode, workspaceId]);

  // The line to show once the editor is up; a later jump has its own effect below.
  const mountedLine = useEffectEvent(() => targetLine);
  // Mount CodeMirror once per opened file. Theme changes keep the view.
  useEffect(() => {
    if (!file || file.binary || !cmHostRef.current) return;
    let disposed = false;
    const host = cmHostRef.current;
    host.innerHTML = "";
    setEditorFailure(null);

    const resolveLight = (t: string) =>
      t === "light" || (t === "system" && window.matchMedia?.("(prefers-color-scheme: light)")?.matches);

    async function mount() {
      const ext = file!.path.split(".").pop()?.toLowerCase() ?? "";
      const loadLang = async (): Promise<unknown[]> => {
        try {
          if (["ts", "tsx", "js", "jsx", "mjs", "cjs"].includes(ext)) {
            const { javascript } = await import("@codemirror/lang-javascript");
            return [javascript({ typescript: ext.startsWith("ts"), jsx: ext.endsWith("x") })];
          }
          if (ext === "json") return [(await import("@codemirror/lang-json")).json()];
          if (ext === "go") return [(await import("@codemirror/lang-go")).go()];
          if (ext === "py") return [(await import("@codemirror/lang-python")).python()];
          if (ext === "rs") return [(await import("@codemirror/lang-rust")).rust()];
          if (ext === "css") return [(await import("@codemirror/lang-css")).css()];
          if (ext === "html" || ext === "htm" || ext === "xml") return [(await import("@codemirror/lang-html")).html()];
          if (ext === "md" || ext === "markdown") return [(await import("@codemirror/lang-markdown")).markdown()];
          if (ext === "yml" || ext === "yaml") return [(await import("@codemirror/lang-yaml")).yaml()];
          const { loadExtraEditorLanguage } = await import("./editor-languages");
          return loadExtraEditorLanguage(file!.path);
        } catch { /* fallback to plain text */ }
        return [];
      };

      const [
        { Compartment, EditorState, StateEffect, StateField },
        { Decoration, EditorView, lineNumbers, highlightActiveLine },
        { syntaxHighlighting },
        { classHighlighter },
        langExt,
      ] = await Promise.all([
        import("@codemirror/state"),
        import("@codemirror/view"),
        import("@codemirror/language"),
        import("@lezer/highlight"),
        loadLang(),
      ]);

      if (disposed) return;

      const setSearchDeco = StateEffect.define<{ matches: EditorSearchMatch[]; activeIdx: number }>();
      const matchMark = Decoration.mark({ class: "cm-ez-find-match" });
      const activeMatchMark = Decoration.mark({ class: "cm-ez-find-active" });
      const searchHighlightField = StateField.define({
        create: () => Decoration.none,
        update(decos, tr) {
          for (const e of tr.effects) {
            if (e.is(setSearchDeco)) {
              const { matches: found, activeIdx } = e.value;
              const ranges = found
                .filter((m) => m.from >= 0 && m.to <= tr.state.doc.length && m.to > m.from)
                .map((m, idx) => (idx === activeIdx ? activeMatchMark : matchMark).range(m.from, m.to));
              return Decoration.set(ranges, true);
            }
          }
          return tr.docChanged ? decos.map(tr.changes) : decos;
        },
        provide: (f) => EditorView.decorations.from(f),
      });

      const makeThemeExts = (isLight: boolean) => [
        EditorView.theme(
          {
            "&": {
              height: "100%",
              fontSize: "12.5px",
              fontFamily: "var(--font-mono)",
              backgroundColor: "var(--color-code-bg)",
              color: "var(--color-text)",
            },
            ".cm-gutters": {
              backgroundColor: "var(--color-panel)",
              color: "var(--color-faint)",
              borderRight: "1px solid var(--color-border)",
            },
            ".cm-activeLine": {
              backgroundColor: isLight ? "rgba(44, 91, 208, 0.06)" : "rgba(122, 162, 247, 0.08)",
            },
            ".cm-ez-find-match": {
              backgroundColor: isLight ? "rgba(234, 179, 8, 0.3)" : "rgba(250, 204, 21, 0.25)",
              borderRadius: "2px",
            },
            ".cm-ez-find-active": {
              backgroundColor: isLight ? "rgba(234, 179, 8, 0.65)" : "rgba(250, 204, 21, 0.55)",
              outline: "1px solid var(--color-accent)",
              borderRadius: "2px",
            },
            ".cm-scroller": { overflow: "auto", lineHeight: "1.55" },
          },
          { dark: !isLight },
        ),
        syntaxHighlighting(classHighlighter, { fallback: true }),
      ];

      const themeComp = new Compartment();
      const initialLight = resolveLight(themeRef.current);

      const canEdit = !fileEditBlock(file!);
      // The unsaved buffer belongs to exactly this baseline object.
      const keptTab = editorBuffers.getTab(workspaceId, file!.path);
      const kept = keptTab ?? editorBuffers.get(workspaceId);
      // Over the read limit the Daemon sends no text at all.
      const doc = kept && kept.saved === file && kept.buffer !== null ? kept.buffer : (file!.content ?? "");
      const path = file!.path;
      const state = EditorState.create({
        doc,
        extensions: [
          lineNumbers(),
          highlightActiveLine(),
          EditorView.lineWrapping,
          EditorView.contentAttributes.of({ "aria-label": `${path} 파일 내용` }),
          themeComp.of(makeThemeExts(initialLight) as never),
          searchHighlightField,
          ...(langExt as never[]),
          EditorState.readOnly.of(!canEdit),
          EditorView.editable.of(canEdit),
          EditorView.updateListener.of((u) => {
            if (u.docChanged && !suppressDirtyRef.current) {
              // Written through on every edit so nothing is lost on unmount.
              editorBuffers.edit(workspaceId, path, u.state.doc.toString());
              const tabNow = editorBuffers.getTab(workspaceId, path);
              setDirty((tabNow ? tabNow.buffer : editorBuffers.get(workspaceId)?.buffer) != null);
              syncOpenTabs();
            }
          }),
        ],
      });

      const view = new EditorView({ state, parent: host });
      cmApiRef.current = {
        view: view as unknown as NonNullable<typeof cmApiRef.current>["view"],
        reconfigureTheme: (nextLight: boolean) => {
          view.dispatch({
            effects: themeComp.reconfigure(makeThemeExts(nextLight) as never),
          });
        },
        scrollToLine: (lineNo: number) => {
          if (lineNo <= 0 || lineNo > view.state.doc.lines) return;
          const lineInfo = view.state.doc.line(lineNo);
          view.dispatch({
            selection: { anchor: lineInfo.from },
            effects: EditorView.scrollIntoView(lineInfo.from, { y: "center" }),
          });
        },
        applySearchHighlights: (found: EditorSearchMatch[], activeIdx: number) => {
          view.dispatch({ effects: setSearchDeco.of({ matches: found, activeIdx }) });
        },
        scrollToRange: (from: number, to: number) => {
          if (from < 0 || to > view.state.doc.length) return;
          view.dispatch({
            selection: { anchor: from, head: to },
            effects: EditorView.scrollIntoView(from, { y: "center" }),
          });
        },
      };

      // Scroll and highlight target line when jumping from search, or restore saved tab view state.
      const line = mountedLine();
      if (line && line > 0 && line <= view.state.doc.lines) {
        cmApiRef.current.scrollToLine(line);
      } else if (keptTab) {
        if (typeof keptTab.cursor === "number" && keptTab.cursor >= 0 && keptTab.cursor <= view.state.doc.length) {
          view.dispatch({ selection: { anchor: keptTab.cursor } });
        }
        if (typeof keptTab.scrollTop === "number" && keptTab.scrollTop > 0) {
          view.scrollDOM.scrollTop = keptTab.scrollTop;
        }
      }
    }

    mount().catch((err: unknown) => {
      if (!disposed) setEditorFailure(err ?? new Error("editor failed"));
    });
    return () => {
      disposed = true;
      if (cmApiRef.current) {
        editorBuffers.saveViewState(
          workspaceId,
          file.path,
          cmApiRef.current.view.scrollDOM.scrollTop,
          cmApiRef.current.view.state.selection.main.from,
        );
      }
      cmApiRef.current?.view.destroy();
      cmApiRef.current = null;
    };
  }, [file, workspaceId, editorAttempt, syncOpenTabs]);

  // In-file search recomputation & CodeMirror match decoration sync
  useEffect(() => {
    const cm = cmApiRef.current;
    if (!findOpen || !findQuery || !cm) {
      setFindMatches([]);
      setFindIndex(0);
      cm?.applySearchHighlights([], -1);
      return;
    }
    const found = findEditorMatches(cm.view.state.doc.toString(), findQuery, findCaseSensitive);
    setFindMatches(found);
    setFindIndex(0);
    cm.applySearchHighlights(found, found.length > 0 ? 0 : -1);
    if (found.length > 0) {
      cm.scrollToRange(found[0].from, found[0].to);
    }
  }, [findOpen, findQuery, findCaseSensitive, file]);

  const stepFindMatch = useCallback(
    (delta: number) => {
      const cm = cmApiRef.current;
      if (!cm || findMatches.length === 0) return;
      const next = (findIndex + delta + findMatches.length) % findMatches.length;
      setFindIndex(next);
      cm.applySearchHighlights(findMatches, next);
      cm.scrollToRange(findMatches[next].from, findMatches[next].to);
    },
    [findIndex, findMatches],
  );

  // Reconfigure theme without recreating CodeMirror!
  useEffect(() => {
    const isLight =
      theme === "light" ||
      (theme === "system" && window.matchMedia?.("(prefers-color-scheme: light)")?.matches);
    cmApiRef.current?.reconfigureTheme(isLight);
  }, [theme]);

  // Scroll to target line without recreating CodeMirror!
  useEffect(() => {
    if (!targetLine || targetLine <= 0) return;
    cmApiRef.current?.scrollToLine?.(targetLine);
  }, [targetLine]);

  // If a late save leaves the file dirty, the dirty list did not change
  // and the subscription did not run. Both save and undo need its new ETag.
  const currentBaseline = useCallback(() => {
    const kept = editorBuffers.get(workspaceId);
    if (kept?.saved && savedFile.current && kept.saved.path === savedFile.current.path) savedFile.current = kept.saved;
    return savedFile.current;
  }, [workspaceId]);

  const saveEditedFile = useCallback(async () => {
    const editor = cmApiRef.current;
    const baseline = currentBaseline();
    if (!editor || !baseline || saving || moving.current || mutating) return;
    // Never a save without the ETag the file was opened with: it would
    // replace whatever is on disk now.
    const blocked = fileEditBlock(baseline);
    if (blocked || !baseline.etag) {
      toast("파일을 저장하지 않았습니다", "error", blocked);
      return;
    }
    const request = fileRequest.current;
    const currentText = editor.view.state.doc.toString();
    const bytes = new TextEncoder().encode(currentText).length;
    if (bytes > 1_048_576) {
      toast("1 MiB를 초과해 저장하지 않았습니다", "error", `UTF-8 기준 ${(bytes - 1_048_576).toLocaleString()}바이트를 줄이세요. 편집 내용은 남아 있습니다.`);
      return;
    }
    setSaving(true);
    try {
      const res = await api<{ etag?: string; mtime?: number; size: number }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/file`,
        {
          method: "PUT",
          body: { path: baseline.path, content: currentText, etag: baseline.etag },
        },
      );
      const stored = { ...baseline, ...res, content: currentText };
      // The panel may be gone (or on another file): still move the kept
      // buffer onto the new baseline so a later save is not a false conflict.
      if (request !== fileRequest.current) {
        const kept = editorBuffers.getTab(workspaceId, baseline.path) ?? editorBuffers.get(workspaceId);
        if (kept?.saved === baseline) {
          editorBuffers.saved(workspaceId, stored, kept.buffer ?? baseline.content);
          syncOpenTabs();
        }
        return;
      }
      savedFile.current = stored;
      editorBuffers.saved(workspaceId, stored, editor.view.state.doc.toString());
      syncOpenTabs();
      setDirty(editor.view.state.doc.toString() !== currentText);
      toast(`${baseline.path} 저장 완료`, "success");
    } catch (err) {
      // A 409 (the file changed, was removed or has no matching ETag) keeps
      // the buffer unsaved; the Daemon's reason says what happened.
      if (err instanceof ApiError && err.status === 409) {
        editorBuffers.invalidate(workspaceId, [baseline.path]);
        syncOpenTabs();
      }
      toast("파일 저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      if (request === fileRequest.current) setSaving(false);
    }
  }, [mutating, saving, workspaceId, currentBaseline, syncOpenTabs]);

  // Cmd/Ctrl+S saves active edited file (only while FilesPanel is visible)
  useEffect(() => {
    if (!panelVisible || !file || fileEditBlock(file)) return;
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
        e.preventDefault();
        if (dirty) void saveEditedFile();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [panelVisible, file, dirty, saveEditedFile]);

  function parentDirOf(p: string): string {
    const idx = p.lastIndexOf("/");
    return idx >= 0 ? p.slice(0, idx) : "";
  }

  // The filesystem change may finish after another selection, a remount,
  // or edits to the same file. Only follow it in the original editor state.
  function trackSelection() {
    const request = fileRequest.current;
    const buffer = editorBuffers.get(workspaceId)?.buffer;
    return () => request === fileRequest.current && editorBuffers.get(workspaceId)?.buffer === buffer;
  }

  async function submitCreate(e: React.FormEvent) {
    e.preventDefault();
    if (!createMode || !createPath.trim()) return;
    const target = createPath.trim().replace(/^\/+/, "");
    const stillSelected = trackSelection();
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/file`, {
        method: "POST",
        body: { path: target, kind: createMode, content: "" },
      });
      toast(`${createMode === "directory" ? "폴더" : "파일"} 생성: ${target}`, "success");
      setCreateMode(null);
      setCreatePath("");
      await loadDir(parentDirOf(target));
      if (parentDirOf(target) !== "") await loadDir("");
      if (createMode === "file" && stillSelected()) {
        await openFile(target);
      }
    } catch (err) {
      toast("생성 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function submitRename(e: React.FormEvent) {
    e.preventDefault();
    if (!renameTarget || !renameTo.trim()) return;
    const to = renameTo.trim().replace(/^\/+/, "");
    const from = renameTarget.path;
    if (moving.current || mutating || saving || !to || to === from) return;
    if (editorBuffers.tabs(workspaceId).some((t) => inEditorTree(t.path, to) && !inEditorTree(t.path, from))) {
      toast("대상 경로의 편집 탭을 먼저 닫으세요.", "error");
      return;
    }
    saveCurrentViewState();
    moving.current = { from, to };
    setMutating(true);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/rename`, {
        method: "POST", body: { from, to },
      });
      const active = editorBuffers.get(workspaceId)?.path;
      editorBuffers.renamed(workspaceId, from, to);
      syncOpenTabs();
      moving.current = null;
      if (active && inEditorTree(active, from)) {
        const next = to + active.slice(from.length);
        void openFile(next);
      }
      toast(`이름 변경: ${to}`, "success");
      setRenameTarget(null);
      setRenameTo("");
      await loadDir(parentDirOf(from));
      if (parentDirOf(to) !== parentDirOf(from)) await loadDir(parentDirOf(to));
    } catch (err) {
      toast("이름 변경 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      moving.current = null;
      setMutating(false);
    }
  }

  async function confirmDelete() {
    if (!deleteTarget || mutating || saving) return;
    const path = deleteTarget.path;
    const confirmed = new Map(editorBuffers.tabs(workspaceId).map((t) => [t.path, t.buffer]));
    setMutating(true);
    try {
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/file?path=${encodeURIComponent(path)}`, {
        method: "DELETE",
      });
      const active = editorBuffers.get(workspaceId)?.path;
      editorBuffers.removed(workspaceId, path, confirmed);
      const after = editorBuffers.get(workspaceId);
      syncOpenTabs();
      if (active && active !== after?.path) {
        void openFile(after?.path ?? "", undefined, !after?.path);
      }
      if (after?.tabs.some((t) => inEditorTree(t.path, path))) {
        toast("삭제 중에 바뀐 편집 내용은 탭에 남겼습니다.", "info");
      } else toast(`삭제 완료: ${path}`, "info");
      await loadDir(parentDirOf(path));
    } catch (err) {
      toast("삭제 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setMutating(false);
    }
  }

  async function compareDisk() {
    const base = currentBaseline();
    if (!base) return;
    const tab = editorBuffers.getTab(workspaceId, base.path);
    const request = fileRequest.current;
    try {
      const disk = await readEditorFile(workspaceId, base.path);
      const latest = editorBuffers.getTab(workspaceId, base.path);
      if (request !== fileRequest.current || disk.path !== base.path || latest?.saved !== base || latest.stale !== tab?.stale) return;
      if (fileEditBlock(disk)) {
        toast("디스크의 전체 내용을 비교할 수 없습니다.", "error", fileEditBlock(disk));
      } else if (base.etag === disk.etag && base.content === disk.content) {
        editorBuffers.verified(workspaceId, base.path, tab?.stale);
        syncOpenTabs();
        toast("디스크 파일은 바뀌지 않았습니다.", "info");
      } else if (latest.buffer != null) {
        compare({ path: base.path, disk: disk.content, buffer: latest.buffer });
      }
    } catch (err) {
      if (request === fileRequest.current) toast("디스크 파일을 확인하지 못했습니다. 편집 내용은 남아 있습니다.", "error",
        err instanceof ApiError ? err.message : undefined);
    }
  }

  const toggleDir = (entry: TreeEntry) => {
    const next = !expanded[entry.path];
    setExpanded((p) => ({ ...p, [entry.path]: next }));
    if (next && (!entriesByDir[entry.path] || dirState[entry.path]?.error)) void loadDir(entry.path);
  };

  const launchExternalEditor = useCallback(
    (relPath: string, line?: number) => {
      if (!workspaceDirectory) {
        toast("작업 경로를 확인할 수 없습니다", "error");
        return;
      }
      const abs = absolutePath(workspaceDirectory, relPath);
      const url = openInExternalEditor(externalEditor, externalEditorTemplate, abs, line);
      if (!url) {
        toast("외부 에디터로 열지 못했습니다", "error", "직접 입력한 URI 템플릿을 확인하세요.", {
          label: "설정 열기",
          run: () => useUI.getState().openSettings("display"),
        });
      }
    },
    [workspaceDirectory, externalEditor, externalEditorTemplate],
  );

  const fileMenu = (entry: TreeEntry) => () => {
    const state: FileMenuState = {
      path: entry.path,
      kind: entry.kind,
      open: Boolean(expanded[entry.path]),
      workspaceDirectory,
      changed: changedPaths.has(entry.path),
      canQuote: Boolean(quoteSessionKey),
      externalEditorLabel: externalEditorLabel(externalEditor),
    };
    return buildFileMenu(state, {
      open: () => void openFile(entry.path),
      toggleFolder: () => toggleDir(entry),
      quote: () => {
        if (!quoteSessionKey) return;
        insertQuote(quoteSessionKey, quoteText(entry.path, entry.kind));
        toast(`@${entry.path} 인용을 삽입했습니다`, "info");
      },
      copyRelative: () => void copyText(entry.path, "상대 경로를"),
      copyAbsolute: () => void copyText(absolutePath(workspaceDirectory, entry.path), "절대 경로를"),
      // A new terminal that starts in the folder; nothing is typed into any shell.
      openTerminal: () => openTerminalIn(workspaceId, terminalFolder(entry.path, entry.kind)),
      openExternal: () => launchExternalEditor(entry.path),
      showDiff: () => jumpToFile(workspaceId, entry.path, { diff: true }),
      newFile: afterMenu(() => {
        setCreateMode("file");
        setCreatePath(`${entry.path}/`);
      }),
      newFolder: afterMenu(() => {
        setCreateMode("directory");
        setCreatePath(`${entry.path}/`);
      }),
      rename: afterMenu(() => {
        setRenameTarget(entry);
        setRenameTo(entry.path);
      }),
      remove: () => setDeleteTarget(entry),
    });
  };

  // Flatten visible directory tree into a single array for @tanstack/react-virtual (with Load More pagination rows!)
  const flatTree = useMemo(() => {
    type FlatRow =
      | { kind: "entry"; entry: TreeEntry; depth: number; isOpen: boolean }
      | { kind: "more"; dirPath: string; cursor: string; depth: number };
    const rows: FlatRow[] = [];
    const walk = (dirPath: string, depth: number) => {
      // A failed refresh must not leave stale destructive tree actions.
      if (dirState[dirPath]?.error) return;
      const items = entriesByDir[dirPath] ?? [];
      for (const entry of items) {
        const isOpen = entry.kind === "directory" && Boolean(expanded[entry.path]);
        rows.push({ kind: "entry", entry, depth, isOpen });
        if (isOpen) walk(entry.path, depth + 1);
      }
      const nextCursor = cursorByDir[dirPath];
      if (nextCursor) {
        rows.push({ kind: "more", dirPath, cursor: nextCursor, depth });
      }
    };
    walk("", 0);
    return rows;
  }, [entriesByDir, expanded, cursorByDir, dirState]);

  const isSearching = Boolean(query.trim());
  const searchVirtualizer = useVirtualizer({
    count: isSearching ? matches.length : 0,
    getScrollElement: () => treeScrollRef.current,
    estimateSize: () => 44,
    overscan: 10,
  });
  const treeVirtualizer = useVirtualizer({
    count: isSearching ? 0 : flatTree.length,
    getScrollElement: () => treeScrollRef.current,
    estimateSize: () => 32,
    overscan: 10,
  });

  const showMobileViewer = mobile && Boolean(selectedPath);
  // Shown above the editor; a binary file has its own message in the viewer.
  const readOnlyReason = file && !file.binary ? fileEditBlock(file) : undefined;

  return (
    <div className="flex flex-col h-full min-h-0">
      {/* Search Bar + Create Actions */}
      {!showMobileViewer && (
        <div className="p-2 border-b border-border space-y-1.5 shrink-0">
          <div className="flex items-center gap-1.5">
            <div className="relative flex-1">
              <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint pointer-events-none" />
              <input
                aria-label={searchMode === "name" ? "파일명 검색" : "파일 내용 검색"}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={searchMode === "name" ? "파일명 검색…" : "파일 내용 검색…"}
                className="w-full h-7.5 pl-7 pr-6 rounded-md bg-bg border border-border text-[12px] text-text placeholder:text-faint focus:border-accent outline-none"
              />
              {query && (
                <button
                  type="button"
                  aria-label="검색어 지우기"
                  onClick={() => setQuery("")}
                  className="absolute right-1.5 top-1/2 -translate-y-1/2 text-faint hover:text-text cursor-pointer"
                >
                  <X size={12} />
                </button>
              )}
            </div>
            <div className="inline-flex rounded-md border border-border bg-bg p-0.5 text-[12px] shrink-0">
              <button
                type="button"
                onClick={() => setSearchMode("name")}
                className={cn("px-2 py-0.5 rounded cursor-pointer", searchMode === "name" ? "bg-panel2 text-text font-medium" : "text-dim")}
              >
                파일
              </button>
              <button
                type="button"
                onClick={() => setSearchMode("text")}
                className={cn("px-2 py-0.5 rounded cursor-pointer", searchMode === "text" ? "bg-panel2 text-text font-medium" : "text-dim")}
              >
                내용
              </button>
            </div>
            <button
              type="button"
              title="새 파일 만들기"
              aria-label="새 파일"
              onClick={() => { setCreateMode("file"); setCreatePath(""); }}
              className="h-7.5 w-7.5 inline-flex items-center justify-center rounded-md border border-border bg-bg text-dim hover:text-text hover:bg-panel2 cursor-pointer shrink-0"
            >
              <FilePlus2 size={13} />
            </button>
            <button
              type="button"
              title="새 폴더 만들기"
              aria-label="새 폴더"
              onClick={() => { setCreateMode("directory"); setCreatePath(""); }}
              className="h-7.5 w-7.5 inline-flex items-center justify-center rounded-md border border-border bg-bg text-dim hover:text-text hover:bg-panel2 cursor-pointer shrink-0"
            >
              <FolderPlus size={13} />
            </button>
          </div>

          {createMode && (
            <form onSubmit={submitCreate} className="flex items-center gap-1.5">
              <Input
                key={createMode}
                aria-label={createMode === "directory" ? "새 폴더 경로" : "새 파일 경로"}
                value={createPath}
                onChange={(e) => setCreatePath(e.target.value)}
                placeholder={createMode === "directory" ? "새 폴더 경로 (예: src/utils)" : "새 파일 경로 (예: src/new.ts)"}
                className="h-7 text-[12px] font-mono flex-1"
                autoFocus
              />
              <Button type="submit" size="xs" variant="primary" disabled={!createPath.trim()}>생성</Button>
              <Button type="button" size="xs" variant="ghost" onClick={() => setCreateMode(null)}>취소</Button>
            </form>
          )}

          {renameTarget && (
            <form onSubmit={submitRename} className="flex items-center gap-1.5">
              <Input
                key={renameTarget.path}
                aria-label="새 경로"
                value={renameTo}
                onChange={(e) => setRenameTo(e.target.value)}
                placeholder="새 경로 입력…"
                className="h-7 text-[12px] font-mono flex-1"
                autoFocus
              />
              <Button type="submit" size="xs" variant="primary" disabled={mutating || saving || !renameTo.trim()}>변경</Button>
              <Button type="button" size="xs" variant="ghost" onClick={() => setRenameTarget(null)}>취소</Button>
            </form>
          )}
        </div>
      )}

      {/* Body: Desktop split (tree + code), Mobile master-detail */}
      <div className="flex-1 min-h-0 flex flex-col">
        {!showMobileViewer && isSearching && currentSearch?.truncated && (
          <p role="status" className="px-3 py-2 text-[12px] text-dim border-b border-border">
            검색 결과 일부만 표시합니다 ({matches.length}건). 검색 범위를 좁혀 보세요.
          </p>
        )}
        {!showMobileViewer && !isSearching && (
          <div className="max-h-36 overflow-auto shrink-0">
            {Object.entries(dirState).map(([path, state]) => state.error && (!path || expanded[path]) ? (
              <div key={path} role="alert" className="p-2 text-[12px] text-danger break-all space-y-1">
                <div>{path || "파일 목록"}을 불러오지 못했습니다. {state.error}</div>
                {state.checked && <div className="text-dim">마지막 확인 {new Date(state.checked).toLocaleTimeString()} · {entriesByDir[path]?.length ?? 0}개</div>}
                <Button size="xs" disabled={state.loading} onClick={() => void loadDir(path)}>다시 시도</Button>
              </div>
            ) : null)}
            {!dirState[""]?.error && !dirState[""]?.loading && entriesByDir[""]?.length === 0 &&
              <p className="p-2 text-[12px] text-dim">표시할 파일이 없습니다.</p>}
          </div>
        )}
        {!showMobileViewer && (
          <div
            ref={treeScrollRef}
            className={cn("overflow-y-auto p-1.5", selectedPath && !mobile ? "h-[38%] border-b border-border" : "flex-1")}
          >
            {isSearching ? (
              searching ? (
                <div className="p-3 text-[12px] text-faint">검색 중…</div>
              ) : currentSearch?.error ? (
                <div role="alert" className="p-3 text-[12px] text-danger">검색 실패 · {currentSearch.error}</div>
              ) : matches.length === 0 && currentSearch?.truncated ? null : matches.length === 0 ? (
                <div className="p-3 text-[12px] text-faint">검색 결과가 없습니다.</div>
              ) : (
                <div style={{ height: `${searchVirtualizer.getTotalSize()}px`, position: "relative", width: "100%" }}>
                  {searchVirtualizer.getVirtualItems().map((vRow) => {
                    const m = matches[vRow.index];
                    if (!m) return null;
                    return (
                      <div
                        key={`${m.path}:${m.line ?? vRow.index}`}
                        data-index={vRow.index}
                        ref={searchVirtualizer.measureElement}
                        style={{ position: "absolute", top: 0, left: 0, width: "100%", transform: `translateY(${vRow.start}px)` }}
                      >
                        <ContextMenuArea items={fileMenu({ path: m.path, name: m.path.split("/").pop() ?? m.path, kind: "file" })} header={m.path}>
                        <div className="flex items-center rounded hover:bg-panel2 data-[state=open]:bg-panel2">
                        <button
                          type="button"
                          onClick={() => void openFile(m.path, m.line)}
                          className="flex-1 min-w-0 text-left px-2 py-1.5 cursor-pointer space-y-0.5"
                        >
                          <div className="flex items-center gap-1.5 text-[12px] font-mono text-text truncate">
                            <span className="truncate">{m.path}</span>
                            {m.line && <span className="text-accent shrink-0">:{m.line}</span>}
                          </div>
                          {m.text && <div className="text-[12px] font-mono text-dim truncate">{m.text}</div>}
                        </button>
                        {/* Touch has no right-click: the same menu behind a visible button. */}
                        <span className="pointer-fine:hidden shrink-0 pr-1">
                          <ActionMenu
                            items={fileMenu({ path: m.path, name: m.path.split("/").pop() ?? m.path, kind: "file" })}
                            header={m.path}
                            trigger={
                              <button type="button" aria-label={`${m.path} 메뉴`} className="h-8 w-8 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer">
                                <MoreHorizontal size={13} />
                              </button>
                            }
                          />
                        </span>
                        </div>
                        </ContextMenuArea>
                      </div>
                    );
                  })}
                </div>
              )
            ) : (
              <div style={{ height: `${treeVirtualizer.getTotalSize()}px`, position: "relative", width: "100%" }}>
                {treeVirtualizer.getVirtualItems().map((vRow) => {
                  const row = flatTree[vRow.index];
                  if (!row) return null;
                  if (row.kind === "more") {
                    return (
                      <div
                        key={`more:${row.dirPath}`}
                        data-index={vRow.index}
                        ref={treeVirtualizer.measureElement}
                        style={{ position: "absolute", top: 0, left: 0, width: "100%", transform: `translateY(${vRow.start}px)` }}
                      >
                        <button
                          type="button"
                          onClick={() => void loadDir(row.dirPath, row.cursor)}
                          style={{ paddingLeft: `${row.depth * 14 + 22}px` }}
                          className="w-full py-1 text-left text-[12px] text-accent hover:underline cursor-pointer"
                        >
                          더 보기…
                        </button>
                      </div>
                    );
                  }
                  const { entry, depth, isOpen } = row;
                  const isDir = entry.kind === "directory";
                  const isSelected = selectedPath === entry.path;
                  return (
                    <ContextMenuArea key={entry.path} items={fileMenu(entry)} header={entry.path}>
                    <div
                      data-index={vRow.index}
                      data-tree-path={entry.path}
                      ref={treeVirtualizer.measureElement}
                      style={{ position: "absolute", top: 0, left: 0, width: "100%", transform: `translateY(${vRow.start}px)` }}
                      className={cn(
                        "group/item flex items-center rounded transition-colors data-[state=open]:ring-1 data-[state=open]:ring-accent/55 data-[state=open]:bg-panel2",
                        isSelected ? "bg-accent/15 text-text font-medium" : "text-dim hover:text-text hover:bg-panel2",
                      )}
                    >
                      <button
                        type="button"
                        onClick={() => {
                          if (isDir) toggleDir(entry);
                          else void openFile(entry.path);
                        }}
                        style={{ paddingLeft: `${depth * 14 + 8}px` }}
                        className="flex-1 min-w-0 flex items-center gap-1.5 pr-1 py-1.5 text-[12px] text-left cursor-pointer touch-target"
                      >
                        {isDir ? (
                          <>
                            {isOpen ? <ChevronDown size={12} className="text-faint shrink-0" /> : <ChevronRight size={12} className="text-faint shrink-0" />}
                            <Folder size={13} className="text-folder shrink-0" />
                          </>
                        ) : (
                          <>
                            <span className="w-3 shrink-0" />
                            <FileCode2 size={13} className="text-dim shrink-0" />
                          </>
                        )}
                        <span className="truncate font-mono">{entry.name}</span>
                      </button>
                      <div className="flex items-center gap-0.5 pr-1 pointer-fine:opacity-0 pointer-fine:group-hover/item:opacity-100 focus-within:opacity-100 has-[[data-state=open]]:opacity-100 shrink-0">
                        <button
                          type="button"
                          title="이름 변경"
                          aria-label={`${entry.name} 이름 변경`}
                          onClick={() => { setRenameTarget(entry); setRenameTo(entry.path); }}
                          className="h-6 w-6 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer pointer-coarse:hidden"
                        >
                          <Pencil size={11} />
                        </button>
                        <button
                          type="button"
                          title="삭제"
                          aria-label={`${entry.name} 삭제`}
                          onClick={() => setDeleteTarget(entry)}
                          className="h-6 w-6 inline-flex items-center justify-center rounded text-faint hover:text-danger hover:bg-danger/10 cursor-pointer pointer-coarse:hidden"
                        >
                          <Trash2 size={11} />
                        </button>
                        <ActionMenu
                          items={fileMenu(entry)}
                          header={entry.path}
                          trigger={
                            <button
                              type="button"
                              title="더 보기"
                              aria-label={`${entry.name} 메뉴`}
                              className="h-6 w-6 pointer-coarse:h-8 pointer-coarse:w-8 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer data-[state=open]:opacity-100"
                            >
                              <MoreHorizontal size={12} />
                            </button>
                          }
                        />
                      </div>
                    </div>
                    </ContextMenuArea>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {selectedPath && (
          <div
            className="flex-1 min-h-0 flex flex-col"
            onKeyDown={(e) => {
              if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "f" && file && !file.binary) {
                e.preventDefault();
                e.stopPropagation();
                setFindOpen(true);
                window.setTimeout(() => findInputRef.current?.focus(), 0);
              } else if (e.altKey && e.key.toLowerCase() === "w" && selectedPath) {
                e.preventDefault();
                closeTab(selectedPath);
              }
            }}
          >
            {readProblem && (
              <div role="alert" className="p-2 text-[12px] text-danger">
                {readProblem} <Button size="xs" disabled={dirty || saving} onClick={() => void openFile(selectedPath, undefined, true)}>다시 읽기</Button>
              </div>
            )}
            {dirty && !!editorBuffers.getTab(workspaceId, selectedPath)?.stale && (
              <div className="p-2 text-[12px] text-warning space-y-1">
                <p>디스크 파일이 달라졌을 수 있습니다. 편집 내용은 유지됩니다.</p>
                <Button size="xs" onClick={() => void compareDisk()}>디스크 내용 비교</Button>
              </div>
            )}
            {!mobile && (
              <EditorTabs
                tabs={openTabs}
                activePath={selectedPath}
                onSelect={(p) => void openFile(p)}
                onClose={(p) => closeTab(p)}
              />
            )}
            <div className="flex flex-wrap items-center justify-between gap-1.5 px-2.5 py-1.5 bg-panel border-b border-border shrink-0">
              <div className={cn("flex items-center gap-1.5 min-w-0 max-w-full", mobile && "w-full")}>
                {mobile && (
                  <Button size="xs" variant="ghost" onClick={() => void openFile("")}>
                    <ArrowLeft size={13} /> 목록
                  </Button>
                )}
                {mobile && openTabs.length > 1 ? (
                  <select
                    aria-label="최근 파일 전환"
                    value={selectedPath}
                    onChange={(e) => void openFile(e.target.value)}
                    className="h-6 max-w-[190px] bg-transparent font-mono text-[12px] text-text outline-none cursor-pointer truncate"
                  >
                    {openTabs.map((t) => (
                      <option key={t.path} value={t.path}>{t.path}</option>
                    ))}
                  </select>
                ) : (
                  <span className="text-[12px] font-mono text-text truncate" title={selectedPath}>
                    {selectedPath}
                  </span>
                )}
                {dirty && (
                  <span className="shrink-0 rounded px-1.5 py-px text-[12px] font-medium bg-warning/15 text-warning">
                    저장 안 됨
                  </span>
                )}
              </div>
              <div className="flex items-center gap-1 shrink-0 ml-auto max-w-full flex-wrap">
                {file && !file.binary && (
                  <Button
                    size="xs"
                    variant={findOpen ? "secondary" : "ghost"}
                    title={`파일 내 검색 (${shortcutLabel("F")})`}
                    aria-label="파일 내 검색"
                    onClick={() => {
                      const next = !findOpen;
                      setFindOpen(next);
                      if (next) window.setTimeout(() => findInputRef.current?.focus(), 0);
                    }}
                  >
                    <Search size={12} />
                  </Button>
                )}
                {workspaceDirectory && (
                  <Button
                    size="xs"
                    variant="ghost"
                    title={`${externalEditorLabel(externalEditor)}에서 열기`}
                    aria-label={`${externalEditorLabel(externalEditor)}에서 열기`}
                    onClick={() => {
                      const cm = cmApiRef.current;
                      const currentLine = cm
                        ? cm.view.state.doc.lineAt(cm.view.state.selection.main.from).number
                        : targetLine;
                      launchExternalEditor(selectedPath, currentLine);
                    }}
                  >
                    <ExternalLink size={12} />
                  </Button>
                )}
                {quoteSessionKey && (
                  <Button
                    size="xs"
                    variant="ghost"
                    title="선택한 코드 범위 또는 파일 참조를 채팅에 삽입"
                    onClick={() => {
                      const cm = cmApiRef.current;
                      if (cm) {
                        const sel = cm.view.state.selection.main;
                        if (sel.to > sel.from) {
                          const startLine = cm.view.state.doc.lineAt(sel.from).number;
                          const endLine = cm.view.state.doc.lineAt(sel.to).number;
                          const range = startLine === endLine ? `L${startLine}` : `L${startLine}-L${endLine}`;
                          insertQuote(quoteSessionKey, `@${selectedPath}:${range} `);
                          toast(`@${selectedPath}:${range} 인용을 삽입했습니다`, "info");
                          return;
                        }
                      }
                      insertQuote(quoteSessionKey, targetLine ? `@${selectedPath}:L${targetLine} ` : `@${selectedPath} `);
                    }}
                  >
                    <MessageSquareQuote size={12} />
                  </Button>
                )}
                <Button
                  size="xs"
                  variant="ghost"
                  title="경로 복사"
                  onClick={() => {
                    navigator.clipboard?.writeText(selectedPath).then(() => toast("경로를 복사했습니다", "info")).catch(() => {});
                  }}
                >
                  <Copy size={12} />
                </Button>
                {file && !file.binary && dirty && (
                  <>
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => {
                        const baseline = currentBaseline();
                        if (!baseline) return;
                        setDirty(false);
                        editorBuffers.edit(workspaceId, baseline.path, baseline.content);
                        if (cmApiRef.current) {
                          suppressDirtyRef.current = true;
                          try {
                            const curLen = cmApiRef.current.view.state.doc.toString().length;
                            cmApiRef.current.view.dispatch({ changes: { from: 0, to: curLen, insert: baseline.content } });
                          } finally {
                            suppressDirtyRef.current = false;
                          }
                        }
                      }}
                    >
                      되돌리기
                    </Button>
                    {!readOnlyReason && (
                      <Button size="xs" variant="primary" disabled={saving || mutating} onClick={() => void saveEditedFile()}>
                        <Save size={12} /> {saving ? "저장…" : "저장*"}
                      </Button>
                    )}
                  </>
                )}
              </div>
            </div>
            {findOpen && file && !file.binary && (
              <div className="px-2.5 py-1.5 bg-panel2/80 border-b border-border flex items-center gap-1.5 shrink-0">
                <input
                  ref={findInputRef}
                  aria-label="파일 내 검색어"
                  value={findQuery}
                  onChange={(e) => {
                    setFindQuery(e.target.value);
                    setFindIndex(0);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      stepFindMatch(e.shiftKey ? -1 : 1);
                    } else if (e.key === "Escape") {
                      e.preventDefault();
                      setFindOpen(false);
                    }
                  }}
                  placeholder="현재 파일에서 찾기…"
                  className="flex-1 min-w-0 h-6.5 px-2 rounded bg-bg border border-border text-[12px] font-mono text-text outline-none focus:border-accent"
                />
                <button
                  type="button"
                  title="대소문자 구분"
                  aria-label="대소문자 구분"
                  aria-pressed={findCaseSensitive}
                  onClick={() => setFindCaseSensitive((v) => !v)}
                  className={cn(
                    "px-1.5 h-6 rounded border text-[12px] font-mono cursor-pointer",
                    findCaseSensitive ? "bg-accent/15 text-accent border-accent/45" : "bg-bg text-dim border-border hover:text-text",
                  )}
                >
                  Aa
                </button>
                <span className="text-[12px] font-mono text-dim tabular-nums min-w-[44px] text-center">
                  {findQuery ? (findMatches.length > 0 ? `${findIndex + 1}/${findMatches.length}` : "0/0") : ""}
                </span>
                <Button size="xs" variant="ghost" aria-label="이전 찾기" disabled={findMatches.length === 0} onClick={() => stepFindMatch(-1)}>
                  <ChevronUp size={12} />
                </Button>
                <Button size="xs" variant="ghost" aria-label="다음 찾기" disabled={findMatches.length === 0} onClick={() => stepFindMatch(1)}>
                  <ChevronDown size={12} />
                </Button>
                <Button size="xs" variant="ghost" aria-label="파일 내 검색 닫기" onClick={() => setFindOpen(false)}>
                  <X size={12} />
                </Button>
              </div>
            )}
            {readOnlyReason && !loadingFile && (
              <div role="note" className="px-2.5 py-1 text-[12px] leading-snug text-warning bg-warning/10 border-b border-border shrink-0">
                {readOnlyReason}
              </div>
            )}
            <div className="flex-1 min-h-0 relative overflow-hidden">
              {loadingFile ? (
                <div className="p-4 text-[12px] text-faint">파일 불러오는 중…</div>
              ) : file?.binary ? (
                <div className="p-4 text-[12px] text-dim">바이너리 파일은 미리보기를 지원하지 않습니다.</div>
              ) : (
                <>
                  <div ref={cmHostRef} className={editorFailure ? "hidden" : "h-full w-full"} />
                  {editorFailure ? <EditorFailure failure={editorFailure} onRetry={() => { setEditorFailure(null); setEditorAttempt((n) => n + 1); }} /> : null}
                </>
              )}
            </div>
          </div>
        )}
      </div>

      <Modal open={Boolean(comparison)} onOpenChange={(open) => { if (!open) compare(null); }} title={`파일 비교 · ${comparison?.path ?? ""}`} className="max-w-4xl">
        <p className="mb-2 text-[12px] text-dim">비교한 시점의 내용입니다. 창을 닫아도 편집본은 그대로 남습니다.</p>
        {comparison && <div className="grid sm:grid-cols-2 gap-2">
          {[["내 편집본", comparison.buffer], ["디스크 파일", comparison.disk]].map(([title, value]) =>
            <div className="space-y-1 min-w-0" key={title}><strong className="text-[13px]">{title}</strong>
              <pre className="overflow-auto max-h-[32dvh] sm:max-h-[58dvh] p-2 border border-border bg-code-bg rounded text-[12px]">{value}</pre>
            </div>)}
        </div>}
      </Modal>
      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(o) => { if (!o) setDeleteTarget(null); }}
        title="파일 / 폴더 삭제"
        description={`"${deleteTarget?.path ?? ""}" 항목을 워크스페이스에서 영구 삭제합니다.${
          deleteEdits.length > 0
            ? `\n\n편집 중인 저장하지 않은 변경도 사라집니다 (${deleteEdits.length}개).\n${deleteEdits.map((item) => item.path).join("\n")}`
            : ""
        }`}
        confirmLabel="삭제"
        danger
        disabled={saving || mutating}
        onConfirm={confirmDelete}
      />

      <ConfirmDialog
        open={Boolean(pendingCloseTab)}
        onOpenChange={(o) => { if (!o) setPendingCloseTab(null); }}
        title="저장하지 않은 변경 사항"
        description={`${pendingCloseTab?.path ?? selectedPath}의 편집 중인 변경 내용을 저장하지 않고 닫을까요? 저장하지 않은 변경은 사라집니다.`}
        confirmLabel="저장 안 하고 닫기"
        danger
        onConfirm={() => {
          if (!pendingCloseTab) return;
          const target = pendingCloseTab;
          setPendingCloseTab(null);
          if (target.closeAll) {
            void openFile("", undefined, true);
          } else {
            closeTab(target.path, true);
          }
        }}
      />
    </div>
  );
}

function EditorFailure({ failure, onRetry }: { failure: unknown; onRetry: () => void }) {
  const text = importFailureText(failure);
  return (
    <div role="alert" className="p-4 space-y-2 text-[12px]">
      <div className="font-semibold text-danger">{text.title}</div>
      <div className="text-dim">{text.detail}</div>
      <div className="flex gap-2">
        {!text.reload && (
          <button type="button" onClick={onRetry} className="h-7 px-2.5 rounded-md bg-panel2 border border-border hover:bg-panel3 cursor-pointer">
            다시 시도
          </button>
        )}
        <button type="button" onClick={() => window.location.reload()} className="h-7 px-2.5 rounded-md bg-accent text-accent-fg hover:opacity-90 cursor-pointer">
          새로고침
        </button>
      </div>
    </div>
  );
}
