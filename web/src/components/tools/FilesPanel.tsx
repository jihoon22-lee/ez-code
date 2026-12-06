import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  Copy,
  FileCode2,
  Folder,
  MessageSquareQuote,
  Save,
  Search,
  X,
} from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { cn } from "../../lib/utils";
import { toast } from "../../store/toast-store";
import { getFocusedSessionKey, useUI } from "../../store/ui-store";
import { Button } from "../../ui/primitives";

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

interface FileContent {
  path: string;
  content: string;
  size: number;
  truncated?: boolean;
  binary?: boolean;
  etag?: string;
  mtime?: number;
}

export function FilesPanel({ workspaceId, mobile }: { workspaceId: string; mobile?: boolean }) {
  const fileTarget = useUI((s) => s.fileTarget);
  const clearFileTarget = useUI((s) => s.clearFileTarget);
  const focusedKey = useUI(getFocusedSessionKey);
  const insertQuote = useUI((s) => s.insertQuote);
  const theme = useUI((s) => s.theme);

  const [entriesByDir, setEntriesByDir] = useState<Record<string, TreeEntry[]>>({});
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [selectedPath, setSelectedPath] = useState("");
  const [targetLine, setTargetLine] = useState<number | undefined>();
  const [file, setFile] = useState<FileContent | null>(null);
  const [loadingFile, setLoadingFile] = useState(false);

  // Editor state (dirty tracked without copying full document on every keystroke)
  const [editing, setEditing] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);

  // Search state
  const [searchMode, setSearchMode] = useState<"name" | "text">("name");
  const [query, setQuery] = useState("");
  const [matches, setMatches] = useState<SearchMatch[]>([]);
  const [searching, setSearching] = useState(false);

  const treeScrollRef = useRef<HTMLDivElement>(null);
  const cmHostRef = useRef<HTMLDivElement>(null);
  const cmApiRef = useRef<{
    view: {
      destroy: () => void;
      dispatch: (spec: unknown) => void;
      state: { doc: { toString: () => string; line: (n: number) => { from: number }; lines: number } };
    };
    reconfigureEditable: (nextEditable: boolean) => void;
    reconfigureTheme: (nextLight: boolean) => void;
  } | null>(null);
  const editingRef = useRef(editing);
  editingRef.current = editing;
  const themeRef = useRef(theme);
  themeRef.current = theme;

  const loadDir = useCallback(
    async (dirPath: string) => {
      if (!workspaceId) return;
      try {
        const res = await api<{ entries?: TreeEntry[] }>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/tree?path=${encodeURIComponent(dirPath)}`,
        );
        const filtered = (res.entries ?? []).filter((e) => e.name !== ".git");
        setEntriesByDir((prev) => ({ ...prev, [dirPath]: filtered }));
      } catch { /* ignore */ }
    },
    [workspaceId],
  );

  useEffect(() => {
    setEntriesByDir({});
    setExpanded({});
    setSelectedPath("");
    setFile(null);
    setEditing(false);
    if (workspaceId) void loadDir("");
  }, [workspaceId, loadDir]);

  const openFile = useCallback(
    async (path: string, line?: number) => {
      if (!workspaceId || !path) return;
      setSelectedPath(path);
      setTargetLine(line);
      setEditing(false);
      setLoadingFile(true);
      try {
        const res = await api<FileContent>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/file?path=${encodeURIComponent(path)}`,
        );
        setFile(res);
        setDirty(false);
      } catch (err) {
        toast("파일을 열 수 없습니다", "error", err instanceof ApiError ? err.message : undefined);
        setFile(null);
      } finally {
        setLoadingFile(false);
      }
    },
    [workspaceId],
  );

  // Handle jump-to-file requests from chat/cards
  useEffect(() => {
    if (!fileTarget || fileTarget.diff || fileTarget.workspaceId !== workspaceId) return;
    void openFile(fileTarget.path, fileTarget.line);
    clearFileTarget();
  }, [fileTarget, workspaceId, openFile, clearFileTarget]);

  // Run workspace search
  useEffect(() => {
    const q = query.trim();
    if (!q || !workspaceId) {
      setMatches([]);
      return;
    }
    const timer = window.setTimeout(async () => {
      setSearching(true);
      try {
        const res = await api<{ matches?: SearchMatch[]; entries?: SearchMatch[] }>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/search?mode=${searchMode}&q=${encodeURIComponent(q)}`,
        );
        setMatches(res.matches ?? res.entries ?? []);
      } catch {
        setMatches([]);
      } finally {
        setSearching(false);
      }
    }, 200);
    return () => window.clearTimeout(timer);
  }, [query, searchMode, workspaceId]);

  // Mount lazy CodeMirror 6 ONCE per opened file; reconfigure editable & theme via Compartments (zero destructive remounts!)
  useEffect(() => {
    if (!file || file.binary || !cmHostRef.current) return;
    let disposed = false;
    const host = cmHostRef.current;
    host.innerHTML = "";

    const resolveLight = (t: string) =>
      t === "light" || (t === "system" && window.matchMedia?.("(prefers-color-scheme: light)")?.matches);

    async function mount() {
      const [
        { Compartment, EditorState },
        { EditorView, lineNumbers, highlightActiveLine },
        { syntaxHighlighting, defaultHighlightStyle },
        { classHighlighter },
      ] = await Promise.all([
        import("@codemirror/state"),
        import("@codemirror/view"),
        import("@codemirror/language"),
        import("@lezer/highlight"),
      ]);

      if (disposed) return;

      const ext = file!.path.split(".").pop()?.toLowerCase() ?? "";
      let langExt: unknown[] = [];
      try {
        if (["ts", "tsx", "js", "jsx", "mjs", "cjs"].includes(ext)) {
          const { javascript } = await import("@codemirror/lang-javascript");
          langExt = [javascript({ typescript: ext.startsWith("ts"), jsx: ext.endsWith("x") })];
        } else if (ext === "json") {
          const { json } = await import("@codemirror/lang-json");
          langExt = [json()];
        } else if (ext === "go") {
          const { go } = await import("@codemirror/lang-go");
          langExt = [go()];
        } else if (ext === "py") {
          const { python } = await import("@codemirror/lang-python");
          langExt = [python()];
        } else if (ext === "rs") {
          const { rust } = await import("@codemirror/lang-rust");
          langExt = [rust()];
        } else if (ext === "css") {
          const { css } = await import("@codemirror/lang-css");
          langExt = [css()];
        } else if (ext === "html" || ext === "htm" || ext === "xml") {
          const { html } = await import("@codemirror/lang-html");
          langExt = [html()];
        } else if (ext === "md" || ext === "markdown") {
          const { markdown } = await import("@codemirror/lang-markdown");
          langExt = [markdown()];
        } else if (ext === "yml" || ext === "yaml") {
          const { yaml } = await import("@codemirror/lang-yaml");
          langExt = [yaml()];
        }
      } catch { /* fallback to plain text */ }

      if (disposed) return;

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
            ".cm-scroller": { overflow: "auto", lineHeight: "1.55" },
          },
          { dark: !isLight },
        ),
        syntaxHighlighting(isLight ? defaultHighlightStyle : classHighlighter, { fallback: true }),
      ];

      const editableComp = new Compartment();
      const themeComp = new Compartment();
      const initialLight = resolveLight(themeRef.current);

      const state = EditorState.create({
        doc: file!.content,
        extensions: [
          lineNumbers(),
          highlightActiveLine(),
          EditorView.lineWrapping,
          themeComp.of(makeThemeExts(initialLight) as never),
          ...(langExt as never[]),
          editableComp.of([EditorState.readOnly.of(!editingRef.current), EditorView.editable.of(editingRef.current)]),
          EditorView.updateListener.of((u) => {
            if (u.docChanged) {
              setDirty(true);
            }
          }),
        ],
      });

      const view = new EditorView({ state, parent: host });
      cmApiRef.current = {
        view: view as unknown as NonNullable<typeof cmApiRef.current>["view"],
        reconfigureEditable: (nextEditable: boolean) => {
          view.dispatch({
            effects: editableComp.reconfigure([
              EditorState.readOnly.of(!nextEditable),
              EditorView.editable.of(nextEditable),
            ]),
          });
        },
        reconfigureTheme: (nextLight: boolean) => {
          view.dispatch({
            effects: themeComp.reconfigure(makeThemeExts(nextLight) as never),
          });
        },
      };

      // Scroll and highlight target line when jumping from search!
      if (targetLine && targetLine > 0 && targetLine <= view.state.doc.lines) {
        const lineInfo = view.state.doc.line(targetLine);
        view.dispatch({
          selection: { anchor: lineInfo.from },
          effects: EditorView.scrollIntoView(lineInfo.from, { y: "center" }),
        });
      }
    }

    void mount();
    return () => {
      disposed = true;
      cmApiRef.current?.view.destroy();
      cmApiRef.current = null;
    };
  }, [file]);

  // Reconfigure editable mode without recreating CodeMirror!
  useEffect(() => {
    cmApiRef.current?.reconfigureEditable(editing);
  }, [editing]);

  // Reconfigure theme without recreating CodeMirror!
  useEffect(() => {
    const isLight =
      theme === "light" ||
      (theme === "system" && window.matchMedia?.("(prefers-color-scheme: light)")?.matches);
    cmApiRef.current?.reconfigureTheme(isLight);
  }, [theme]);

  // Scroll to target line without recreating CodeMirror!
  useEffect(() => {
    const view = cmApiRef.current?.view;
    if (!view || !targetLine || targetLine <= 0 || targetLine > view.state.doc.lines) return;
    const lineInfo = view.state.doc.line(targetLine);
    view.dispatch({ selection: { anchor: lineInfo.from } });
  }, [targetLine]);

  async function saveEditedFile() {
    if (!file || saving) return;
    const currentText = cmApiRef.current ? cmApiRef.current.view.state.doc.toString() : file.content;
    setSaving(true);
    try {
      const res = await api<{ etag?: string; mtime?: number; size: number }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/file`,
        {
          method: "PUT",
          body: { path: file.path, content: currentText, etag: file.etag ?? "" },
        },
      );
      setFile({ ...file, content: currentText, size: res.size, etag: res.etag, mtime: res.mtime });
      setDirty(false);
      setEditing(false);
      toast(`${file.path} 저장 완료`, "success");
    } catch (err) {
      toast("파일 저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  }

  // Flatten visible directory tree into a single array for @tanstack/react-virtual
  const flatTree = useMemo(() => {
    const rows: { entry: TreeEntry; depth: number; isOpen: boolean }[] = [];
    const walk = (dirPath: string, depth: number) => {
      const items = entriesByDir[dirPath] ?? [];
      for (const entry of items) {
        const isOpen = entry.kind === "directory" && Boolean(expanded[entry.path]);
        rows.push({ entry, depth, isOpen });
        if (isOpen) walk(entry.path, depth + 1);
      }
    };
    walk("", 0);
    return rows;
  }, [entriesByDir, expanded]);

  const isSearching = Boolean(query.trim());
  const virtualCount = isSearching ? matches.length : flatTree.length;
  const listVirtualizer = useVirtualizer({
    count: virtualCount,
    getScrollElement: () => treeScrollRef.current,
    estimateSize: () => (isSearching ? 44 : 29),
    overscan: 10,
  });

  const showMobileViewer = mobile && Boolean(selectedPath);

  return (
    <div className="flex flex-col h-full min-h-0">
      {/* Search Bar */}
      {!showMobileViewer && (
        <div className="p-2 border-b border-border flex items-center gap-1.5 shrink-0">
          <div className="relative flex-1">
            <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint pointer-events-none" />
            <input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={searchMode === "name" ? "파일명 검색…" : "파일 내용 검색…"}
              className="w-full h-7.5 pl-7 pr-6 rounded-md bg-bg border border-border text-[12px] text-text placeholder:text-faint focus:border-accent outline-none"
            />
            {query && (
              <button
                type="button"
                onClick={() => setQuery("")}
                className="absolute right-1.5 top-1/2 -translate-y-1/2 text-faint hover:text-text cursor-pointer"
              >
                <X size={12} />
              </button>
            )}
          </div>
          <div className="inline-flex rounded-md border border-border bg-bg p-0.5 text-[11px] shrink-0">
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
        </div>
      )}

      {/* Body: Desktop split (tree + code), Mobile master-detail */}
      <div className="flex-1 min-h-0 flex flex-col">
        {!showMobileViewer && (
          <div
            ref={treeScrollRef}
            className={cn("overflow-y-auto p-1.5", selectedPath && !mobile ? "h-[38%] border-b border-border" : "flex-1")}
          >
            {isSearching ? (
              searching ? (
                <div className="p-3 text-[12px] text-faint">검색 중…</div>
              ) : matches.length === 0 ? (
                <div className="p-3 text-[12px] text-faint">검색 결과가 없습니다.</div>
              ) : (
                <div style={{ height: `${listVirtualizer.getTotalSize()}px`, position: "relative", width: "100%" }}>
                  {listVirtualizer.getVirtualItems().map((vRow) => {
                    const m = matches[vRow.index];
                    return (
                      <div
                        key={`${m.path}:${m.line ?? vRow.index}`}
                        data-index={vRow.index}
                        ref={listVirtualizer.measureElement}
                        style={{ position: "absolute", top: 0, left: 0, width: "100%", transform: `translateY(${vRow.start}px)` }}
                      >
                        <button
                          type="button"
                          onClick={() => void openFile(m.path, m.line)}
                          className="w-full text-left px-2 py-1.5 rounded hover:bg-panel2 cursor-pointer space-y-0.5"
                        >
                          <div className="flex items-center gap-1.5 text-[12px] font-mono text-text truncate">
                            <span className="truncate">{m.path}</span>
                            {m.line && <span className="text-accent shrink-0">:{m.line}</span>}
                          </div>
                          {m.text && <div className="text-[11px] font-mono text-dim truncate">{m.text}</div>}
                        </button>
                      </div>
                    );
                  })}
                </div>
              )
            ) : (
              <div style={{ height: `${listVirtualizer.getTotalSize()}px`, position: "relative", width: "100%" }}>
                {listVirtualizer.getVirtualItems().map((vRow) => {
                  const row = flatTree[vRow.index];
                  if (!row) return null;
                  const { entry, depth, isOpen } = row;
                  const isDir = entry.kind === "directory";
                  const isSelected = selectedPath === entry.path;
                  return (
                    <div
                      key={entry.path}
                      style={{ position: "absolute", top: 0, left: 0, width: "100%", transform: `translateY(${vRow.start}px)` }}
                    >
                      <button
                        type="button"
                        onClick={() => {
                          if (isDir) {
                            const next = !isOpen;
                            setExpanded((p) => ({ ...p, [entry.path]: next }));
                            if (next && !entriesByDir[entry.path]) void loadDir(entry.path);
                          } else {
                            void openFile(entry.path);
                          }
                        }}
                        style={{ paddingLeft: `${depth * 14 + 8}px` }}
                        className={cn(
                          "w-full flex items-center gap-1.5 pr-2 py-1.5 text-[12px] text-left rounded transition-colors cursor-pointer touch-target",
                          isSelected ? "bg-accent/15 text-text font-medium" : "text-dim hover:text-text hover:bg-panel2",
                        )}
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
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {selectedPath && (
          <div className="flex-1 min-h-0 flex flex-col">
            <div className="flex items-center justify-between gap-1.5 px-2.5 py-1.5 bg-panel border-b border-border shrink-0">
              <div className="flex items-center gap-1.5 min-w-0">
                {mobile && (
                  <Button size="xs" variant="ghost" onClick={() => setSelectedPath("")}>
                    <ArrowLeft size={13} /> 목록
                  </Button>
                )}
                <span className="text-[11.5px] font-mono text-text truncate" title={selectedPath}>
                  {selectedPath}
                </span>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {focusedKey && (
                  <Button
                    size="xs"
                    variant="ghost"
                    title="채팅에 파일 참조 삽입"
                    onClick={() => insertQuote(focusedKey, targetLine ? `@${selectedPath}:L${targetLine} ` : `@${selectedPath} `)}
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
                {file && !file.binary && !file.truncated && (
                  editing ? (
                    <>
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() => {
                          setEditing(false);
                          setDirty(false);
                          if (cmApiRef.current && file) {
                            const curLen = cmApiRef.current.view.state.doc.toString().length;
                            cmApiRef.current.view.dispatch({ changes: { from: 0, to: curLen, insert: file.content } });
                          }
                        }}
                      >
                        취소
                      </Button>
                      <Button size="xs" variant="primary" disabled={saving || !dirty} onClick={() => void saveEditedFile()}>
                        <Save size={12} /> {saving ? "저장…" : dirty ? "저장*" : "저장"}
                      </Button>
                    </>
                  ) : (
                    <Button size="xs" variant="secondary" onClick={() => setEditing(true)}>
                      편집
                    </Button>
                  )
                )}
              </div>
            </div>
            <div className="flex-1 min-h-0 relative overflow-hidden">
              {loadingFile ? (
                <div className="p-4 text-[12px] text-faint">파일 불러오는 중…</div>
              ) : file?.binary ? (
                <div className="p-4 text-[12px] text-dim">바이너리 파일은 미리보기를 지원하지 않습니다.</div>
              ) : (
                <div ref={cmHostRef} className="h-full w-full" />
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
