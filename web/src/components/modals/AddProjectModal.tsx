import { useState } from "react";
import { FolderOpen, FolderPlus, Github, Import } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import type { Project } from "../../lib/types";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Button, Input, Select } from "../../ui/primitives";

type Tab = "local" | "new" | "github" | "import";

export function AddProjectModal() {
  const open = useUI((s) => s.addProjectOpen);
  const setOpen = useUI((s) => s.setAddProjectOpen);
  const openNewSessionModal = useUI((s) => s.openNewSessionModal);
  const providers = useAppStore((s) => s.providers);

  const [tab, setTab] = useState<Tab>("local");
  const [directory, setDirectory] = useState("");
  const [repository, setRepository] = useState("");
  const [useGitHubLogin, setUseGitHubLogin] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  // Import state
  const [importProvider, setImportProvider] = useState("");
  const [importItems, setImportItems] = useState<
    { directory: string; workspaceKey: string; selectable: boolean; reason?: string; sessions: { id: string; title: string }[] }[]
  >([]);
  const [selectedImport, setSelectedImport] = useState<Record<string, string[]>>({});
  const [loadingImport, setLoadingImport] = useState(false);

  async function submitLocalOrGitHub(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      const endpoint = tab === "new" ? "/api/projects/new" : "/api/projects";
      const body =
        tab === "github"
          ? { repository: repository.trim(), useGitHubLogin }
          : { directory: directory.trim() };
      const project = await api<Project>(endpoint, { method: "POST", body });
      toast(`"${project.name}" 프로젝트를 등록했습니다`, "success");
      setDirectory("");
      setRepository("");
      setOpen(false);
      openNewSessionModal(project.id);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "프로젝트를 등록하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }

  async function loadImportPreview(pid: string) {
    if (!pid) return;
    setImportProvider(pid);
    setLoadingImport(true);
    setError("");
    try {
      const res = await api<{
        workspaces?: { directory: string; workspaceKey: string; selectable: boolean; reason?: string; sessions: { id: string; title: string }[] }[];
      }>(`/api/import/preview?provider=${encodeURIComponent(pid)}`);
      setImportItems(res.workspaces ?? []);
      setSelectedImport({});
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "기존 세션을 불러오지 못했습니다.");
    } finally {
      setLoadingImport(false);
    }
  }

  async function applyImport() {
    if (!importProvider || busy) return;
    const workspaces = Object.entries(selectedImport)
      .filter(([, ids]) => ids.length > 0)
      .map(([directory, sessions]) => ({ directory, sessions }));
    if (workspaces.length === 0) return;
    setBusy(true);
    setError("");
    try {
      await api("/api/import", {
        method: "POST",
        body: { provider: importProvider, workspaces },
      });
      toast("선택한 프로젝트와 세션을 가져왔습니다", "success");
      setOpen(false);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "가져오기에 실패했습니다.");
    } finally {
      setBusy(false);
    }
  }

  const tabs: { id: Tab; label: string; icon: React.ReactNode }[] = [
    { id: "local", label: "로컬 폴더", icon: <FolderOpen size={13} /> },
    { id: "new", label: "새 폴더", icon: <FolderPlus size={13} /> },
    { id: "github", label: "GitHub 복제", icon: <Github size={13} /> },
    { id: "import", label: "기존 세션 가져오기", icon: <Import size={13} /> },
  ];

  return (
    <Modal open={open} onOpenChange={setOpen} title="프로젝트 등록" className="max-w-lg">
      <div className="space-y-4">
        <div className="flex flex-wrap gap-1 p-1 rounded-lg bg-panel2 border border-border">
          {tabs.map((t) => (
            <button
              key={t.id}
              type="button"
              onClick={() => { setTab(t.id); setError(""); }}
              className={cn(
                "flex-1 inline-flex items-center justify-center gap-1.5 px-2.5 h-7.5 rounded-md text-[12px] font-medium cursor-pointer transition-colors whitespace-nowrap",
                tab === t.id ? "bg-panel text-text border border-border2 shadow-xs" : "text-dim hover:text-text",
              )}
            >
              {t.icon}
              <span>{t.label}</span>
            </button>
          ))}
        </div>

        {tab !== "import" ? (
          <form onSubmit={submitLocalOrGitHub} className="space-y-3">
            {tab === "github" ? (
              <>
                <div className="space-y-1">
                  <label className="text-[12px] font-medium text-dim">저장소 (owner/repo 또는 HTTPS URL)</label>
                  <Input
                    value={repository}
                    onChange={(e) => setRepository(e.target.value)}
                    placeholder="예: owner/my-repo"
                    className="font-mono"
                    autoFocus
                    required
                  />
                </div>
                <label className="flex items-center gap-2 text-[12.5px] text-dim cursor-pointer">
                  <input
                    type="checkbox"
                    checked={useGitHubLogin}
                    onChange={(e) => setUseGitHubLogin(e.target.checked)}
                    className="accent-accent"
                  />
                  <span>비공개 저장소 복제 시 호스트 GitHub CLI 로그인 사용</span>
                </label>
              </>
            ) : (
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-dim">
                  {tab === "new" ? "새로 만들 폴더 절대 경로" : "프로젝트 폴더 절대 경로"}
                </label>
                <Input
                  value={directory}
                  onChange={(e) => setDirectory(e.target.value)}
                  placeholder="/home/user/projects/my-app"
                  className="font-mono"
                  autoFocus
                  required
                />
                <p className="text-[11.5px] text-faint">
                  같은 Git 저장소의 Worktree를 등록하면 자동으로 하나의 프로젝트로 묶입니다.
                </p>
              </div>
            )}

            {error && (
              <div role="alert" className="text-[12px] text-danger bg-danger/10 border border-danger/30 rounded-md px-2.5 py-2">
                {error}
              </div>
            )}
            <div className="flex justify-end gap-2 pt-1">
              <Button variant="ghost" onClick={() => setOpen(false)}>취소</Button>
              <Button type="submit" variant="primary" disabled={busy}>
                {busy ? "처리 중…" : tab === "github" ? "복제 및 등록" : tab === "new" ? "폴더 생성 및 등록" : "등록하기"}
              </Button>
            </div>
          </form>
        ) : (
          <div className="space-y-3">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">가져올 OpenCode Provider</label>
              <Select
                value={importProvider}
                onChange={(e) => void loadImportPreview(e.target.value)}
                className="w-full"
              >
                <option value="">Provider 선택…</option>
                {providers.filter((p) => p.lifecycle === "running").map((p) => (
                  <option key={p.id} value={p.id}>{p.name} ({p.version})</option>
                ))}
              </Select>
            </div>

            {loadingImport && <div className="text-[12.5px] text-dim py-4 text-center">기존 세션을 조회하는 중…</div>}

            {!loadingImport && importItems.length > 0 && (
              <div className="max-h-60 overflow-y-auto space-y-2 border border-border rounded-lg p-2 bg-bg">
                {importItems.map((ws) => (
                  <div key={ws.directory} className="rounded-md bg-panel border border-border p-2.5 space-y-1.5">
                    <div className="text-[12px] font-mono text-text truncate" title={ws.directory}>{ws.directory}</div>
                    {!ws.selectable ? (
                      <div className="text-[11.5px] text-faint">{ws.reason || "선택할 수 없는 경로"}</div>
                    ) : (
                      <div className="space-y-1">
                        {ws.sessions.map((s) => {
                          const checked = (selectedImport[ws.directory] ?? []).includes(s.id);
                          return (
                            <label key={s.id} className="flex items-center gap-2 text-[12px] text-dim cursor-pointer">
                              <input
                                type="checkbox"
                                checked={checked}
                                onChange={(e) => {
                                  setSelectedImport((prev) => {
                                    const cur = prev[ws.directory] ?? [];
                                    const next = e.target.checked
                                      ? [...cur, s.id]
                                      : cur.filter((x) => x !== s.id);
                                    return { ...prev, [ws.directory]: next };
                                  });
                                }}
                              />
                              <span className="truncate text-text">{s.title || s.id}</span>
                            </label>
                          );
                        })}
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}

            {error && (
              <div role="alert" className="text-[12px] text-danger bg-danger/10 border border-danger/30 rounded-md px-2.5 py-2">
                {error}
              </div>
            )}
            <div className="flex justify-end gap-2">
              <Button variant="ghost" onClick={() => setOpen(false)}>취소</Button>
              <Button variant="primary" disabled={busy || Object.values(selectedImport).every((l) => l.length === 0)} onClick={() => void applyImport()}>
                {busy ? "가져오는 중…" : "선택 항목 가져오기"}
              </Button>
            </div>
          </div>
        )}
      </div>
    </Modal>
  );
}
