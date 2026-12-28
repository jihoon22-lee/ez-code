import { useId, useMemo, useState } from "react";
import { GitBranch, Star, Trash2, Unlink } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import type { Project } from "../../lib/types";
import { modeName } from "../../lib/provider-protocols";
import { pendingTrust, trustedLine, WIDE_CONFIRM_ADD_LABEL, wideRefusal, withTrustAnswer } from "../../lib/project-trust";
import { workspaceLabel } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { unsavedLossNotice, useDirtyEditors } from "../../store/editor-buffers";
import { unregisterProject as unregister } from "../../store/project-actions";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Modal } from "../../ui/dialog";
import { Button, Input, Select } from "../../ui/primitives";
import { ProjectCommandsSection } from "../flow/ProjectCommandsSection";
import { ProjectTrustNotice, WideNotice } from "../ProjectTrust";
import { GITHUB_HOSTS } from "../../lib/github-host";
import { ProjectGitHub } from "../settings/ProjectGitHub";
import { ProjectBoundarySection } from "../ProjectBoundary";

export function ProjectSettingsModal() {
  const projectId = useUI((s) => s.projectSettingsId);
  const project = useAppStore((s) => s.projects.find((p) => p.id === projectId));
  return project ? <ProjectSettings key={project.id} project={project} /> : null;
}

// Keep drafts during background updates, and leave every pending confirmation
// with the project the user was looking at when they opened it.
function ProjectSettings({ project }: { project: Project }) {
  const field = useId();
  const setProjectId = useUI((s) => s.setProjectSettingsId);
  const openOverview = useUI((s) => s.openOverview);
  const providers = useAppStore((s) => s.providers);
  const features = useAppStore((s) => s.features);

  const onlineProviders = useMemo(() => providers.filter((p) => p.lifecycle === "running"), [providers]);

  const [name, setName] = useState(project.name);
  const [favorite, setFavorite] = useState(Boolean(project.favorite));
  const [defProvider, setDefProvider] = useState(project.defaultProvider ?? "");
  const [defModel, setDefModel] = useState(project.defaultModel ?? "");
  const [defAgent, setDefAgent] = useState(project.defaultAgent ?? "");
  const [newWorktreeDir, setNewWorktreeDir] = useState("");
  // The Daemon's sentence after it called the worktree path wide; while set,
  // "추가" resends with `confirmWide`. Editing the path clears it.
  const [worktreeWide, setWorktreeWide] = useState("");
  const [attaching, setAttaching] = useState(false);
  const [saving, setSaving] = useState(false);
  const [confirmUnregister, setConfirmUnregister] = useState(false);
  // Unregistering or detaching drops the unsaved editor buffers of those workspaces.
  const unsaved = useDirtyEditors();
  const workspaceName = (id: string) => {
    const ws = project.workspaces.find((w) => w.id === id);
    return ws ? workspaceLabel(ws) : id;
  };
  const unregisterLoss = unsavedLossNotice(unsaved, project.workspaces.map((w) => w.id), project.workspaces.length > 1 ? workspaceName : undefined);
  // The target outlives the open flag so the text does not blank while closing.
  const [detachTarget, setDetachTarget] = useState<{ id: string; label: string; loss: string } | null>(null);
  const [detachOpen, setDetachOpen] = useState(false);
  const trusted = trustedLine(features, project);

  function chooseProvider(id: string) {
    const next = onlineProviders.find((p) => p.id === id);
    setDefProvider(id);
    // The form must not submit an invisible option from the previous provider.
    if (!next?.models?.includes(defModel)) setDefModel("");
    if (!next?.agents?.includes(defAgent)) setDefAgent("");
  }

  const selectedProv = providers.find((p) => p.id === defProvider);

  async function save(e: React.FormEvent) {
    e.preventDefault();
    if (saving) return;
    setSaving(true);
    try {
      await api(`/api/projects/${encodeURIComponent(project.id)}`, {
        method: "PATCH",
        body: {
          name: name.trim(),
          favorite,
          defaultProvider: defProvider,
          defaultModel: defModel,
          defaultAgent: defAgent,
        },
      });
      toast("프로젝트 설정을 저장했습니다", "success");
      if (useUI.getState().projectSettingsId === project.id) setProjectId(null);
    } catch (err) {
      toast("저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  }

  async function attachWorktree() {
    if (attaching || !newWorktreeDir.trim()) return;
    setAttaching(true);
    try {
      // No `trust` here: a worktree follows the answer of its Project.
      const body = withTrustAnswer(features, { directory: newWorktreeDir.trim() }, { confirmWide: Boolean(worktreeWide) });
      await api("/api/projects", { method: "POST", body });
      setNewWorktreeDir("");
      setWorktreeWide("");
      toast("워크트리를 연결했습니다", "success");
    } catch (err) {
      const sentence = wideRefusal(features, err);
      if (sentence) setWorktreeWide(sentence);
      else toast("워크트리 추가 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setAttaching(false);
    }
  }

  // Asks first only when the workspace has unsaved edits: they go with it.
  function requestDetach(wsId: string) {
    const loss = unsavedLossNotice(unsaved, [wsId]);
    if (!loss) {
      void detachWorkspace(wsId);
      return;
    }
    setDetachTarget({ id: wsId, label: workspaceName(wsId), loss });
    setDetachOpen(true);
  }

  async function detachWorkspace(wsId: string) {
    try {
      await api(`/api/projects/${encodeURIComponent(project.id)}/workspaces/${encodeURIComponent(wsId)}`, {
        method: "DELETE",
      });
      toast("워크트리 연결을 해제했습니다", "info");
    } catch (err) {
      toast("연결 해제 차단됨", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function unregisterProject() {
    if (await unregister(project) && useUI.getState().projectSettingsId === project.id) {
      setProjectId(null);
      openOverview();
    }
  }

  return (
    <>
      <Modal
        open
        onOpenChange={(o) => { if (!o) setProjectId(null); }}
        title={`${project.name} 프로젝트 설정`}
      >
        <div className="space-y-5">
          {/* Read from the live project, not the form copy, so the answer shows as soon as it lands. */}
          {pendingTrust(features, project, providers).map((question) => (
            <ProjectTrustNotice key={question} project={project} question={question} />
          ))}
          <form onSubmit={save} className="space-y-3">
            <div className="flex items-end gap-2">
              <div className="flex-1 space-y-1">
                <label htmlFor={field + "-name"} className="text-[12px] font-medium text-dim">표시 이름</label>
                <Input id={field + "-name"} value={name} onChange={(e) => setName(e.target.value)} required />
              </div>
              <Button
                variant={favorite ? "primary" : "secondary"}
                onClick={() => setFavorite((f) => !f)}
                title="즐겨찾기"
              >
                <Star size={13} className={favorite ? "fill-current" : ""} /> 즐겨찾기
              </Button>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <div className="space-y-1">
                <label htmlFor={field + "-defProvider"} className="text-[12px] font-medium text-dim">기본 Provider</label>
                <Select id={field + "-defProvider"} value={defProvider} onChange={(e) => chooseProvider(e.target.value)} className="w-full">
                  <option value="">지정 안 함</option>
                  {onlineProviders.map((p) => (
                    <option key={p.id} value={p.id}>{p.name}</option>
                  ))}
                </Select>
              </div>
              <div className="space-y-1">
                <label htmlFor={field + "-defModel"} className="text-[12px] font-medium text-dim">기본 모델</label>
                <Select id={field + "-defModel"} value={defModel} onChange={(e) => setDefModel(e.target.value)} className="w-full font-mono">
                  <option value="">지정 안 함</option>
                  {(selectedProv?.models ?? []).map((m) => (
                    <option key={m} value={m}>{m}</option>
                  ))}
                </Select>
              </div>
              <div className="space-y-1">
                <label htmlFor={field + "-defAgent"} className="text-[12px] font-medium text-dim">기본 모드</label>
                <Select id={field + "-defAgent"} value={defAgent} onChange={(e) => setDefAgent(e.target.value)} className="w-full">
                  <option value="">지정 안 함</option>
                  {(selectedProv?.agents ?? []).map((a) => (
                    <option key={a} value={a}>{modeName(selectedProv, a)}</option>
                  ))}
                </Select>
              </div>
            </div>

            <div className="flex justify-end">
              <Button type="submit" variant="primary" disabled={saving}>
                {saving ? "저장 중…" : "설정 저장"}
              </Button>
            </div>
          </form>

          {/* Worktrees */}
          <div className="space-y-2 pt-3 border-t border-border">
            <div className="flex items-center justify-between gap-2">
              <div className="text-[12px] font-semibold text-dim">연결된 워크트리 / 작업 경로</div>
              <Button size="xs" variant="ghost" className="touch-hit" onClick={() => useUI.getState().setFlowDialog({ kind: "worktrees", project: project.id })}>
                Worktree 목록
              </Button>
            </div>
            <div className="space-y-1.5">
              {project.workspaces.map((ws) => (
                <div key={ws.id} className="flex items-center justify-between gap-2 px-2.5 py-2 rounded-md bg-panel2 border border-border text-[12px]">
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5 font-medium text-text">
                      <GitBranch size={12} className="text-accent shrink-0" />
                      <span className="truncate">{workspaceLabel(ws)}</span>
                    </div>
                    <div className="text-[12px] font-mono text-faint truncate">{ws.directory}</div>
                  </div>
                  {project.workspaces.length > 1 && (
                    <Button size="xs" variant="ghost" title="경로 연결 해제" onClick={() => requestDetach(ws.id)}>
                      <Unlink size={12} />
                    </Button>
                  )}
                </div>
              ))}
            </div>
            <div className="flex gap-2">
              <Input
                aria-label="추가할 Git Worktree 경로"
                disabled={attaching}
                value={newWorktreeDir}
                onChange={(e) => { setNewWorktreeDir(e.target.value); setWorktreeWide(""); }}
                placeholder="같은 저장소의 Git Worktree 절대 경로 추가"
                className="font-mono"
              />
              <Button
                variant="secondary"
                onClick={() => void attachWorktree()}
                disabled={attaching || !newWorktreeDir.trim()}
                {...(worktreeWide ? { "data-project-wide": "confirm" } : {})}
              >
                {worktreeWide ? WIDE_CONFIRM_ADD_LABEL : "추가"}
              </Button>
            </div>
            {worktreeWide && <WideNotice sentence={worktreeWide} />}
          </div>

          {features.includes(GITHUB_HOSTS) && <ProjectGitHub project={project} />}

          <ProjectCommandsSection project={project.id} />

          <ProjectBoundarySection project={project} />

          {/* Danger Zone */}
          <div className="flex items-center justify-between gap-3 pt-3 border-t border-border">
            <div className="space-y-1">
              <div className="text-[12px] text-dim">
                등록을 해제해도 로컬 폴더, Git 저장소, 에이전트 대화 기록은 보존됩니다. 작업과 메모는 같은 폴더를 다시 등록하면 다시 보입니다.
              </div>
              {trusted && <div data-project-trust="trusted" className="text-[12px] text-faint">{trusted}</div>}
            </div>
            <Button variant="danger" size="sm" onClick={() => setConfirmUnregister(true)}>
              <Trash2 size={13} /> 등록 해제
            </Button>
          </div>
        </div>
      </Modal>

      <ConfirmDialog
        open={confirmUnregister}
        onOpenChange={setConfirmUnregister}
        title="프로젝트 등록 해제"
        description={`"${project.name}" 프로젝트를 ez-code 목록에서 해제합니다.\n실행 중인 작업이나 응답이 필요한 요청, 열린 터미널이 있으면 안전하게 차단됩니다.${unregisterLoss ? `\n\n${unregisterLoss}` : ""}`}
        confirmLabel="등록 해제"
        danger
        onConfirm={unregisterProject}
      />

      <ConfirmDialog
        open={detachOpen}
        onOpenChange={setDetachOpen}
        title="작업 경로 연결 해제"
        description={`"${detachTarget?.label ?? ""}" 작업 경로의 연결을 해제합니다. 폴더와 파일은 그대로 남습니다.\n\n${detachTarget?.loss ?? ""}`}
        confirmLabel="연결 해제"
        danger
        onConfirm={async () => {
          if (detachTarget) await detachWorkspace(detachTarget.id);
        }}
      />
    </>
  );
}
