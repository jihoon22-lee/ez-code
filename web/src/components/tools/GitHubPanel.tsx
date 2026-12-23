import { useCallback, useEffect, useRef, useState } from "react";
import { CircleDot, GitPullRequest, Plus, RefreshCw } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { latestRequests } from "../../lib/latest-request";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWork } from "../../store/work";
import { Badge, Button } from "../../ui/primitives";
import { Trouble } from "../work/detail-parts";
import { taskWithItem, type GitHubItem, type GitHubKind } from "./github-item";
import { GitHubItemView } from "./GitHubItemView";

const KINDS = [
  { kind: "pulls", name: "PR", icon: GitPullRequest },
  { kind: "issues", name: "이슈", icon: CircleDot },
] as const;

export function GitHubPanel({ workspaceId, projectId, mobile }: { workspaceId: string; projectId: string; mobile?: boolean }) {
  const [kind, setKind] = useState<GitHubKind>("pulls");
  // What the user has allowed for the Project, until it is chosen here.
  const allowed = useAppStore((s) => s.projects.find((p) => p.id === projectId)?.githubLogin ?? false);
  const [chosen, setChosen] = useState<boolean>();
  const useLogin = chosen ?? allowed;
  const [items, setItems] = useState<GitHubItem[]>([]);
  const [selected, setSelected] = useState<GitHubItem | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const tasks = useWork((s) => s.tasks);
  // The list is read again when the dialog for a new pull request closes.
  const making = useUI((s) => s.flowDialog?.kind === "pull");

  // A slow answer for the previous tab, filter or workspace must not replace
  // the newer one (or clear its loading state).
  const listRequests = useRef(latestRequests()).current;

  const load = useCallback(async () => {
    if (!workspaceId) return;
    const request = listRequests.begin();
    setLoading(true);
    setError("");
    try {
      const res = await api<{ items?: GitHubItem[] }>(`/api/workspaces/${encodeURIComponent(workspaceId)}/github/${kind}`, {
        method: "POST",
        body: { useGitHubLogin: useLogin, state: "open" },
      });
      if (!listRequests.isLatest(request)) return;
      setItems(res.items ?? []);
    } catch (err) {
      if (!listRequests.isLatest(request)) return;
      setError(err instanceof ApiError ? err.message : "GitHub 정보를 불러올 수 없습니다.");
      setItems([]);
    } finally {
      if (listRequests.isLatest(request)) setLoading(false);
    }
  }, [workspaceId, kind, useLogin, listRequests]);

  useEffect(() => {
    if (!making) void load();
  }, [load, making]);

  const pick = (next: GitHubKind) => {
    if (next === kind) return;
    setKind(next);
    setItems([]);
    setSelected(null);
  };

  return (
    <div className="flex flex-col h-full min-h-0">
      {!(mobile && selected) && (
        <div className="px-2.5 py-2 border-b border-border space-y-2 shrink-0">
          <div className="flex items-center justify-between gap-2">
            <div className="inline-flex rounded-md border border-border bg-bg p-0.5 text-[12px]">
              {KINDS.map(({ kind: k, name, icon: Icon }) => (
                <button
                  key={k}
                  type="button"
                  aria-pressed={kind === k}
                  onClick={() => pick(k)}
                  className={cn("touch-hit px-2.5 py-0.5 rounded inline-flex items-center gap-1 cursor-pointer", kind === k ? "bg-panel2 text-text font-medium" : "text-dim")}
                >
                  <Icon size={12} aria-hidden /> {name}
                </button>
              ))}
            </div>
            <div className="flex items-center gap-1">
              {kind === "pulls" && (
                <Button size="xs" variant="ghost" className="touch-hit" onClick={() => useUI.getState().setFlowDialog({ kind: "pull", workspace: workspaceId })}>
                  <Plus size={12} aria-hidden /> PR 만들기
                </Button>
              )}
              <Button size="xs" variant="ghost" className="touch-hit" aria-label="새로고침" title="새로고침" onClick={() => void load()} disabled={loading}>
                <RefreshCw size={12} aria-hidden className={loading ? "animate-spin motion-reduce:animate-none" : ""} />
              </Button>
            </div>
          </div>
          <label className="flex items-center gap-1.5 text-[12px] text-dim cursor-pointer">
            <input type="checkbox" checked={useLogin} onChange={(e) => setChosen(e.target.checked)} className="accent-accent" />
            <span>비공개 저장소 조회 시 호스트 GitHub CLI 로그인 사용</span>
          </label>
        </div>
      )}

      <div className="flex-1 min-h-0 overflow-y-auto">
        {selected ? (
          <GitHubItemView key={`${kind} ${selected.number}`} workspaceId={workspaceId} projectId={projectId} kind={kind} item={selected} useLogin={useLogin} onBack={() => setSelected(null)} />
        ) : (
          <div className="p-2 space-y-1">
            {error && (
              <div className="p-2">
                <Trouble text={error} action="다시 시도" onAction={() => void load()} />
              </div>
            )}
            {items.length === 0 && !error && (
              <div role="status" className="py-8 text-center text-[12px] text-faint">
                {loading ? "GitHub에서 불러오는 중…" : `열린 ${kind === "pulls" ? "PR이" : "이슈가"} 없습니다.`}
              </div>
            )}
            {items.map((item) => {
              const task = taskWithItem(tasks, kind, item);
              return (
                <button
                  key={item.number}
                  type="button"
                  onClick={() => setSelected(item)}
                  className="w-full text-left px-2.5 py-2 rounded-lg hover:bg-panel2 border border-transparent hover:border-border transition-colors cursor-pointer space-y-0.5"
                >
                  <div className="flex items-center gap-1.5 text-[12.5px] font-medium text-text">
                    <span className="font-mono text-accent text-[12px]">#{item.number}</span>
                    <span className="truncate flex-1">{item.title}</span>
                    {task && <Badge>작업 #{task.number}</Badge>}
                  </div>
                  <div className="text-[12px] text-faint">
                    {item.author} · {item.state}
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
