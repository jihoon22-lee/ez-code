import { useCallback, useEffect, useMemo, useState } from "react";
import { AlertTriangle, Pause, Pencil, Play, Plus, RefreshCw, Sparkles, Trash2, Zap } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import type { Project, Provider } from "../../lib/types";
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
}

export interface NativeAutomationTrigger {
  type?: string;
  cron?: string;
  schedule?: string;
  event?: string;
}

export interface NativeAutomation {
  id: string;
  name?: string;
  title?: string;
  status?: string;
  paused?: boolean;
  enabled?: boolean;
  timeout?: number;
  directory?: string;
  trigger?: NativeAutomationTrigger;
  action?: NativeAutomationAction;
}

type ActionKind = "prompt" | "command" | "code";

interface AutomationEditorState {
  mode: "create" | "edit";
  id?: string;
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
  if (kind === "command" || (!kind && action?.command)) {
    return { kind: "command", body: action?.command ?? "" };
  }
  if (kind === "code" || (!kind && action?.code)) {
    return { kind: "code", body: action?.code ?? "" };
  }
  return { kind: "prompt", body: action?.prompt ?? "" };
}

function errMsg(err: unknown, fallback: string): string {
  return err instanceof ApiError && err.message ? err.message : fallback;
}

export function NativeAutomationsSection({
  providers,
  projects,
}: {
  providers: Provider[];
  projects: Project[];
}) {
  const [providerId, setProviderId] = useState(() => providers[0]?.id ?? "");
  const [projectId, setProjectId] = useState(() => projects[0]?.id ?? "");
  const [workspaceId, setWorkspaceId] = useState(() => projects[0]?.workspaces[0]?.id ?? "");

  const [items, setItems] = useState<NativeAutomation[]>([]);
  const [supported, setSupported] = useState(true);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [busyId, setBusyId] = useState("");
  const [editor, setEditor] = useState<AutomationEditorState | null>(null);
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState<NativeAutomation | null>(null);

  useEffect(() => {
    if (!providers.some((p) => p.id === providerId)) {
      setProviderId(providers[0]?.id ?? "");
    }
  }, [providers, providerId]);

  const selectedProject = useMemo(
    () => projects.find((p) => p.id === projectId) ?? projects[0],
    [projects, projectId],
  );

  useEffect(() => {
    if (selectedProject && selectedProject.id !== projectId) {
      setProjectId(selectedProject.id);
    }
    const workspaces = selectedProject?.workspaces ?? [];
    if (!workspaces.some((w) => w.id === workspaceId)) {
      setWorkspaceId(workspaces[0]?.id ?? "");
    }
  }, [selectedProject, projectId, workspaceId]);

  const reload = useCallback(async () => {
    if (!providerId || !selectedProject) {
      setItems([]);
      return;
    }
    setLoading(true);
    try {
      const qs = new URLSearchParams({ project: selectedProject.id });
      if (workspaceId) qs.set("workspace", workspaceId);
      const res = await api<{ supported: boolean; automations: NativeAutomation[] }>(
        `/api/providers/${encodeURIComponent(providerId)}/automations?${qs.toString()}`,
      );
      setSupported(res.supported !== false);
      setItems(Array.isArray(res.automations) ? res.automations : []);
      setError("");
    } catch (err) {
      setError(errMsg(err, "OpenCode 자동화 목록을 불러오지 못했습니다."));
    } finally {
      setLoading(false);
    }
  }, [providerId, selectedProject, workspaceId]);

  useEffect(() => {
    void reload();
  }, [reload]);

  async function runAction(item: NativeAutomation, action: "pause" | "resume" | "run") {
    if (!providerId || !selectedProject) return;
    setBusyId(item.id);
    try {
      const qs = new URLSearchParams({ project: selectedProject.id });
      if (workspaceId) qs.set("workspace", workspaceId);
      await api(
        `/api/providers/${encodeURIComponent(providerId)}/automations/${encodeURIComponent(item.id)}/${action}?${qs.toString()}`,
        { method: "POST" },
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
    if (!deleting || !providerId || !selectedProject) return;
    const target = deleting;
    setDeleting(null);
    setBusyId(target.id);
    try {
      const qs = new URLSearchParams({ project: selectedProject.id });
      if (workspaceId) qs.set("workspace", workspaceId);
      await api(
        `/api/providers/${encodeURIComponent(providerId)}/automations/${encodeURIComponent(target.id)}?${qs.toString()}`,
        { method: "DELETE" },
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
    if (!editor || !providerId || !selectedProject || saving) return;
    const trimmedName = editor.name.trim();
    const trimmedBody = editor.actionBody.trim();
    if (!trimmedName || !trimmedBody) {
      toast("이름과 실행 내용을 입력하세요", "error");
      return;
    }
    const timeoutVal = Number.parseInt(editor.timeout.trim(), 10);
    const actionPayload: NativeAutomationAction =
      editor.actionType === "command"
        ? { type: "command", command: trimmedBody }
        : editor.actionType === "code"
          ? { type: "code", code: trimmedBody }
          : { type: "prompt", prompt: trimmedBody };

    const body: Record<string, unknown> = {
      project: selectedProject.id,
      workspace: workspaceId,
      name: trimmedName,
      action: actionPayload,
    };
    if (Number.isFinite(timeoutVal) && timeoutVal > 0) {
      body.timeout = timeoutVal;
    }
    if (editor.mode === "create" && editor.cron.trim()) {
      body.trigger = { type: "cron", cron: editor.cron.trim() };
    }

    setSaving(true);
    try {
      if (editor.mode === "edit" && editor.id) {
        await api(
          `/api/providers/${encodeURIComponent(providerId)}/automations/${encodeURIComponent(editor.id)}`,
          { method: "PATCH", body },
        );
        toast("자동화를 수정했습니다", "success");
      } else {
        await api(`/api/providers/${encodeURIComponent(providerId)}/automations`, {
          method: "POST",
          body,
        });
        toast("자동화를 추가했습니다", "success");
      }
      setEditor(null);
      void reload();
    } catch (err) {
      toast("자동화 저장 실패", "error", errMsg(err, ""));
    } finally {
      setSaving(false);
    }
  }

  if (providers.length === 0 || projects.length === 0) {
    return (
      <div className="rounded-xl border border-border bg-panel">
        <EmptyState
          icon={<Sparkles size={18} />}
          title="OpenCode 2.6.3+ Provider 또는 프로젝트가 없습니다"
          description="실행 중인 OpenCode 2.6.3 이상 Provider와 등록된 프로젝트가 있어야 네이티브 자동화를 관리할 수 있습니다."
        />
      </div>
    );
  }

  const workspaces = selectedProject?.workspaces ?? [];

  return (
    <div className="space-y-3" data-native-automations>
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-panel px-3 py-2.5">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <Select
            aria-label="Provider 선택"
            value={providerId}
            onChange={(e) => setProviderId(e.target.value)}
            className="h-8 text-[12px] w-auto min-w-[140px]"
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
            className="h-8 text-[12px] w-auto min-w-[140px]"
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
              className="h-8 text-[12px] w-auto min-w-[140px]"
            >
              {workspaces.map((w) => (
                <option key={w.id} value={w.id}>
                  {workspaceLabel(w, selectedProject?.name ?? "")}
                </option>
              ))}
            </Select>
          )}
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          <IconButton aria-label="자동화 새로고침" title="새로고침" onClick={() => void reload()}>
            <RefreshCw size={14} className={loading ? "animate-spin" : ""} />
          </IconButton>
          <Button
            size="sm"
            variant="primary"
            disabled={!supported || loading}
            onClick={() =>
              setEditor({
                mode: "create",
                name: "",
                cron: "0 9 * * *",
                timeout: "120000",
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

      {!supported ? (
        <div className="rounded-xl border border-border bg-panel">
          <EmptyState
            icon={<Sparkles size={18} />}
            title="네이티브 자동화를 지원하지 않는 Provider입니다"
            description="OpenCode 2.6.3 이상 버전의 실험적 자동화 API가 활성화된 서버에서 사용할 수 있습니다."
          />
        </div>
      ) : items.length === 0 ? (
        <div className="rounded-xl border border-border bg-panel">
          <EmptyState
            icon={<Zap size={18} />}
            title={loading ? "자동화를 불러오는 중…" : "등록된 OpenCode 자동화가 없습니다"}
            description="OpenCode 2.6.3의 네이티브 자동화(프롬프트·셸 명령·코드)를 만들고 인라인으로 수정·실행할 수 있습니다."
          />
        </div>
      ) : (
        <div className="space-y-2">
          {items.map((item) => {
            const paused = isPaused(item);
            const busy = busyId === item.id;
            const act = actionSummary(item.action);
            const triggerText = item.trigger?.cron || item.trigger?.schedule || item.trigger?.event || item.trigger?.type || "수동";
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
                        {paused ? "일시 중지" : "활성"}
                      </Badge>
                      <Badge className="font-mono text-dim bg-panel2 border-border">{act.kind}</Badge>
                      <span className="text-[12px] font-mono text-faint">{triggerText}</span>
                      {item.timeout ? (
                        <span className="text-[12px] font-mono text-faint">timeout {item.timeout}ms</span>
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
                      disabled={busy}
                      onClick={() =>
                        setEditor({
                          mode: "edit",
                          id: item.id,
                          name: item.name || item.title || item.id,
                          cron: item.trigger?.cron || item.trigger?.schedule || "",
                          timeout: item.timeout ? String(item.timeout) : "",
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
        description="OpenCode 2.6.3 네이티브 자동화의 이름, 타임아웃, 실행 동작(프롬프트·명령·코드)을 설정합니다."
      >
        {editor && (
          <form onSubmit={(e) => void saveEditor(e)} className="space-y-3">
            <div>
              <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-name">이름</label>
              <Input
                id="auto-name"
                value={editor.name}
                onChange={(e) => setEditor((cur) => (cur ? { ...cur, name: e.target.value } : null))}
                placeholder="예: 매일 오전 9시 린트 점검"
                required
              />
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              {editor.mode === "create" && (
                <div>
                  <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-cron">Cron 식 (선택)</label>
                  <Input
                    id="auto-cron"
                    value={editor.cron}
                    onChange={(e) => setEditor((cur) => (cur ? { ...cur, cron: e.target.value } : null))}
                    placeholder="0 9 * * *"
                    className="font-mono"
                  />
                </div>
              )}
              <div>
                <label className="block text-[12px] font-medium text-dim mb-1" htmlFor="auto-timeout">타임아웃 (ms)</label>
                <Input
                  id="auto-timeout"
                  type="number"
                  min={1000}
                  value={editor.timeout}
                  onChange={(e) => setEditor((cur) => (cur ? { ...cur, timeout: e.target.value } : null))}
                  placeholder="120000"
                  className="font-mono"
                />
              </div>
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
                  <option value="command">셸 명령 (command)</option>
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
                  editor.actionType === "command"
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
              <Button type="submit" variant="primary" disabled={saving}>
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
