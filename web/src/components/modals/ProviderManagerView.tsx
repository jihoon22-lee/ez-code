import { useRemovalImpact } from "../../store/removal-impact";
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  ChevronRight,
  FileCode2,
  FileTerminal,
  Play,
  Plus,
  RotateCw,
  Settings,
  Square,
  Trash2,
} from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { distributionNotice, noticeToneClass } from "../../lib/provider-distribution";
import { lifecycleToast } from "../../lib/provider-lifecycle";
import { protocolOf } from "../../lib/provider-protocols";
import { autoRestartNotice, autoRestartWaiting } from "../../lib/provider-restart";
import type { Provider } from "../../lib/types";
import { cn, formatRelativeTime } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Modal } from "../../ui/dialog";
import { Badge, Button, Switch } from "../../ui/primitives";
import { ProjectScopeLine, SavedGrantRows } from "../ProjectBoundary";
import { ProviderForm, TODO_TOOL } from "./ProviderForm";
import { projectScopeView } from "../../lib/project-boundary";

const ProviderCompatibilityModal = lazy(() => import("./ProviderCompatibilityModal"));

export function ProviderManagerView() {
  const providers = useAppStore((s) => s.providers);
  const openOverview = useUI((s) => s.openOverview);

  const [busyIds, setBusyIds] = useState<ReadonlySet<string>>(() => new Set());
  function setBusy(id: string, busy: boolean) {
    setBusyIds((prev) => {
      const next = new Set(prev);
      if (busy) next.add(id);
      else next.delete(id);
      return next;
    });
  }

  // Both reads open a dialog. Only the user's last selection may do that.
  const reading = useRef<AbortController | null>(null);
  useEffect(() => () => reading.current?.abort(), []);
  function chooseFile() {
    reading.current?.abort();
    reading.current = new AbortController();
    return reading.current.signal;
  }

  // Kept while the dialog closes: what it shows does not change on its way out.
  const [form, setForm] = useState<{ open: boolean; target: Provider | null }>({ open: false, target: null });
  const [compatTarget, setCompatTarget] = useState<Provider | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Provider | null>(null);
  const removeImpact = useRemovalImpact(deleteTarget ? { provider: deleteTarget.id } : null);
  const [logModal, setLogModal] = useState<{ title: string; logs: string } | null>(null);
  const [configModal, setConfigModal] = useState<{
    provider: Provider;
    file: string;
    format: "json" | "yaml";
    path: string;
    content: string;
    error: string;
    saving: boolean;
  } | null>(null);
  const [impactConfirm, setImpactConfirm] = useState<{
    provider: Provider;
    action: "restart" | "stop";
    token: string;
    message: string;
    affected: { project?: string; title?: string; key?: string; reason?: string }[];
  } | null>(null);

  async function lifecycleAction(p: Provider, action: "start" | "restart" | "stop", confirmation?: string) {
    setBusy(p.id, true);
    try {
      const answer = await api(`/api/providers/${encodeURIComponent(p.id)}/${action}`, {
        method: "POST",
        body: { epoch: p.epoch, confirmation: confirmation ?? "" },
      });
      const done = lifecycleToast(p.name, action, answer);
      toast(done.title, done.kind, done.detail);
    } catch (err) {
      if (err instanceof ApiError && err.status === 409 && err.payload && typeof err.payload === "object" && "confirmation" in err.payload) {
        const payload = err.payload as {
          confirmation: string;
          message?: string;
          affected?: { project?: string; title?: string; key?: string; reason?: string }[];
        };
        if (action !== "start") {
          setImpactConfirm({
            provider: p,
            action,
            token: String(payload.confirmation),
            message: payload.message || "영향을 받는 활성 작업이 있습니다. 계속 진행할까요?",
            affected: payload.affected ?? [],
          });
          return;
        }
      }
      toast("Provider 제어 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(p.id, false);
    }
  }

  async function switchTodoTool(p: Provider, on: boolean) {
    setBusy(p.id, true);
    try {
      await api(`/api/providers/${encodeURIComponent(p.id)}`, { method: "PATCH", body: { todoTool: on } });
      toast(p.lifecycle === "running" ? `저장했습니다. Provider를 재시작하면 할 일 도구가 ${on ? "켜집니다" : "꺼집니다"}.` : "저장했습니다.", "success");
    } catch (err) {
      toast("저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(p.id, false);
    }
  }

  async function viewLogs(p: Provider) {
    const signal = chooseFile();
    try {
      const res = await api<{ logs: string; error?: string }>(`/api/providers/${encodeURIComponent(p.id)}/logs`, { signal });
      if (signal.aborted) return;
      setLogModal({ title: `${p.name} 진단 로그`, logs: res.logs || res.error || "(출력된 로그가 없습니다)" });
    } catch (err) {
      if (signal.aborted) return;
      toast("로그를 불러올 수 없습니다", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function openConfigEditor(p: Provider, file: string) {
    const signal = chooseFile();
    try {
      const res = await api<{ path: string; content: string; format?: "json" | "yaml" }>(
        `/api/providers/${encodeURIComponent(p.id)}/config?file=${encodeURIComponent(file)}`,
        { signal },
      );
      if (signal.aborted) return;
      const format = res.format === "yaml" ? "yaml" : "json";
      setConfigModal({
        provider: p,
        file,
        format,
        path: res.path,
        content: res.content || (format === "yaml" ? "" : "{}\n"),
        error: "",
        saving: false,
      });
    } catch (err) {
      if (signal.aborted) return;
      toast("설정 파일을 불러올 수 없습니다", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function saveConfigEditor(restartAfter: boolean) {
    if (!configModal || configModal.saving) return;
    if (configModal.format === "json") {
      try {
        const parsed = JSON.parse(configModal.content);
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
          setConfigModal((m) => (m ? { ...m, error: "최상위 값은 JSON 객체({})여야 합니다." } : null));
          return;
        }
      } catch (e) {
        setConfigModal((m) => (m ? { ...m, error: `JSON 문법 오류: ${e instanceof Error ? e.message : String(e)}` } : null));
        return;
      }
    }
    setConfigModal((m) => (m ? { ...m, saving: true, error: "" } : null));
    try {
      await api(`/api/providers/${encodeURIComponent(configModal.provider.id)}/config`, {
        method: "PUT",
        body: { file: configModal.file, content: configModal.content },
      });
      const target = configModal.provider;
      const savedFile = configModal.file;
      setConfigModal(null);
      if (restartAfter && target.lifecycle === "running") {
        toast(`${savedFile} 저장 완료 — Provider를 재시작합니다`, "info");
        await lifecycleAction(target, "restart");
      } else {
        toast(`${savedFile}을(를) 저장했습니다. Provider 재시작 시 적용됩니다.`, "success");
      }
    } catch (err) {
      setConfigModal((m) =>
        m ? { ...m, saving: false, error: err instanceof ApiError ? err.message : "설정을 저장하지 못했습니다." } : null,
      );
    }
  }

  async function confirmDelete() {
    if (!deleteTarget) return;
    try {
      await api(`/api/providers/${encodeURIComponent(deleteTarget.id)}`, { method: "DELETE" });
      toast(`${deleteTarget.name} 등록을 삭제했습니다`, "info");
    } catch (err) {
      toast("삭제 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  return (
    <div className="h-full overflow-y-auto px-5 py-6">
      <div className="max-w-4xl mx-auto space-y-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <Button size="sm" variant="ghost" onClick={openOverview}>
              <ArrowLeft size={14} /> 돌아가기
            </Button>
            <div>
              <h1 className="text-[20px] font-bold text-text">Provider 관리</h1>
              <p className="text-[12px] text-dim">
                설치한 코딩 에이전트 CLI를 등록하고 실행합니다. 프로필과 설정은 Provider마다 따로 관리합니다.
              </p>
            </div>
          </div>
          <Button variant="primary" onClick={() => setForm({ open: true, target: null })}>
            <Plus size={14} /> Provider 추가
          </Button>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
          {providers.map((p) => {
            const running = p.lifecycle === "running";
            // Waiting out an automatic restart's back-off is not a transition
            // in progress: the user may start it now or stop it.
            const waiting = autoRestartWaiting(p);
            const restartNotice = autoRestartNotice(p);
            const notice = distributionNotice(p);
            const busy = busyIds.has(p.id) || p.lifecycle === "starting" || (p.lifecycle === "restarting" && !waiting) || p.lifecycle === "stopping";
            const lifecycleBadge =
              p.lifecycle === "running"
                ? "text-success bg-success/12 border-success/35"
                : p.lifecycle === "failed"
                  ? "text-danger bg-danger/12 border-danger/35"
                  : p.lifecycle === "starting" || p.lifecycle === "restarting"
                    ? "text-status-running bg-status-running/12 border-status-running/35"
                    : "text-dim bg-panel2 border-border";

            return (
              <div key={p.id} className="rounded-xl bg-panel border border-border p-4 flex flex-col gap-3">
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="font-semibold text-[15px] text-text truncate">{p.name}</span>
                      <Badge className="font-mono">{protocolOf(p.protocol).badge}</Badge>
                      <Badge className="font-mono">{p.version}</Badge>
                    </div>
                    <div className="text-[12px] font-mono text-faint mt-0.5 truncate">{p.id}</div>
                  </div>
                  <Badge className={lifecycleBadge}>
                    {p.lifecycle === "running" ? "실행 중" : p.lifecycle === "failed" ? (p.signInRequired ? "로그인 필요" : "오류") : p.lifecycle === "stopped" ? "정지됨" : "전환 중…"}
                  </Badge>
                </div>

                <div className="text-[12px] text-dim space-y-1 bg-panel2/50 rounded-lg p-2.5 border border-border">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-faint">기본 모델</span>
                    <span className="font-mono text-text truncate">{p.defaultModel || p.models?.[0] || "없음"}</span>
                  </div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-faint">사용 가능 모델</span>
                    <span className="font-mono tabular-nums text-text">{p.models?.length ?? 0}개 · 에이전트 {p.agents?.length ?? 0}개</span>
                  </div>
                  {/* Where a CLI of the user's own keeps its sessions only it knows. */}
                  {p.sessionPath && !protocolOf(p.protocol).sharedOnly && (
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-faint shrink-0">세션 저장소</span>
                      <span className="font-mono text-text truncate" title={p.sessionPath}>{p.sessionPath}</span>
                    </div>
                  )}
                  {p.nativeConfig && (
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-faint">설정 파일</span>
                      <span className="font-mono text-text truncate max-w-[220px]" title={p.nativeConfig}>{p.nativeConfig}</span>
                    </div>
                  )}
                  {notice && (
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-faint shrink-0">호환성</span>
                      <div className="flex flex-wrap items-center justify-end gap-1.5 min-w-0">
                        <Badge className={cn("text-[12px]", noticeToneClass(notice.tone))} title={notice.detail}>
                          {notice.label}
                        </Badge>
                        {p.compatibility ? (
                          <button
                            type="button"
                            onClick={() => setCompatTarget(p)}
                            aria-label={`${p.name} 호환성 상세 보기`}
                            className="inline-flex items-center gap-0.5 text-[12px] text-accent hover:underline cursor-pointer tabular-nums"
                          >
                            <span>{notice.summary || "상세 보기"}</span>
                            <ChevronRight size={12} />
                          </button>
                        ) : null}
                      </div>
                    </div>
                  )}
                  {running && <ProjectScopeLine provider={p} />}
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-faint">연결 상태</span>
                    <span className="text-text">
                      API {p.health?.api ? "정상" : "끊김"} · 이벤트 {p.health?.stream ? "정상" : "대기"}
                      {p.lastSeen ? ` · ${formatRelativeTime(p.lastSeen)}` : ""}
                    </span>
                  </div>
                </div>

                {p.protocol === "v2" && (
                  <div className="rounded-lg border border-border px-2.5 py-2">
                    <Switch
                      checked={p.todoTool || Boolean(p.capabilities.todoToolFixed)}
                      disabled={busy || p.capabilities.todoToolFixed}
                      onChange={(on) => { if (!busy) void switchTodoTool(p, on); }}
                      label="할 일 도구"
                      description={p.capabilities.reasons.todoTool ?? TODO_TOOL}
                    />
                  </div>
                )}

                {/* A saved grant opens another Project: revoked from here. */}
                {running && projectScopeView(p)?.state === "open" && <SavedGrantRows provider={p.id} />}

                {restartNotice && (
                  <div className="text-[12px] text-status-running bg-status-running/10 border border-status-running/30 rounded-md px-2.5 py-2 break-words">
                    {restartNotice}
                  </div>
                )}

                {p.error && (
                  <div className="text-[12px] text-danger bg-danger/10 border border-danger/30 rounded-md px-2.5 py-2 break-words">
                    {p.error}
                  </div>
                )}

                <div className="flex flex-wrap items-center gap-1.5 pt-1">
                  {!running ? (
                    <>
                      <Button size="xs" variant="primary" disabled={busy || p.protocol === "v1"} onClick={() => void lifecycleAction(p, "start")}>
                        <Play size={12} /> 시작
                      </Button>
                      {waiting && (
                        <Button size="xs" variant="secondary" disabled={busy} onClick={() => void lifecycleAction(p, "stop")}>
                          <Square size={11} /> 종료
                        </Button>
                      )}
                    </>
                  ) : (
                    <>
                      <Button size="xs" variant="secondary" disabled={busy} onClick={() => void lifecycleAction(p, "restart")}>
                        <RotateCw size={12} /> 재시작
                      </Button>
                      <Button size="xs" variant="secondary" disabled={busy} onClick={() => void lifecycleAction(p, "stop")}>
                        <Square size={11} /> 종료
                      </Button>
                    </>
                  )}
                  <Button size="xs" variant="ghost" onClick={() => void viewLogs(p)}>
                    <FileTerminal size={12} /> 로그
                  </Button>
                  {protocolOf(p.protocol).files.map((file) => (
                    <Button key={file} size="xs" variant="ghost" onClick={() => void openConfigEditor(p, file)}>
                      <FileCode2 size={12} /> {file}
                    </Button>
                  ))}
                  <Button size="xs" variant="ghost" onClick={() => setForm({ open: true, target: p })}>
                    <Settings size={12} /> 편집
                  </Button>
                  {!running && (
                    <Button size="xs" variant="ghost" aria-label={`${p.name} 등록 삭제`} disabled={busy} className="ml-auto text-danger hover:text-danger" onClick={() => setDeleteTarget(p)}>
                      <Trash2 size={12} />
                    </Button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>

      <ProviderForm open={form.open} target={form.target} onClose={() => setForm({ ...form, open: false })} />

      {compatTarget && (
        <Suspense fallback={null}>
          <ProviderCompatibilityModal
            open={Boolean(compatTarget)}
            provider={providers.find((item) => item.id === compatTarget.id) ?? compatTarget}
            onClose={() => setCompatTarget(null)}
            onEdit={() => {
              const latest = providers.find((item) => item.id === compatTarget.id) ?? compatTarget;
              setForm({ open: true, target: latest });
            }}
          />
        </Suspense>
      )}

      {/* Provider Config Editor Modal */}
      <Modal
        open={Boolean(configModal)}
        onOpenChange={(o) => { if (!o && !configModal?.saving) setConfigModal(null); }}
        title={`${configModal?.provider.name ?? ""} ${configModal?.file ?? "opencode.json"} 편집`}
        description={configModal?.path}
        className="max-w-2xl"
      >
        {configModal && (
          <div className="space-y-3">
            <textarea
              rows={16}
              aria-label={`${configModal.provider.name} ${configModal.file} 내용`}
              readOnly={configModal.saving}
              spellCheck={false}
              value={configModal.content}
              onChange={(e) => setConfigModal((m) => (m ? { ...m, content: e.target.value, error: "" } : null))}
              className="w-full rounded-lg bg-code-bg border border-border px-3 py-2.5 text-[12px] font-mono text-text outline-none focus:border-accent leading-relaxed"
            />
            {configModal.error && (
              <div role="alert" className="text-[12px] text-danger bg-danger/10 border border-danger/30 rounded-md px-2.5 py-2">
                {configModal.error}
              </div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2">
              {configModal.format === "json" ? (
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={configModal.saving}
                  onClick={() => {
                    try {
                      const formatted = JSON.stringify(JSON.parse(configModal.content), null, 2) + "\n";
                      setConfigModal((m) => (m ? { ...m, content: formatted, error: "" } : null));
                    } catch (e) {
                      setConfigModal((m) =>
                        m ? { ...m, error: `JSON 문법 오류: ${e instanceof Error ? e.message : String(e)}` } : null,
                      );
                    }
                  }}
                >
                  JSON 포맷 정리
                </Button>
              ) : (
                <div className="flex items-center gap-2">
                  <span className="text-[12px] text-faint font-mono">YAML</span>
                  {configModal.provider.protocol === "omp-acp" && configModal.file === "models.yml" && (
                    <Button
                      size="xs"
                      variant="ghost"
                      disabled={configModal.saving}
                      onClick={() => {
                        const snippet = [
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
                        setConfigModal((m) =>
                          m
                            ? {
                                ...m,
                                content: (m.content.endsWith("\n") || !m.content ? m.content : `${m.content}\n`) + snippet,
                                error: "",
                              }
                            : null,
                        );
                        toast("OMP compat 캐시 헤더 예시 스니펫을 추가했습니다", "info");
                      }}
                    >
                      사내 캐시 헤더 스니펫 삽입
                    </Button>
                  )}
                </div>
              )}
              <div className="flex items-center gap-2">
                <Button variant="ghost" disabled={configModal.saving} onClick={() => setConfigModal(null)}>취소</Button>
                <Button variant="secondary" disabled={configModal.saving} onClick={() => void saveConfigEditor(false)}>
                  저장
                </Button>
                {configModal.provider.lifecycle === "running" && (
                  <Button variant="primary" disabled={configModal.saving || busyIds.has(configModal.provider.id)} onClick={() => void saveConfigEditor(true)}>
                    <RotateCw size={12} /> 저장 후 재시작
                  </Button>
                )}
              </div>
            </div>
          </div>
        )}
      </Modal>

      {/* Diagnostic Logs Modal */}
      <Modal
        open={Boolean(logModal)}
        onOpenChange={(o) => { if (!o) setLogModal(null); }}
        title={logModal?.title ?? "진단 로그"}
        className="max-w-2xl"
      >
        <pre className="p-3 rounded-lg bg-code-bg border border-border text-[12px] font-mono text-text overflow-x-auto max-h-[60dvh] whitespace-pre-wrap break-all">
          {logModal?.logs}
        </pre>
      </Modal>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(o) => { if (!o) setDeleteTarget(null); }}
        title="Provider 등록 삭제"
        description={`"${deleteTarget?.name ?? ""}" 등록을 제거합니다. 실행 파일과 대화 이력은 삭제하지 않습니다.${removeImpact.note}`}
        disabled={removeImpact.loading}
        confirmLabel="등록 삭제"
        danger
        onConfirm={confirmDelete}
      />

      {/* Active-work 409 Impact Confirmation Modal */}
      <Modal
        open={Boolean(impactConfirm)}
        onOpenChange={(o) => { if (!o) setImpactConfirm(null); }}
        title={`${impactConfirm?.provider.name ?? ""} ${impactConfirm?.action === "stop" ? "종료" : "재시작"} 확인`}
        description={impactConfirm?.message}
      >
        <div className="space-y-3">
          {impactConfirm && impactConfirm.affected.length > 0 && (
            <div className="max-h-48 overflow-y-auto space-y-1.5 rounded-lg border border-warning/35 bg-warning/8 p-2.5">
              {impactConfirm.affected.map((item, idx) => (
                <div key={item.key || idx} className="flex items-center justify-between gap-2 text-[12px]">
                  <span className="truncate text-text font-medium">
                    {item.project ? `${item.project} · ` : ""}{item.title || item.key || "활성 작업"}
                  </span>
                  <Badge className="text-[12px] text-warning border-warning/35 shrink-0">{item.reason || "진행 중"}</Badge>
                </div>
              ))}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button variant="ghost" onClick={() => setImpactConfirm(null)}>취소</Button>
            <Button
              variant="danger"
              disabled={Boolean(impactConfirm && busyIds.has(impactConfirm.provider.id))}
              onClick={() => {
                if (!impactConfirm) return;
                const { provider: target, action: act, token } = impactConfirm;
                setImpactConfirm(null);
                void lifecycleAction(target, act, token);
              }}
            >
              확인하고 {impactConfirm?.action === "stop" ? "종료" : "재시작"}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
