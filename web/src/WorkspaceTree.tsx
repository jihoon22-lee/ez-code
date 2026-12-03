import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { defaultRangeExtractor, useVirtualizer } from "@tanstack/react-virtual";
import { ChevronRight, File, Folder, Link } from "lucide-react";
import { api } from "./state";

type Entry = { name: string; path: string; kind: "directory" | "file" | "symlink" | "other" };
type Page = { entries: Entry[]; nextCursor?: string };
type Directory = { entries: Entry[]; cursor: string; loading: boolean; error?: string; retry?: string };
type Row =
  | { type: "entry"; key: string; entry: Entry; depth: number; parent: string }
  | { type: "state"; key: string; path: string; directory: Directory; depth: number };
const initial: Directory = { entries: [], cursor: "", loading: true };
const rowLimit = 144;
const mobileTree = "(max-width: 680px)";
const entryKey = (path: string) => "entry:" + path;

function directoryStatus(path: string, directory: Directory, load: (path: string, cursor?: string) => void) {
  if (directory.error) return <>
    <span role="alert" title={directory.error}>{directory.error}</span>
    <button type="button" onClick={() => load(path, directory.retry)}>다시 불러오기</button>
  </>;
  if (directory.cursor) return <button type="button" className="workspace-more" disabled={directory.loading}
    onClick={() => load(path, directory.cursor)}>항목 더 보기</button>;
  if (directory.loading) return <span role="status">폴더를 불러오는 중…</span>;
  return directory.entries.length ? null : <span>빈 폴더입니다.</span>;
}

export function WorkspaceTree({ workspace, selected, openFile }: {
  workspace: string;
  selected: string;
  openFile: (path: string) => void;
}) {
  const [directories, setDirectories] = useState(() => new Map<string, Directory>([["", initial]]));
  const [focusedKey, setFocusedKey] = useState("");
  const [rowHeight, setRowHeight] = useState(() => window.matchMedia(mobileTree).matches ? 34 : 28);
  const requests = useRef(new Map<string, AbortController>());
  const scroll = useRef<HTMLDivElement>(null);
  const buttons = useRef(new Map<string, HTMLButtonElement>());
  const pendingFocus = useRef("");

  async function load(path: string, cursor = "") {
    if (requests.current.has(path)) return;
    const control = new AbortController();
    requests.current.set(path, control);
    setDirectories((before) => new Map(before).set(path, {
      ...(before.get(path) ?? initial), loading: true, error: undefined,
    }));
    try {
      const params = new URLSearchParams({ path });
      if (cursor) params.set("cursor", cursor);
      const page = await api<Page>("/api/workspaces/" + encodeURIComponent(workspace) + "/tree?" + params, undefined, control.signal);
      if (control.signal.aborted) return;
      setDirectories((before) => {
        const previous = before.get(path);
        if (!previous) return before;
        const entries = cursor
          ? [...new Map([...previous.entries, ...page.entries].map((entry) => [entry.path, entry])).values()]
          : page.entries;
        return new Map(before).set(path, { entries, cursor: page.nextCursor ?? "", loading: false });
      });
    } catch (error) {
      if (control.signal.aborted) return;
      setDirectories((before) => {
        const previous = before.get(path);
        if (!previous) return before;
        return new Map(before).set(path, {
          ...previous, loading: false,
          retry: (error as { status?: number }).status === 409 ? "" : cursor,
          error: error instanceof Error ? error.message : "폴더를 불러오지 못했습니다.",
        });
      });
    } finally {
      if (requests.current.get(path) === control) requests.current.delete(path);
    }
  }

  useEffect(() => {
    const query = window.matchMedia(mobileTree);
    const resize = () => setRowHeight(query.matches ? 34 : 28);
    query.addEventListener("change", resize);
    return () => query.removeEventListener("change", resize);
  }, []);

  useEffect(() => {
    void load("");
    return () => {
      for (const request of requests.current.values()) request.abort();
      requests.current.clear();
    };
  }, [workspace]);

  function toggle(path: string) {
    if (!directories.has(path)) {
      void load(path);
      return;
    }
    for (const [key, request] of requests.current) {
      if (key !== path && !key.startsWith(path + "/")) continue;
      request.abort();
      requests.current.delete(key);
    }
    setDirectories((before) => new Map([...before].filter(([key]) => key !== path && !key.startsWith(path + "/"))));
  }

  const rows = useMemo(() => {
    const result: Row[] = [];
    function walk(path: string, depth: number) {
      const directory = directories.get(path);
      if (!directory) return;
      for (const entry of directory.entries) {
        result.push({ type: "entry", key: entryKey(entry.path), entry, depth, parent: path });
        if (entry.kind === "directory") walk(entry.path, depth + 1);
      }
      if (path && (directory.loading || directory.error || directory.cursor || !directory.entries.length)) {
        result.push({ type: "state", key: "status:" + path, path, depth, directory });
      }
    }
    walk("", 0);
    return result;
  }, [directories]);
  const indices = useMemo(() => new Map(rows.map((row, index) => [row.key, index])), [rows]);
  const virtual = rows.length > rowLimit;
  const estimateSize = useCallback(() => rowHeight, [rowHeight]);
  const getScrollElement = useCallback(() => scroll.current, []);
  const getItemKey = useCallback((index: number) => rows[index].key, [rows]);
  const rangeExtractor = useCallback((range: Parameters<typeof defaultRangeExtractor>[0]) => {
    const visible = defaultRangeExtractor(range);
    const focused = indices.get(focusedKey);
    return focused !== undefined && !visible.includes(focused) ? [...visible, focused].sort((a, b) => a - b) : visible;
  }, [focusedKey, indices]);
  const virtualizer = useVirtualizer({
    count: rows.length,
    enabled: virtual,
    getScrollElement, estimateSize, overscan: 6, getItemKey, rangeExtractor,
  });
  function isAction(row: Row) {
    return row.type === "state" ? !!row.directory.error || !!row.directory.cursor && !row.directory.loading
      : row.entry.kind === "directory" || row.entry.kind === "file";
  }
  function bind(key: string, button: HTMLButtonElement | null) {
    if (!button) { buttons.current.delete(key); return; }
    buttons.current.set(key, button);
    finishFocus(key, button);
  }
  function finishFocus(key: string, element?: HTMLButtonElement) {
    if (key !== pendingFocus.current || !element) return;
    requestAnimationFrame(() => {
      if (pendingFocus.current !== key || !element.isConnected) return;
      pendingFocus.current = "";
      element.focus({ preventScroll: true });
    });
  }
  function move(index: number) {
    if (index < 0 || index >= rows.length) return;
    const key = rows[index].key;
    pendingFocus.current = key;
    setFocusedKey(key);
    if (virtual) virtualizer.scrollToIndex(index, { align: "auto" });
    else buttons.current.get(key)?.scrollIntoView({ block: "nearest" });
    finishFocus(key, buttons.current.get(key));
  }
  function onKey(event: KeyboardEvent<HTMLUListElement>) {
    const button = (event.target as HTMLElement).closest<HTMLButtonElement>("button");
    const rowElement = button?.closest<HTMLElement>("[data-workspace-row]");
    const index = rowElement?.dataset.workspaceRow ? indices.get(rowElement.dataset.workspaceRow) : undefined;
    if (event.altKey || event.ctrlKey || event.metaKey || index === undefined) return;
    const row = rows[index];
    const seek = (from: number, step: number) => {
      for (let i = from; i >= 0 && i < rows.length; i += step) if (isAction(rows[i])) return i;
      return -1;
    };
    switch (event.key) {
      case "ArrowDown": move(seek(index + 1, 1)); break;
      case "ArrowUp": move(seek(index - 1, -1)); break;
      case "Home": move(seek(0, 1)); break;
      case "End": move(seek(rows.length - 1, -1)); break;
      case "ArrowRight":
        if (row.type !== "entry" || row.entry.kind !== "directory") return;
        if (!directories.has(row.entry.path)) toggle(row.entry.path);
        else if (rows[index + 1]?.depth > row.depth && isAction(rows[index + 1])) move(index + 1);
        break;
      case "ArrowLeft":
        if (row.type !== "entry") return;
        if (directories.has(row.entry.path)) toggle(row.entry.path);
        else if (row.parent) move(indices.get(entryKey(row.parent)) ?? -1);
        break;
      default: return;
    }
    event.preventDefault();
  }
  const root = directories.get("") ?? initial;
  const rootStatus = directoryStatus("", root, load);
  const visible = virtual ? virtualizer.getVirtualItems() : rows.map((_, index) => ({ index, start: 0 }));
  return <div ref={scroll} className="workspace-list" aria-label="파일 트리">
    <ul className={"workspace-tree" + (virtual ? " workspace-tree-virtual" : "")}
      data-loaded-entries={root.entries.length}
      style={virtual ? { height: virtualizer.getTotalSize() } : undefined}
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget)) setFocusedKey("");
      }}
      onFocus={(event) => {
        const row = (event.target as HTMLElement).closest<HTMLElement>("[data-workspace-row]");
        if (row?.dataset.workspaceRow) setFocusedKey(row.dataset.workspaceRow);
      }} onKeyDown={onKey} aria-keyshortcuts="ArrowUp ArrowDown ArrowLeft ArrowRight Home End">
      {visible.map(({ index, start }) => {
        const row = rows[index];
        const indent = { paddingInlineStart: Math.min(row.depth, 30) * 10 };
        const style = virtual ? { ...indent, transform: `translateY(${start}px)`, height: rowHeight } : indent;
        if (row.type === "state") {
          const status = directoryStatus(row.path, row.directory, load);
          return <li key={row.key} data-workspace-row={row.key} className="workspace-tree-status"
            style={style} ref={(element) => bind(row.key, element?.querySelector("button") ?? null)}>{status}</li>;
        }
        const { entry } = row;
        const open = directories.has(entry.path);
        return <li key={row.key} style={style} data-workspace-row={row.key}>
          {entry.kind === "directory" ? (
            <button type="button" ref={(button) => bind(row.key, button)} aria-expanded={open} title={entry.path} onClick={() => toggle(entry.path)}>
              <ChevronRight size={13} className={open ? "workspace-expanded" : ""} />
              <Folder size={14} /><span>{entry.name}</span>
            </button>
          ) : entry.kind === "file" ? (
            <button type="button" ref={(button) => bind(row.key, button)} aria-pressed={selected === entry.path} title={entry.path} onClick={() => openFile(entry.path)}>
              <File size={14} /><span>{entry.name}</span>
            </button>
          ) : (
            <span className="workspace-nonfile" title={entry.path}>
              <Link size={14} /><span>{entry.name}</span>
              <small>{entry.kind === "symlink" ? "심볼릭 링크" : "미지원 형식"}</small>
            </span>
          )}
        </li>;
      })}
    </ul>
    {rootStatus && <div className="workspace-tree-status">{rootStatus}</div>}
  </div>;
}
