import { useEffect, useState } from "react";
import { api, ApiError } from "../../lib/api";
import type { Provider } from "../../lib/types";
import { toast } from "../../store/toast-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Modal } from "../../ui/dialog";
import { Button } from "../../ui/primitives";

interface ConfigSnapshot {
  path: string;
  name?: string;
  format?: "json" | "jsonc" | "yaml";
  content: string;
  version: string;
  exists?: boolean;
}

export function readProviderConfig(id: string, file: string, signal?: AbortSignal) {
  return api<ConfigSnapshot>(`/api/providers/${encodeURIComponent(id)}/config?file=${encodeURIComponent(file)}`, { signal });
}

export interface ConfigSelection {
  provider: Provider;
  file: string;
  snapshot: ConfigSnapshot;
}

const lineFeeds = (value: string) => value.replace(/\r\n?/g, "\n");
function restoreNewlines(value: string, original: string) {
  if (value === lineFeeds(original)) return original;
  return original.includes("\r\n") && !original.replaceAll("\r\n", "").includes("\n") ? value.replaceAll("\n", "\r\n") : value;
}

const ompSample = [
  "# 사내 게이트웨이 프롬프트 캐시·확장 헤더 예시 (OMP 19.8+ compat)",
  "# providers:",
  "#   pics:",
  "#     compat:",
  "#       sessionHeader: X-Session-Id",
  "#       promptCacheSessionHeader: X-Prompt-Cache-Key",
  "#       extraBody:",
  "#         cache_control: ephemeral",
  "",
].join("\n");

export function ProviderConfigEditor({ selection, busy, onClose, onSave }: {
  selection: ConfigSelection;
  busy: boolean;
  onClose: () => void;
  onSave: (name: string, restart: boolean) => void;
}) {
  const { provider, file, snapshot } = selection;
  const [base, setBase] = useState(snapshot);
  const [source, setSource] = useState(snapshot.content);
  const [text, setText] = useState(() => lineFeeds(snapshot.content));
  const [pending, setPending] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [latest, setLatest] = useState<ConfigSnapshot>();
  const [error, setError] = useState("");
  const [discard, setDiscard] = useState(false);
  const dirty = text !== lineFeeds(base.content);
  const name = base.name || file;
  const format = base.format ?? "json";
  const locked = !base.version || pending;
  const cannotSave = locked || conflict;

  useEffect(() => {
    if (!dirty) return;
    function warn(event: BeforeUnloadEvent) {
      event.preventDefault();
      event.returnValue = "";
    }
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  function close() {
    if (pending) return;
    if (dirty) setDiscard(true);
    else onClose();
  }

  function update(value: string) {
    setText(value);
    setError("");
  }

  function validateJSON(pretty = false) {
    try {
      const parsed = JSON.parse(text);
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        setError("최상위 값은 JSON 객체({})여야 합니다.");
        return false;
      }
      if (pretty) update(JSON.stringify(parsed, null, 2) + "\n");
      return true;
    } catch {
      setError("JSON 문법 오류가 있습니다. 따옴표와 괄호를 확인하세요.");
      return false;
    }
  }

  async function save(restart: boolean) {
    if (cannotSave || (format === "json" && !validateJSON())) return;
    setPending(true);
    setError("");
    try {
      await api(`/api/providers/${encodeURIComponent(provider.id)}/config`, {
        method: "PUT",
        body: { file, version: base.version, content: restoreNewlines(text, source) },
      });
      onSave(name, restart);
    } catch (err) {
      setPending(false);
      if (err instanceof ApiError && err.status === 409) setConflict(true);
      setError(err instanceof ApiError ? err.message : "설정을 저장하지 못했습니다.");
    }
  }

  async function compare() {
    setPending(true);
    try {
      const current = await readProviderConfig(provider.id, file);
      if (!current.version || current.path !== base.path || current.format !== base.format) {
        setError("설정 경로나 형식이 바뀌었습니다. 편집본을 복사한 뒤 설정을 다시 여세요.");
        return;
      }
      setLatest(current);
      setError("");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "현재 설정을 읽지 못했습니다.");
    } finally {
      setPending(false);
    }
  }

  function resolve(keep: boolean) {
    if (!latest) return;
    setBase(latest);
    if (!keep) {
      setSource(latest.content);
      update(lineFeeds(latest.content));
    }
    setConflict(false);
    setLatest(undefined);
    setError("");
  }

  return (
    <>
      <Modal
        open
        onOpenChange={(open) => { if (!open) close(); }}
        title={`${provider.name} ${name} 편집`}
        description={base.path}
        className="max-w-2xl [overflow-wrap:anywhere]"
      >
        <div className="space-y-3 text-[12px]">
          {!base.version && <p role="alert">파일 버전을 확인할 수 없어 읽기 전용입니다. Daemon을 업데이트한 뒤 다시 여세요.</p>}
          {format === "jsonc" && <p className="text-dim">JSONC · 주석과 항목 순서를 유지합니다. 저장할 때 문법을 확인합니다.</p>}
          {latest && <p className="font-medium">내 편집본</p>}
          <textarea
            rows={latest ? 7 : 16}
            aria-label={`${provider.name} ${name} 내용`}
            readOnly={locked}
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            value={text}
            onChange={(e) => update(e.target.value)}
            className="w-full rounded-lg bg-code-bg border border-border px-3 py-2.5 font-mono text-text outline-none focus:border-accent leading-relaxed"
          />
          {error && <div role="alert" className="text-danger bg-danger/10 border border-danger/30 rounded-md px-2.5 py-2">{error}</div>}
          {conflict && (
            <section className="space-y-2 rounded-md border border-warning/40 p-2.5">
              {latest ? (
                <>
                  <p className="font-medium">{latest.exists === false ? "현재 파일이 없습니다. 새 파일의 기본 내용입니다." : "현재 저장된 설정"}</p>
                  <pre className="max-h-36 overflow-auto whitespace-pre-wrap break-all rounded bg-code-bg p-2">{latest.content}</pre>
                  <p className="text-dim">내 편집본으로 계속하면 다음 저장 때 위 설정을 교체합니다.</p>
                  <div className="flex flex-wrap gap-2">
                    <Button size="xs" onClick={() => resolve(true)}>내 편집본으로 계속</Button>
                    <Button size="xs" onClick={() => resolve(false)}>편집본 버리고 최신 설정 열기</Button>
                  </div>
                </>
              ) : <Button size="xs" disabled={pending} onClick={() => void compare()}>최신 설정과 비교</Button>}
            </section>
          )}
          <div className="flex flex-wrap items-center justify-between gap-2">
            {format === "json" && (
              <Button size="xs" variant="ghost" disabled={locked} onClick={() => validateJSON(true)}>JSON 포맷 정리</Button>
            )}
            {format === "yaml" && (
              <div className="flex items-center gap-2">
                <span className="text-faint font-mono">YAML</span>
                {provider.protocol === "omp-acp" && file === "models.yml" && (
                  <Button size="xs" variant="ghost" disabled={locked} onClick={() => {
                    update((text.endsWith("\n") || !text ? text : text + "\n") + ompSample);
                    toast("OMP compat 캐시 헤더 예시 스니펫을 추가했습니다", "info");
                  }}>사내 캐시 헤더 스니펫 삽입</Button>
                )}
              </div>
            )}
            <div className="flex flex-wrap items-center gap-2 ml-auto">
              <Button variant="ghost" disabled={pending} onClick={close}>취소</Button>
              <Button variant="secondary" disabled={cannotSave} onClick={() => void save(false)}>저장</Button>
              {provider.lifecycle === "running" && (
                <Button variant="primary" disabled={cannotSave || busy} onClick={() => void save(true)}>저장 후 재시작</Button>
              )}
            </div>
          </div>
        </div>
      </Modal>
      <ConfirmDialog open={discard} onOpenChange={setDiscard} title="설정 편집본을 버릴까요?"
        description={`${provider.name}의 ${name}에 저장하지 않은 내용이 있습니다. 닫으면 이 편집본은 사라집니다.`}
        confirmLabel="편집본 버리기" cancelLabel="계속 편집" danger onConfirm={onClose} />
    </>
  );
}
