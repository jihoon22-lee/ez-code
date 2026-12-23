import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { AlertTriangle, Pause, Pencil, Play, Plus, RefreshCw, Sparkles, Trash2, Zap } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import type { Project, Provider, Session } from "../../lib/types";
import { workspaceLabel } from "../../lib/utils";
import { toast } from "../../store/toast-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Modal } from "../../ui/dialog";
import { Badge, Button, EmptyState, IconButton, Input, Select } from "../../ui/primitives";

export interface NativeAutomationAction {
  type?: string;
  prompt?: string;
  command?: string;
  code?: string;
  args?: unknown;
  to?: { session?: string; subagent?: string };
}

export interface NativeAutomationTrigger {
  type?: string;
  cron?: string;
  every?: string;
  at?: string;
  tz?: string;
  event?: string;
}

export interface NativeAutomation {
  id: string;
  name?: string;
  title?: string;
  status?: string;
  paused?: boolean;
  enabled?: boolean;
  timeout?: string;
  tz?: string;
  sessionID?: string;
  directory?: string;
  trigger?: NativeAutomationTrigger;
  action?: NativeAutomationAction;
}

type ActionKind = "prompt" | "shell" | "code";

interface AutomationEditorState {
  mode: "create" | "edit";
  original?: NativeAutomation;
  sessionID: string;
  name: string;
  cron: string;
  timeout: string;
  actionType: ActionKind;
  actionBody: string;
}

function isPaused(item: NativeAutomation): boolean {
  if (typeof item.paused === "boolean") return item.paused;
  if (typeof item.enabled === "boolean") return !item.enabled;
  return (item.status ?? "").toLowerCase() === "paused";
}

function actionSummary(action?: NativeAutomationAction): { kind: ActionKind; body: string } {
  const kind = (action?.type ?? "").toLowerCase();
  if (kind === "shell" || (!kind && action?.command)) {
    return { kind: "shell", body: action?.command ?? "" };
  }
  if (kind === "code" || (!kind && action?.code)) {
    return { kind: "code", body: action?.code ?? "" };
  }
  return { kind: "prompt", body: action?.prompt ?? "" };
}

function errMsg(err: unknown, fallback: string): string {
  return err instanceof ApiError && err.message ? err.message : fallback;
}

function automationPayload(editor: AutomationEditorState) {
  const original = editor.original;
  const content = editor.actionBody.trim();
  const action: NativeAutomationAction =
    editor.actionType === "shell"
      ? { type: "shell", command: content }
      : editor.actionType === "code"
        ? { type: "code", code: content, args: original?.action?.args }
        : { type: "prompt", prompt: content, to: original?.action?.to };
  const timeout = editor.actionType === "prompt" ? "" : editor.timeout.trim();
  return {
    name: editor.name.trim(),
    action,
    sessionID: original ? undefined : editor.sessionID,
    trigger: original && original.trigger?.type !== "cron"
      ? undefined
      : { type: "cron", cron: editor.cron.trim(), tz: original?.trigger?.tz },
    timeout: timeout || (original?.timeout ? false : undefined),
  };
}

export function NativeAutomationsSection({
  providers, projects, sessions,
}: {
  providers: Provider[];
  projects: Project[];
  sessions: Session[];
}) {
  const [chosenProvider, setProviderId] = useState("");
  const [chosenProject, setProjectId] = useState("");
  const [chosenWorkspace, setWorkspaceId] = useState("");
  const provider = providers.find((p) => p.id === chosenProvider) ?? providers[0];
  const selectedProject = projects.find((p) => p.id === chosenProject) ?? projects[0];
  const workspaces = selectedProject?.workspaces ?? [];
  const workspaceId = (workspaces.find((w) => w.id === chosenWorkspace) ?? workspaces[0])?.id;
  if (!provider || !selectedProject || !workspaceId) {
    return <EmptyState icon={<Sparkles size={18} />} title="자동화를 관리할 작업 경로가 없습니다"
      description="실행 중인 OpenCode 2.6.3 이상 Provider와 등록된 작업 경로가 필요합니다." />;
  }
  const providerId = provider.id;
  const owners = sessions.filter((s) => s.provider === providerId && s.project === selectedProject.id &&
    s.workspace === workspaceId && !s.readOnlyReview && !s.archived &&
    (s.storageScope ?? "") === (provider.storageScope ?? ""));
  const selectors = (
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <Select
            aria-label="Provider 선택"
            value={providerId}
            onChange={(e) => setProviderId(e.target.value)}
            className="h-8 text-[12px] w-auto min-w-[140px] max-w-full"
          >
            {providers.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name} ({p.distribution?.applied || p.version})
              </option>
            ))}
          </Select>
          <Select
            aria-label="프로젝트 선택"
            value={selectedProject?.id ?? ""}
            onChange={(e) => setProjectId(e.target.value)}
            className="h-8 text-[12px] w-auto min-w-[140px] max-w-full"
          >
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Select>
          {workspaces.length > 1 && (
            <Select
              aria-label="워크스페이스 선택"
              value={workspaceId}
              onChange={(e) => setWorkspaceId(e.target.value)}
              className="h-8 text-[12px] w-auto min-w-[140px] max-w-full"
            >
              {workspaces.map((w) => (
                <option key={w.id} value={w.id}>
                  {workspaceLabel(w, selectedProject?.name ?? "")}
                </option>
              ))}
            </Select>
          )}
        </div>
  );
  return (
    <WorkspaceAutomations
      key={JSON.stringify([providerId, provider.epoch, provider.storageScope, selectedProject.id, workspaceId])}
      providerId={providerId}
      project={selectedProject.id}
      workspace={workspaceId}
      sessionStore={provider.storageScope ?? ""}
      selectors={selectors}
      owners={owners}
    />
  );
}

function WorkspaceAutomations({
  providerId, project, workspace, sessionStore, selectors, owners,
}: {
  providerId: string;
  project: string;
  workspace: string;
  sessionStore: string;
  selectors: ReactNode;
  owners: Session[];
}) {
  const url = `/api/providers/${encodeURIComponent(providerId)}/automations`;
  const qs = new URLSearchParams({ project, workspace }).toString();
  const inflight = useRef<AbortController | null>(null);
  const [reason, setReason] = useState("");
  const [items, setItems] = useState<NativeAutomation[]>([]);
  const [supported, setSupported] = useState(true);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [busyId, setBusyId] = useState("");
  const [editor, setEditor] = useState<AutomationEditorState | null>(null);
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState<NativeAutomation | null>(null);

  const reload = useCallback(async () => {
    inflight.current?.abort();
    const controller = new AbortController();
    inflight.current = controller;
    setLoading(true);
    try {
      const res = await api<{ supported: boolean; reason?: string; automations: NativeAutomation[] }>(
        `${url}?${qs}`, { signal: controller.signal, sessionStore },
      );
      if (controller.signal.aborted) return;
      setSupported(res.supported);
      setReason(res.reason ?? "");
      setItems(res.automations ?? []);
      setError("");
    } catch (err) {
      if (controller.signal.aborted) return;
      setItems([]);
      setError(errMsg(err, "OpenCode 자동화 목록을 불러오지 못했습니다."));
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }, [url, qs, sessionStore]);

  useEffect(() => {
    void reload();
    return () => inflight.current?.abort();
  }, [reload]);

  async function runAction(item: NativeAutomation, action: "pause" | "resume" | "run") {
    setBusyId(item.id);
    try {
      await api(
        `${url}/${encodeURIComponent(item.id)}/${action}?${qs}`,
        { method: "POST", sessionStore },
      );
      toast(
        action === "run"
          ? "자동화를 즉시 실행했습니다"
          : action === "pause"
            ? "자동화를 일시 중지했습니다"
            : "자동화를 다시 시작했습니다",
        "success",
      );
      void reload();
    } catch (err) {
      toast("자동화 제어 실패", "error", errMsg(err, ""));
    } finally {
      setBusyId("");
    }
  }

  async function confirmDelete() {
    if (!deleting) return;
    const target = deleting;
    setDeleting(null);
    setBusyId(target.id);
    try {
      await api(
        `${url}/${encodeURIComponent(target.id)}?${qs}`,
        { method: "DELETE", sessionStore },
      );
      toast("자동화를 삭제했습니다", "info");
      void reload();
    } catch (err) {
      toast("자동화 삭제 실패", "error", errMsg(err, ""));
    } finally {
      setBusyId("");
    }
  }

  async function saveEditor(e: React.FormEvent) {
    e.preventDefault();
    if (!editor || saving || !supported || error) return;
    const body = automationPayload(editor);
    if (!body.name || !editor.actionBody.trim() || (body.trigger && !body.trigger.cron)) {
      toast("이름, 실행 주기와 내용을 입력하세요", "error");
      return;
    }
    if (editor.mode === "create" && !owners.some((s) => s.native === editor.sessionID)) {
      toast("이 작업 경로의 소유 세션을 선택하세요", "error");
      return;
    }
    const id = editor.original?.id;
    setSaving(true);
    try {
      const path = id ? `${url}/${encodeURIComponent(id)}` : url;
      await api(`${path}?${qs}`, { method: id ? "PATCH" : "POST", body, sessionStore });
      toast(id ? "자동화를 수정했습니다" : "자동화를 추가했습니다", "success");
      setEditor(null);
      void reload();
    } catch (err) {
      toast("자동화 저장 실패", "error", errMsg(err, ""));
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="space-y-3" data-native-automations>
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-panel px-3 py-2.5">
        {selectors}
        <div className="flex items-center gap-1.5 shrink-0">
          <IconButton aria-label="자동화 새로고침" title="새로고침" onClick={() => void reload()}>
            <RefreshCw size={14} className={loading ? "animate-spin" : ""} />
          </IconButton>
          <Button
            size="sm"
            variant="primary"
            disabled={!supported || loading || !!error || !owners.length}
            onClick={() =>
              setEditor({
                mode: "create",
                sessionID: owners.length === 1 ? owners[0].native : "",
                name: "",
                cron: "0 9 * * *",
                timeout: "2 minutes",
                actionType: "prompt",
                actionBody: "",
              })
            }
          >
            <Plus size={13} /> 자동화 만들기
          </Button>
        </div>
      </div>

      {error && (
        <div role="alert" className="rounded-lg border border-warning/35 bg-warning/10 px-3 py-2 text-[12px] text-warning flex items-center gap-2">
          <AlertTriangle size={14} className="shrink-0" />
          <span className="break-words">{error}</span>
        </div>
      )}

      {supported && !error && !loading && !owners.length && (
        <p className="px-1 text-[12px] text-dim">이 작업 경로에 일반 세션을 만들면 자동화를 추가할 수 있습니다.</p>
      )}
      {error ? null : !supported ? (
        <div className="rounded-xl border border-border bg-panel">
          <EmptyState
            icon={<Sparkles size={18} />}
            title="자동화를 사용할 수 없습니다"
            description={reason || "이 작업 경로에서 OpenCode 자동화 설정을 확인하세요."}
          />
        </div>
      ) : items.length === 0 ? (
        <div className="rounded-xl border border-border bg-panel">
          <EmptyState
            icon={<Zap size={18} />}
            title={loading ? "자동화를 불러오는 중…" : "등록된 OpenCode 자동화가 없습니다"}
            description="OpenCode 2.6.3 이상의 네이티브 자동화(프롬프트·셸 명령·코드)를 만들고 인라인으로 수정·실행할 수 있습니다."
          />
        </div>
      ) : (
        <div className="space-y-2">
          {items.map((item) => {
            const paused = isPaused(item);
            const busy = busyId === item.id || loading;
            const act = actionSummary(item.action);
            const triggerText = item.trigger?.cron || item.trigger?.every || item.trigger?.at || item.trigger?.event || item.trigger?.type || "수동";
            return (
              <div
                key={item.id}
                data-automation-id={item.id}
                className="rounded-xl border border-border bg-panel p-3.5 flex flex-col gap-2"
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-semibold text-[14px] text-text truncate">
                        {item.name || item.title || item.id}
                      </span>
                      <Badge className={paused ? "text-dim bg-panel2 border-border" : "text-success bg-success/12 border-success/35"}>
                        {item.status === "done" ? "완료" : paused ? "일시 중지" : "활성"}
                      </Badge>
                      <Badge className="font-mono text-dim bg-panel2 border-border">{act.kind}</Badge>
                      <span className="text-[12px] font-mono text-faint">{[triggerText, item.trigger?.tz ?? item.tz].filter(Boolean).join(" · ")}</span>
                      {item.timeout ? (
                        <span className="text-[12px] font-mono text-faint">제한 {item.timeout}</span>
                      ) : null}
                    </div>
                    {act.body && (
                      <p className="mt-1 text-[12px] font-mono text-dim line-clamp-2 break-all">{act.body}</p>
                    )}
                  </div>
                  <div className="flex items-center gap-1 shrink-0">
                    <Button
                      size="xs"
                      variant="secondary"
                      disabled={busy}
                      onClick={() => void runAction(item, "run")}
                    >
                      <Zap size={11} /> 실행
                    </Button>
                    <Button
                      size="xs"
                      variant="ghost"
                      disabled={busy}
                      onClick={() => void runAction(item, paused ? "resume" : "pause")}
                    >
                      {paused ? <Play size={11} /> : <Pause size={11} />}
                      {paused ? "재개" : "중지"}
                    </Button>
                    <Button
                      size="xs"
                      variant="ghost"
                      disabled={busy || !!item.action?.to?.subagent || item.trigger?.type === "event"}
                      title={item.action?.to?.subagent || item.trigger?.type === "event" ? "이 작업의 편집은 생성한 세션에서 지원됩니다." : undefined}
                      onClick={() =>
                        setEditor({
                          mode: "edit",
                          original: item,
                          sessionID: item.sessionID ?? "",
                          name: item.name || item.title || item.id,
                          cron: item.trigger?.cron ?? "",
                          timeout: item.timeout ?? "",
                          actionType: act.kind,
                          actionBody: act.body,
                        })
                      }
                    >
                      <Pencil size={11} /> 편집
                    </Button>
                    <Button
                      size="xs"
                      variant="ghost"
                      className="hover:text-danger"
                      disabled={busy}
                      onClick={() => setDeleting(item)}
                    >
                      <Trash2 size={11} /> 삭제
                    </Button>
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}

      <Modal
        open={Boolean(editor)}
        onOpenChange={(open) => { if (!open) setEditor(null); }}
        title={editor?.mode === "edit" ? "OpenCode 자동화 인라인 편집" : "새 OpenCode 자동화"}
        description="선택한 작업 경로와 소유 세션의 권한으로 실행됩니다. 프롬프트를 실행하면 모델 사용료가 발생할 수 있습니다."
      >
        {editor && (
          <form onSubmit={(e) => void saveEditor(e)} className="space-y-3">
            <div>
              <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-session">소유 세션</label>
              <Select id="auto-session" required value={editor.sessionID} disabled={editor.mode === "edit"}
                onChange={(e) => setEditor({ ...editor, sessionID: e.target.value })}>
                <option value="">{editor.mode === "edit" ? "소유 세션 없음" : "세션 선택"}</option>
                {owners.map((s) => <option key={s.key} value={s.native}>{s.title || s.native}</option>)}
              </Select>
            </div>
            <div>
              <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-name">이름</label>
              <Input
                id="auto-name"
                value={editor.name}
                onChange={(e) => setEditor((cur) => (cur ? { ...cur, name: e.target.value } : null))}
                placeholder="매일 오전 9시 린트 점검"
                required
              />
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              {(editor.mode === "create" || editor.original?.trigger?.type === "cron") && (
                <div>
                  <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-cron">Cron 식</label>
                  <Input
                    id="auto-cron"
                    value={editor.cron}
                    onChange={(e) => setEditor((cur) => (cur ? { ...cur, cron: e.target.value } : null))}
                    placeholder="0 9 * * *" required
                    className="font-mono"
                  />
                </div>
              )}
              {editor.actionType !== "prompt" && <div>
                <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-timeout">시간 제한 (선택)</label>
                <Input
                  id="auto-timeout"
                  value={editor.timeout}
                  onChange={(e) => setEditor((cur) => (cur ? { ...cur, timeout: e.target.value } : null))}
                  placeholder="2 minutes"
                  className="font-mono"
                />
              </div>}
              <div>
                <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-kind">실행 종류</label>
                <Select
                  id="auto-kind"
                  value={editor.actionType}
                  onChange={(e) =>
                    setEditor((cur) =>
                      cur ? { ...cur, actionType: e.target.value as ActionKind } : null,
                    )
                  }
                >
                  <option value="prompt">프롬프트 (prompt)</option>
                  <option value="shell">셸 명령 (shell)</option>
                  <option value="code">코드 (code)</option>
                </Select>
              </div>
            </div>
            <div>
              <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-body">실행 내용</label>
              <textarea
                id="auto-body"
                rows={5}
                value={editor.actionBody}
                onChange={(e) => setEditor((cur) => (cur ? { ...cur, actionBody: e.target.value } : null))}
                placeholder={
                  editor.actionType === "shell"
                    ? "git status -sb"
                    : editor.actionType === "code"
                      ? "// 실행할 코드"
                      : "변경된 테스트를 실행하고 실패 원인을 요약해 주세요."
                }
                className="w-full rounded-lg bg-code-bg border border-border px-3 py-2 text-[12px] font-mono text-text outline-none focus:border-accent"
                required
              />
            </div>
            <div className="flex justify-end gap-2 pt-1">
              <Button type="button" variant="ghost" onClick={() => setEditor(null)}>취소</Button>
              <Button type="submit" variant="primary" disabled={saving || loading || !supported || !!error || (editor.mode === "create" && !editor.sessionID)}>
                {saving ? "저장 중…" : editor.mode === "edit" ? "수정 저장" : "만들기"}
              </Button>
            </div>
          </form>
        )}
      </Modal>

      <ConfirmDialog
        open={Boolean(deleting)}
        onOpenChange={(open) => { if (!open) setDeleting(null); }}
        title="OpenCode 자동화 삭제"
        description={deleting ? `"${deleting.name || deleting.title || deleting.id}" 자동화를 삭제합니다.` : ""}
        confirmLabel="삭제"
        danger
        onConfirm={confirmDelete}
      />
    </div>
  );
}
