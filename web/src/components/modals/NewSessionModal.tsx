import { useEffect, useMemo, useState } from "react";
import { api, ApiError } from "../../lib/api";
import { workspaceLabel } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Button, Input, Select } from "../../ui/primitives";

export function NewSessionModal() {
  const targetProject = useUI((s) => s.newSessionProjectId);
  const close = useUI((s) => s.closeNewSessionModal);
  const openSession = useUI((s) => s.openSession);
  const openProviders = useUI((s) => s.openProviders);

  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);

  const onlineProviders = useMemo(
    () => providers.filter((p) => p.lifecycle === "running" && p.health?.api),
    [providers],
  );

  const [projectId, setProjectId] = useState("");
  const [workspaceId, setWorkspaceId] = useState("");
  const [providerId, setProviderId] = useState("");
  const [model, setModel] = useState("");
  const [agent, setAgent] = useState("");
  const [title, setTitle] = useState("");
  const [busy, setBusy] = useState(false);

  const open = targetProject !== null;
  const project = useMemo(() => projects.find((p) => p.id === projectId) ?? projects[0], [projects, projectId]);
  const provider = useMemo(
    () => onlineProviders.find((p) => p.id === providerId) ?? onlineProviders[0],
    [onlineProviders, providerId],
  );

  // Initialize ONLY when the modal opens or targetProject changes (never wipe form on background SSE ticks).
  useEffect(() => {
    if (!open) return;
    const { projects: curProjects, providers: curProviders } = useAppStore.getState();
    const curOnline = curProviders.filter((p) => p.lifecycle === "running" && p.health?.api);
    const initialProject = curProjects.find((p) => p.id === targetProject) ?? curProjects[0];
    if (!initialProject) return;
    setProjectId(initialProject.id);
    setTitle("");

    let remembered: { id?: string; workspace?: string; model?: string; agent?: string } = {};
    try {
      remembered = JSON.parse(localStorage.getItem(`ez.create:${initialProject.id}`) ?? "{}");
    } catch { /* ignore */ }

    const ws = initialProject.workspaces.find((w) => w.id === remembered.workspace) ?? initialProject.workspaces[0];
    setWorkspaceId(ws?.id ?? "");

    const defProv =
      curOnline.find((p) => p.id === initialProject.defaultProvider) ??
      curOnline.find((p) => p.id === remembered.id) ??
      curOnline[0];
    if (defProv) {
      setProviderId(defProv.id);
      const preferredModel =
        (initialProject.defaultModel && defProv.models.includes(initialProject.defaultModel) && initialProject.defaultModel) ||
        (remembered.model && defProv.models.includes(remembered.model) && remembered.model) ||
        (defProv.defaultModel && defProv.models.includes(defProv.defaultModel) && defProv.defaultModel) ||
        defProv.models[0] ||
        "";
      setModel(preferredModel);
      const preferredAgent =
        (initialProject.defaultAgent && defProv.agents.includes(initialProject.defaultAgent) && initialProject.defaultAgent) ||
        (remembered.agent && defProv.agents.includes(remembered.agent) && remembered.agent) ||
        defProv.agents[0] ||
        "";
      setAgent(preferredAgent);
    }
  }, [open, targetProject]);

  // Sync workspace when project changes
  useEffect(() => {
    if (!project) return;
    if (!project.workspaces.some((w) => w.id === workspaceId)) {
      setWorkspaceId(project.workspaces[0]?.id ?? "");
    }
  }, [project, workspaceId]);

  // Sync model/agent when provider changes
  useEffect(() => {
    if (!provider) return;
    if (!provider.models.includes(model)) {
      setModel((provider.defaultModel && provider.models.includes(provider.defaultModel) ? provider.defaultModel : provider.models[0]) ?? "");
    }
    if (!provider.agents.includes(agent)) {
      setAgent(provider.agents[0] ?? "");
    }
  }, [provider, model, agent]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!project || !workspaceId || !provider || busy) return;
    setBusy(true);
    try {
      const res = await api<import("../../lib/types").Session>("/api/sessions", {
        method: "POST",
        body: {
          project: project.id,
          workspace: workspaceId,
          provider: provider.id,
          model,
          agent,
          title: title.trim(),
        },
      });
      useAppStore.getState().upsertSession({
        ...res,
        project: res.project || project.id,
        workspace: res.workspace || workspaceId,
        provider: res.provider || provider.id,
        model: res.model || model,
        agent: res.agent || agent,
        title: res.title || title.trim() || "새 세션",
        status: res.status || "idle",
        updated: res.updated || Date.now(),
      });
      try {
        localStorage.setItem(
          `ez.create:${project.id}`,
          JSON.stringify({ id: provider.id, workspace: workspaceId, model, agent }),
        );
      } catch { /* ignore */ }
      close();
      openSession(res.key);
    } catch (err) {
      toast("세션 생성 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal open={open} onOpenChange={(o) => { if (!o) close(); }} title="새 에이전트 세션">
      {onlineProviders.length === 0 ? (
        <div className="space-y-3 text-[13px] text-dim">
          <p>실행 중인 OpenCode Provider가 없습니다. 먼저 Provider를 시작하세요.</p>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={close}>닫기</Button>
            <Button variant="primary" onClick={() => { close(); openProviders(); }}>
              Provider 관리 열기
            </Button>
          </div>
        </div>
      ) : (
        <form onSubmit={submit} className="space-y-3">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">프로젝트</label>
              <Select value={project?.id ?? ""} onChange={(e) => setProjectId(e.target.value)} className="w-full">
                {projects.map((p) => (
                  <option key={p.id} value={p.id}>{p.name}</option>
                ))}
              </Select>
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">워크트리 / 폴더</label>
              <Select value={workspaceId} onChange={(e) => setWorkspaceId(e.target.value)} className="w-full">
                {(project?.workspaces ?? []).map((w) => (
                  <option key={w.id} value={w.id}>{workspaceLabel(w, project?.name)}</option>
                ))}
              </Select>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">OpenCode Provider</label>
              <Select value={provider?.id ?? ""} onChange={(e) => setProviderId(e.target.value)} className="w-full">
                {onlineProviders.map((p) => (
                  <option key={p.id} value={p.id}>{p.name} ({p.version})</option>
                ))}
              </Select>
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">에이전트 모드</label>
              <Select value={agent} onChange={(e) => setAgent(e.target.value)} className="w-full">
                {(provider?.agents ?? []).map((a) => (
                  <option key={a} value={a}>{a}</option>
                ))}
              </Select>
            </div>
          </div>

          <div className="space-y-1">
            <label className="text-[12px] font-medium text-dim">모델</label>
            <Select value={model} onChange={(e) => setModel(e.target.value)} className="w-full font-mono">
              {(provider?.models ?? []).map((m) => (
                <option key={m} value={m}>
                  {m === provider?.defaultModel ? `★ ${m} (기본)` : m}
                </option>
              ))}
            </Select>
          </div>

          <div className="space-y-1">
            <label className="text-[12px] font-medium text-dim">세션 제목 (선택)</label>
            <Input
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="비워두면 첫 메시지 기준으로 자동 설정됩니다"
              autoFocus
            />
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={close}>취소</Button>
            <Button type="submit" variant="primary" disabled={busy || !project || !provider}>
              {busy ? "생성 중…" : "세션 시작"}
            </Button>
          </div>
        </form>
      )}
    </Modal>
  );
}
