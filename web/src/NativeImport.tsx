import { useEffect, useRef, useState } from "react";
import { api, providerOnline, type Project, type Provider } from "./state";

type PreviewRow = {
  directory: string;
  title: string;
  available: boolean;
  registered: boolean;
  native?: string;
  updated?: number;
  projectName?: string;
};
type Preview = {
  epoch: string;
  projects: PreviewRow[];
  items: PreviewRow[];
  nextCursor?: string;
};
type ImportResult = { projects: Project[]; sessions: string[] };
type Selection = Pick<PreviewRow, "directory" | "native" | "title">;

const maxSelections = 50;
const updatedTime = new Intl.DateTimeFormat("ko-KR", {
  dateStyle: "medium",
  timeStyle: "short",
});
const scopeKey = (row: PreviewRow | Selection) =>
  JSON.stringify([row.directory, row.native ?? ""]);

export function NativeImport({
  providers,
  busy,
  setBusy,
  imported,
  openProject,
  openProviderSettings,
}: {
  providers: Provider[];
  busy: boolean;
  setBusy: (busy: boolean) => void;
  imported: (projects: Project[]) => void;
  openProject: (project: Project) => void;
  openProviderSettings: () => void;
}) {
  const online = providers.filter(providerOnline);
  const [provider, setProvider] = useState(online[0]?.id ?? "");
  const [query, setQuery] = useState("");
  const [preview, setPreview] = useState<Preview & { query: string }>();
  const [selected, setSelected] = useState(() => new Map<string, Selection>());
  const [result, setResult] = useState<ImportResult>();
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [needsRefresh, setNeedsRefresh] = useState(false);
  const reading = useRef<AbortController | null>(null);
  const submitting = useRef(false);
  const serving = online.find((entry) => entry.id === provider);
  const stale = !!preview && preview.epoch !== serving?.epoch;

  useEffect(() => () => reading.current?.abort(), []);

  async function discover(cursor?: string) {
    if (!serving || submitting.current) return;
    reading.current?.abort();
    const request = new AbortController();
    reading.current = request;
    setLoading(true);
    setError("");
    setResult(undefined);
    const search = cursor ? (preview?.query ?? query.trim()) : query.trim();
    const params = new URLSearchParams({ provider, q: search });
    if (cursor) params.set("cursor", cursor);
    try {
      const discovered = await api<Preview>(
        "/api/import?" + params,
        undefined,
        request.signal,
      );
      if (request.signal.aborted) return;
      setPreview((before) => ({
        ...discovered,
        query: search,
        projects: cursor ? (before?.projects ?? []) : discovered.projects,
        items: cursor
          ? [
              ...new Map(
                [...(before?.items ?? []), ...discovered.items].map((row) => [
                  scopeKey(row),
                  row,
                ]),
              ).values(),
            ]
          : discovered.items,
      }));
      setSelected((before) => {
        if (preview && preview.epoch !== discovered.epoch) return new Map();
        const next = new Map(before);
        for (const row of [...discovered.projects, ...discovered.items]) {
          if (!row.available || row.registered) next.delete(scopeKey(row));
        }
        return next;
      });
      setNeedsRefresh(false);
    } catch (error) {
      if (!request.signal.aborted) {
        setError(
          error instanceof Error
            ? error.message
            : "미리보기를 불러오지 못했습니다.",
        );
        if ((error as { status?: number }).status === 409)
          setNeedsRefresh(true);
      }
    } finally {
      if (!request.signal.aborted) setLoading(false);
    }
  }

  const locked = busy || loading || stale || needsRefresh;
  function rowView(row: PreviewRow) {
    const key = scopeKey(row);
    const selectedRow = selected.has(key);
    const updated = row.updated ? new Date(row.updated) : undefined;
    return (
      <label className="import-choice" key={key}>
        <input
          type="checkbox"
          checked={selectedRow}
          disabled={
            locked ||
            !row.available ||
            row.registered ||
            (!selectedRow && selected.size >= maxSelections)
          }
          onChange={(e) => {
            const checked = e.target.checked;
            setSelected((before) => {
              const next = new Map(before);
              if (checked && before.size < maxSelections) {
                next.set(key, {
                  native: row.native,
                  directory: row.directory,
                  title: row.title,
                });
              } else {
                next.delete(key);
              }
              return next;
            });
          }}
        />
        <span>
          <strong>{row.title || row.directory}</strong>
          {row.projectName && <small>{row.projectName}</small>}
          <code>{row.directory}</code>
          {updated && Number.isFinite(updated.getTime()) && (
            <small>
              마지막 활동{" "}
              <time dateTime={updated.toISOString()}>
                {updatedTime.format(updated)}
              </time>
            </small>
          )}
          {(!row.available || row.registered) && (
            <small>
              {!row.available ? "현재 경로를 확인할 수 없음" : "이미 연결됨"}
            </small>
          )}
        </span>
      </label>
    );
  }

  return (
    <section className="native-import">
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void discover();
        }}
      >
        <label>
          가져올 Provider
          <select
            aria-label="가져올 Provider"
            value={serving?.id ?? ""}
            disabled={busy}
            onChange={(e) => {
              reading.current?.abort();
              setLoading(false);
              setProvider(e.target.value);
              setPreview(undefined);
              setSelected(new Map());
              setNeedsRefresh(false);
              setError("");
              setResult(undefined);
            }}
          >
            {!serving && (
              <option value="" disabled>
                Provider 선택
              </option>
            )}
            {online.map((entry) => (
              <option key={entry.id} value={entry.id}>
                {entry.name}
              </option>
            ))}
          </select>
        </label>
        <label>
          Native 세션 검색
          <input
            value={query}
            placeholder="세션 제목"
            onChange={(e) => setQuery(e.target.value)}
            disabled={busy}
          />
        </label>
        <button type="submit" disabled={!serving || busy || loading}>
          {loading
            ? "확인 중…"
            : preview
              ? "미리보기 새로고침"
              : "가져오기 미리 보기"}
        </button>
      </form>
      {!online.length && (
        <div className="provider-create-notice">
          <p>가져오려면 Provider를 시작하세요.</p>
          <button type="button" onClick={openProviderSettings}>
            Provider 설정 열기
          </button>
        </div>
      )}
      {(stale || needsRefresh) && (
        <p role="status">
          가져올 대상이 변경되었습니다. 미리보기를 다시 확인하세요.
        </p>
      )}
      {preview && (
        <>
          {!preview.projects.length && !preview.items.length && (
            <p className="hint">찾은 프로젝트나 세션이 없습니다.</p>
          )}
          <div className="import-results">
            {!!preview.projects.length && (
              <section aria-label="발견된 Native 프로젝트">
                <h3>Native 프로젝트</h3>
                <p>경로만 연결할 프로젝트를 선택하세요.</p>
                {preview.projects.map(rowView)}
              </section>
            )}
            {!!preview.items.length && (
              <section aria-label="발견된 Native 세션">
                <h3>Native 세션</h3>
                <p>선택한 세션만 연결됩니다.</p>
                {preview.items.map(rowView)}
              </section>
            )}
          </div>
          {preview.nextCursor && (
            <button
              type="button"
              className="import-more"
              disabled={locked}
              onClick={() => void discover(preview.nextCursor)}
            >
              세션 더 보기
            </button>
          )}
          {selected.size === maxSelections && (
            <p role="status">
              한 번에 최대 {maxSelections}개를 가져올 수 있습니다.
            </p>
          )}
          {!!selected.size && (
            <details className="import-summary">
              <summary>선택한 항목 {selected.size}개</summary>
              <ul>
                {[...selected].map(([key, row]) => (
                  <li key={key}>
                    <span>{row.title || row.directory}</span>
                    <button
                      type="button"
                      disabled={busy}
                      aria-label={(row.title || row.directory) + " 선택 해제"}
                      onClick={() =>
                        setSelected((before) => {
                          const next = new Map(before);
                          next.delete(key);
                          return next;
                        })
                      }
                    >
                      선택 해제
                    </button>
                  </li>
                ))}
              </ul>
            </details>
          )}
          <button
            type="button"
            className="primary"
            disabled={locked || !selected.size}
            onClick={async () => {
              if (submitting.current || locked || !selected.size) return;
              submitting.current = true;
              setError("");
              setBusy(true);
              try {
                const importedRows = await api<ImportResult>("/api/import", {
                  provider,
                  epoch: preview.epoch,
                  items: [...selected.values()].map(
                    ({ directory, native }) => ({ directory, native }),
                  ),
                });
                imported(importedRows.projects);
                setResult(importedRows);
                setSelected(new Map());
                setPreview(undefined);
              } catch (error) {
                setError(
                  error instanceof Error
                    ? error.message
                    : "가져오지 못했습니다.",
                );
                if ((error as { status?: number }).status === 409)
                  setNeedsRefresh(true);
              } finally {
                submitting.current = false;
                setBusy(false);
              }
            }}
          >
            {busy ? "연결 중…" : "선택한 항목 가져오기"}
          </button>
        </>
      )}
      {error && <p role="alert">{error}</p>}
      {result && (
        <div className="import-complete">
          <p role="status">
            프로젝트 {result.projects.length}개 · 세션 {result.sessions.length}
            개를 연결했습니다.
          </p>
          {result.projects.map((project) => (
            <button
              type="button"
              key={project.id}
              onClick={() => openProject(project)}
            >
              {project.name} 열기
            </button>
          ))}
        </div>
      )}
    </section>
  );
}
