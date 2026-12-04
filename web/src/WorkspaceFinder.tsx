import { useEffect, useRef, useState } from "react";
import { Search } from "lucide-react";
import { api, useStore } from "./state";

type Match = { path: string; line?: number; text?: string };
type Results = { matches: Match[]; truncated: boolean };

export function WorkspaceFinder({ workspace, openFile }: {
  workspace: string;
  openFile: (path: string) => void;
}) {
  const supported = useStore(state => state.features.includes("workspace-search"));
  const [query, setQuery] = useState("");
  const [mode, setMode] = useState("name");
  const [visible, setVisible] = useState(false);
  const [pending, setPending] = useState(false);
  const [result, setResult] = useState<Results>();
  const [error, setError] = useState("");
  const request = useRef<AbortController | undefined>(undefined);
  useEffect(() => () => request.current?.abort(), [workspace]);

  function clear() {
    request.current?.abort();
    setResult(undefined);
    setPending(false);
    setError("");
  }
  async function search() {
    clear();
    if (!query.trim()) return;
    const ctrl = new AbortController();
    request.current = ctrl;
    setPending(true);
    try {
      const params = new URLSearchParams({ mode, q: query.trim() });
      const value = await api<Results>("/api/workspaces/" + encodeURIComponent(workspace) + "/search?" + params, undefined, ctrl.signal);
      if (!ctrl.signal.aborted) setResult(value);
    } catch (err) {
      if (!ctrl.signal.aborted) setError(err instanceof Error ? err.message : "검색에 실패했습니다.");
    } finally {
      if (!ctrl.signal.aborted) setPending(false);
    }
  }
  if (!supported) return null;
  return <section className="workspace-finder" data-expanded={visible}>
    <button type="button" aria-expanded={visible} onClick={() => { clear(); setVisible(!visible); }}>
      <Search size={14} />파일 검색
    </button>
    {visible && <>
      <form onSubmit={e => { e.preventDefault(); void search(); }}>
        <select aria-label="검색 대상" value={mode} onChange={e => { clear(); setMode(e.target.value); }}>
          <option value="name">경로</option><option value="text">파일 내용</option>
        </select>
        <input aria-label="작업 경로 검색어" placeholder="검색어" autoFocus maxLength={160} value={query}
          onChange={e => { clear(); setQuery(e.target.value); }} />
        <button type="submit" disabled={pending || !query.trim()}>검색</button>
      </form>
      {pending && <p role="status">검색 중…</p>}
      {error && <p role="alert">{error}</p>}
      {result && <>
        <ul aria-label="검색 결과">{result.matches.map(match =>
          <li key={JSON.stringify([match.path, match.line])}>
            <button type="button" onClick={() => openFile(match.path)}>
              <strong>{match.path}{match.line ? " · " + match.line + "행" : ""}</strong>
              {match.text && <small>{match.text}</small>}
            </button>
          </li>)}</ul>
        {!result.matches.length && <p role="status">일치하는 파일이 없습니다.</p>}
        {result.truncated && <p>검색 범위의 일부만 확인했습니다.</p>}
      </>}
    </>}
  </section>;
}
